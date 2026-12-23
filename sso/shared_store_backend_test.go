package sso

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestSharedStoreUUIDSessions checks shared identity, read counts and browser-specific logout. TestSharedStoreUUIDSessions 验证共享身份、读取次数和按浏览器退出。
func TestSharedStoreUUIDSessions(t *testing.T) {
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	options := SessionBackendOptions{Storage: store, Namespace: "company"}
	opts, err := NewSharedStoreCenterOptions(options, CookieOptions{Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewSharedStoreBackend(options)
	if err != nil {
		t.Fatal(err)
	}
	protocol := NewMemoryStorage()
	server := NewServer(WithStorage(protocol))
	defer server.Close()
	exchangeOptions := DefaultExchangeOptions()
	exchangeOptions.ReplayProtection = newReplayTestProtection(t, protocol)
	exchange, err := NewExchangeService(server, exchangeOptions)
	if err != nil {
		t.Fatal(err)
	}
	app := func(id string, backend SessionBackend) *BrowserClient {
		t.Helper()
		a := Application{ClientID: id, SecretKey: "key", Deployment: DeploymentSharedStore, CallbackURL: "https://" + id + ".test/sso/callback"}
		browser, err := a.NewBrowserClient(ApplicationOptions{
			Storage: NewMemoryStorage(), Sessions: backend, ServerURL: "https://login.center.test",
			StateCookie: CookieOptions{SecretKey: "state-key"}, ExchangeService: exchange,
		})
		if err != nil {
			t.Fatal(err)
		}
		return browser
	}
	alpha, beta := app("alpha", peer), app("beta", opts.Sessions)
	if err := alpha.RegisterRoutes(gin.New(), BrowserRoutes{AccountLogout: "/logout"}); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("account logout route: %v", err)
	}
	if _, err := alpha.shared.NewBrowserClient(BrowserClientOptions{}); !errors.Is(err, ErrPKCERequired) {
		t.Fatalf("missing PKCE: %v", err)
	}
	cfg := *alpha.shared
	cfg.Client.ExchangeService, err = NewExchangeService(server, DefaultExchangeOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); !errors.Is(err, ErrReplayProtectionConfig) {
		t.Fatalf("missing exchange replay protection: %v", err)
	}

	const subject = "001:张三"
	login := func() *SessionInfo {
		t.Helper()
		center, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject, ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		return center
	}
	store.writes = 0
	center := login()
	centerKey := "dtoken:sso:store:v3:company:token:" + sessionDigest(center.Token)
	if raw, err := store.MemoryStorage.Get(ctx, centerKey); err != nil || raw != subject || store.writes != 1 {
		t.Fatalf("expected one shared identity mapping: %v", err)
	}
	if ttl, err := store.MemoryStorage.TTL(ctx, centerKey); err != nil || ttl <= 0 || ttl > time.Minute {
		t.Fatalf("unexpected shared TTL %v: %v", ttl, err)
	}
	resolve := func(browser *BrowserClient, token string) *SessionInfo {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "https://"+browser.app.config.ClientID+".test/", nil)
		r.AddCookie(&http.Cookie{Name: browser.shared.Cookie.Name, Value: token})
		info, err := browser.ResolveSession(r)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	r := httptest.NewRequest(http.MethodGet, "https://alpha.test/orders", nil)
	r.AddCookie(&http.Cookie{Name: alpha.shared.Cookie.Name, Value: center.Token})
	store.reads, store.writes, store.ttlReads = 0, 0, 0
	if id, err := alpha.ResolveLoginID(r); err != nil || id != subject || store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("expected one GET without renewal: %v", err)
	}
	w := httptest.NewRecorder()
	router := gin.New()
	router.GET("/orders", alpha.RequireLogin(), func(c *gin.Context) { c.String(200, "%s", CurrentLoginID(c)) })
	router.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != subject || store.reads != 2 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatal("Gin identity lookup used more than one GET or changed the session")
	}
	duplicate := r.Clone(ctx)
	duplicate.AddCookie(&http.Cookie{Name: alpha.shared.Cookie.Name, Value: center.Token})
	if id, err := alpha.ResolveLoginID(duplicate); err != nil || id != "" || store.reads != 2 {
		t.Fatal("ambiguous cookies reached the identity store")
	}
	for _, app := range []*BrowserClient{alpha, beta} {
		store.reads = 0
		info := resolve(app, center.Token)
		if info == nil || info.LoginID != subject || info.Grant == nil || info.Grant.CenterSessionID != center.CenterSessionID ||
			info.Grant.ClientID != app.app.config.ClientID || !info.ExpiresAt.IsZero() || store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
			t.Fatalf("full session lookup: got %d GETs, %d writes, %d TTLs", store.reads, store.writes, store.ttlReads)
		}
	}
	revoke := SessionRevoke{Scope: RevokeSessionToken, Token: center.Token}
	if err := alpha.shared.Sessions.Revoke(ctx, revoke); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("application revoked the shared token: %v", err)
	}

	// A callback only writes the cookie. It cannot extend, replace or recreate a session. 回调只写 Cookie，不能续期、替换或重建共享会话。
	accept := func(token string, expected error) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = r
		result := &BrowserLoginResult{ExpiresAt: time.Now().Add(time.Hour), Identity: TicketExchangeResult{
			LoginID: subject, TokenValue: token, CenterID: subject,
			Grant: &SessionGrant{ClientID: "alpha", CenterID: subject, CenterSessionID: center.CenterSessionID},
		}}
		if err := alpha.establishTerminal(c, result); !errors.Is(err, expected) || result.Identity.TokenValue != "" {
			t.Fatalf("unexpected callback outcome: %v", err)
		}
		cookies := w.Result().Cookies()
		if expected != nil {
			if len(cookies) != 0 {
				t.Fatal("failed callback published a cookie")
			}
			return
		}
		if len(cookies) != 1 || cookies[0].Value != center.Token || cookies[0].MaxAge <= 0 || cookies[0].MaxAge > 60 || store.writes != 0 {
			t.Fatal("callback changed the mapping or exceeded the center lifetime")
		}
	}
	store.reads, store.ttlReads = 0, 0
	accept(center.Token, nil)
	if store.reads != 0 || store.ttlReads != 1 {
		t.Fatal("cookie delivery should only check the remaining lifetime")
	}
	other := login()
	accept(other.Token, ErrInvalidTicket)
	if err := opts.Sessions.Revoke(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	accept(center.Token, ErrSessionRevoked)
	if resolve(alpha, center.Token) != nil || resolve(beta, center.Token) != nil || resolve(alpha, other.Token) == nil {
		t.Fatal("browser logout affected the wrong session")
	}
	if id, err := alpha.ResolveLoginID(r); err != nil || id != "" {
		t.Fatal("browser logout left the shared identity mapping active")
	}
}

// TestStoreTicketBinding requires successful consumption and a matching application and login. TestStoreTicketBinding 要求成功消费且应用与登录关联均匹配。
func TestStoreTicketBinding(t *testing.T) {
	const token = "9cf8f7fe-ef12-44a8-9eb9-ecd2a3129001"
	record := storeTicketRecord{Credential: Ticket{
		ClientID: "alpha", Ticket: storeTicketPrefix + strings.Repeat("ab", TicketLength),
		Grant: &SessionGrant{CenterSessionID: sessionDigest(token)},
	}}
	ticket := &record.Credential
	aead, err := storeTicketCipher(ticket.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	record.SealedToken = aead.Seal(nil, nil, []byte(token), []byte(ticket.ClientID))
	reject := func() {
		t.Helper()
		if got, err := record.openSharedToken(); !errors.Is(err, ErrInvalidTicket) || got != "" {
			t.Fatal("unexpected shared token disclosure")
		}
	}
	reject()
	ticket.Used = true
	if got, err := record.openSharedToken(); err != nil || got != token {
		t.Fatalf("shared token recovery failed: %v", err)
	}
	ticket.ClientID = "beta"
	reject()
	ticket.ClientID = "alpha"
	ticket.Grant.CenterSessionID = sessionDigest("another login")
	reject()
	ticket.Grant.CenterSessionID = sessionDigest(token)
	record.SealedToken[0] ^= 1
	reject()
}

// TestSharedStoreUUIDConfig checks the standalone center's deployment restrictions. TestSharedStoreUUIDConfig 检查轻量中心的部署约束。
func TestSharedStoreUUIDConfig(t *testing.T) {
	options := SessionBackendOptions{Storage: NewMemoryStorage()}
	for _, cookie := range []CookieOptions{{Domain: "example.com"}, {SecretKey: "key"}, {SameSite: http.SameSiteStrictMode}} {
		if _, err := NewSharedStoreCenterOptions(options, cookie); err == nil {
			t.Fatal("accepted incompatible center cookie")
		}
	}
	opts, err := NewSharedStoreCenterOptions(options, CookieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []Client{
		{SharedStore: true, SecretKey: "key", RedirectURIs: []string{"https://app.test/callback"}},
		{SharedCookie: true, SecretKey: "key", AllowOrigins: []string{"https://app.test"}},
	} {
		opts.Clients["app"] = client
		if !errors.Is(opts.Validate(), ErrModeUnsupported) {
			t.Fatal("accepted another deployment or a client without PKCE")
		}
	}
}

// TestSharedStoreDirectAuthorization checks policy, form isolation and reuse during a login POST. TestSharedStoreDirectAuthorization 验证登录 POST 直接授权时的策略、表单隔离与已有会话复用。
func TestSharedStoreDirectAuthorization(t *testing.T) {
	app := Application{Deployment: DeploymentSharedStore, ClientID: "alpha", SecretKey: "alpha-key", CallbackURL: "https://alpha.test/callback"}
	checkDirectAuthorization(t, app, NewSharedStoreCenterOptions, CookieOptions{Secure: true})
}

// TestIndependentDirectAuthorization covers signed and UUID center cookies for HTTP callbacks. TestIndependentDirectAuthorization 覆盖模式三的签名及 UUID 中心 Cookie 直跳。
func TestIndependentDirectAuthorization(t *testing.T) {
	app := Application{Deployment: DeploymentHTTP, ClientID: "alpha", SecretKey: "alpha-key", CallbackURL: "https://alpha.test/callback", LogoutCallbackURL: "https://alpha.test/notify"}
	t.Run("uuid", func(t *testing.T) {
		checkDirectAuthorization(t, app, NewIndependentCenterOptions, CookieOptions{Secure: true})
	})
	t.Run("signed", func(t *testing.T) {
		checkDirectAuthorization(t, app, NewCenterOptions, CookieOptions{Secure: true, SecretKey: "cookie-key"})
	})
}

// checkDirectAuthorization exercises the same POST and GET policy in both Ticket deployments. checkDirectAuthorization 验证两种 Ticket 部署在 POST 和 GET 使用相同策略。
func checkDirectAuthorization(t *testing.T, app Application, setup func(SessionBackendOptions, CookieOptions) (HTTPOptions, error), cookie CookieOptions) {
	t.Helper()
	const origin = "https://login.center.test"
	client, err := app.Registration()
	if err != nil {
		t.Fatal(err)
	}
	options, err := setup(SessionBackendOptions{Storage: NewMemoryStorage()}, cookie)
	if err != nil {
		t.Fatal(err)
	}
	options.LoginPageURL = "/login"
	options.Clients[app.ClientID] = client
	allowed, logins, extras := false, 0, 0
	options.AuthorizationPolicy = func(_ context.Context, request AuthorizationRequest) (AuthorizationDecision, error) {
		if request.Phase != AuthorizationIssue || request.LoginID != "alice" || request.ClientID != app.ClientID || request.Deployment != app.Deployment {
			t.Fatal("wrong authorization context")
		}
		return AuthorizationDecision{Allowed: allowed}, nil
	}
	p := options.Params
	var cancelHook context.CancelFunc
	cancelDuringHook := false
	var hookToken string
	options.AuthorizationExtra = func(r *http.Request, clientID, loginID string) (map[string]any, error) {
		extras++
		if r.Method != http.MethodGet || r.URL.Path != options.Endpoints.Authorize || r.URL.Query().Get(p.Client) != app.ClientID ||
			(r.Body != nil && r.Body != http.NoBody) || len(r.PostForm) != 0 || r.FormValue(p.Password) != "" ||
			r.Header.Get("Content-Type") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal("authorization hook received the login form")
		}
		if r.Host != "login.center.test" || r.Header.Get("Accept-Language") != "zh-CN" || r.Header.Get("X-Tenant") != "company" {
			t.Fatal("authorization hook lost business headers or public host")
		}
		cookies := r.CookiesNamed(options.Cookie.Name)
		if len(cookies) != 1 || cookie.SecretKey == "" && !validSharedToken(cookies[0].Value) {
			t.Fatal("authorization hook did not receive one verified center token")
		}
		hookToken = cookies[0].Value
		if cancelHook != nil {
			cancelHook()
		}
		return nil, nil
	}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, options)
	if err != nil {
		t.Fatal(err)
	}
	login, err := center.LoginHandler(origin, func(context.Context, string, string) (string, error) {
		logins++
		return "alice", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	authorizationURL := func() string {
		t.Helper()
		challenge, err := PKCEChallenge(NewPKCEVerifier())
		if err != nil {
			t.Fatal(err)
		}
		values := url.Values{
			p.Client: {app.ClientID}, p.Redirect: {app.CallbackURL}, p.Mode: {string(ModeTicket)},
			p.Deployment: {string(app.Deployment)}, p.Back: {strings.Repeat("x", 32)},
			p.CodeChallenge: {challenge}, p.CodeChallengeMethod: {PKCEMethodS256},
		}
		if app.Deployment == DeploymentHTTP {
			values.Set(p.Callback, app.LogoutCallbackURL)
		}
		values = options.ReplayProtection.stamp(values, p, ActionAuthorize)
		return options.Endpoints.Authorize + "?" + NewSignerWithParams(app.SecretKey, p).AttachSign(values).Encode()
	}
	setHeaders := func(r *http.Request) {
		r.Header.Set("Accept-Language", "zh-CN")
		r.Header.Set("X-Tenant", "company")
	}
	submit := func(current *http.Cookie) *http.Response {
		t.Helper()
		form := url.Values{p.Back: {authorizationURL()}, p.Name: {"alice"}, p.Password: {"form-secret"}}
		r := httptest.NewRequest(http.MethodPost, origin+"/login", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "login-only")
		setHeaders(r)
		if cancelDuringHook {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			cancelHook = cancel
			r = r.WithContext(ctx)
		}
		if current != nil {
			r.AddCookie(current)
		}
		w := httptest.NewRecorder()
		ginTestHandler(login)(w, r)
		if r.Header.Get("Authorization") != "login-only" || r.PostForm.Get(p.Password) != "form-secret" {
			t.Fatal("hook preparation changed the login request")
		}
		return w.Result()
	}
	if denied := submit(nil); denied.StatusCode != 403 || len(denied.Cookies()) != 0 || denied.Header.Get("Location") != "" || extras != 0 {
		t.Fatalf("denied authorization returned %d", denied.StatusCode)
	}
	allowed = true
	first := submit(nil)
	if first.StatusCode != 303 || !strings.HasPrefix(first.Header.Get("Location"), app.CallbackURL+"?") || len(first.Cookies()) != 1 {
		t.Fatal("expected direct callback and center cookie")
	}
	reused := submit(first.Cookies()[0])
	if reused.StatusCode != 303 || !strings.HasPrefix(reused.Header.Get("Location"), app.CallbackURL+"?") || len(reused.Cookies()) != 0 || logins != 2 || extras != 2 {
		t.Fatal("existing center login was not reused")
	}

	// An ordinary authorization GET must deliver the same business metadata. 普通授权 GET 应传递相同的业务信息。
	r := httptest.NewRequest(http.MethodGet, origin+authorizationURL(), nil)
	setHeaders(r)
	r.AddCookie(first.Cookies()[0])
	w := httptest.NewRecorder()
	ginTestHandler(center.HandleAuthorize)(w, r)
	if w.Code != 302 || extras != 3 || hookToken != first.Cookies()[0].Value {
		t.Fatal("authorization GET and direct login differed")
	}

	// Cancellation after creation must discard only a fresh session. 创建后取消只能清理新会话。
	cancelDuringHook = true
	for _, current := range []*http.Cookie{nil, first.Cookies()[0]} {
		hookToken = ""
		response := submit(current)
		if hookToken == "" || response.StatusCode < 400 || len(response.Cookies()) != 0 || response.Header.Get("Location") != "" {
			t.Fatal("canceled authorization published a login")
		}
		if cookie.SecretKey != "" {
			var ok bool
			hookToken, ok = decodeLoginIDCookie(hookToken, cookie.SecretKey, "")
			if !ok {
				t.Fatal("missing signed center cookie in authorization hook")
			}
		}
		info, err := options.Sessions.Resolve(context.Background(), hookToken)
		if err != nil || (info != nil) != (current != nil) {
			t.Fatalf("incorrect cleanup after cancellation: %v", err)
		}
	}
}

// TestSharedStoreTicketDigest checks digest storage and live session checks during Ticket inspection. TestSharedStoreTicketDigest 检查票据摘要存储和查询时的中心会话校验。
func TestSharedStoreTicketDigest(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStorage()
	server := NewServer(WithStorage(store))
	defer server.Close()
	app := Application{Deployment: DeploymentSharedStore, ClientID: "alpha", SecretKey: "key", CallbackURL: "https://alpha.test/sso/callback"}
	client, err := app.Registration()
	if err != nil {
		t.Fatal(err)
	}
	auth := &browserFaultStorage{Storage: NewMemoryStorage()}
	options, err := NewSharedStoreCenterOptions(SessionBackendOptions{Storage: auth, Namespace: "company"}, CookieOptions{Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	options.Clients[app.ClientID] = client
	options.ReplayProtection = newReplayTestProtection(t, store)
	center, err := NewHTTPServerChecked(server, options)
	if err != nil {
		t.Fatal(err)
	}
	session, err := options.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	verifier := NewPKCEVerifier()
	challenge, err := PKCEChallenge(verifier)
	if err != nil {
		t.Fatal(err)
	}
	grant := &SessionGrant{CenterID: session.LoginID, ClientID: app.ClientID, CenterSessionID: session.CenterSessionID}
	opts := OneTimeCredentialOptions{CodeChallenge: challenge, CodeChallengeMethod: PKCEMethodS256}
	ticket, err := server.generateTicket(ctx, app.ClientID, grant.CenterID, app.CallbackURL, nil, nil, opts, grant, session.Token)
	if err != nil {
		t.Fatal(err)
	}
	key := server.getTicketKey(ticket.Ticket)
	digest := storeTicketPrefix + sessionDigest(ticket.Ticket)
	if !strings.HasPrefix(ticket.Ticket, storeTicketPrefix) || !strings.HasSuffix(key, digest) || strings.Contains(key, ticket.Ticket) {
		t.Fatal("expected digest in Ticket key")
	}
	value, err := store.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := toBytes(value)
	if err != nil || bytes.Contains(raw, []byte(ticket.Ticket)) || bytes.Contains(raw, []byte(session.Token)) || !bytes.Contains(raw, []byte(digest)) {
		t.Fatal("expected digest in Ticket payload")
	}
	if got, err := server.ValidateTicket(ctx, ticket.Ticket); err != nil || got == nil || got.Ticket != ticket.Ticket {
		t.Fatalf("Ticket lookup: %v", err)
	}

	// Keep the Ticket alive while only its linked login expires. 仅让关联登录失效，保留票据本身。
	router := center.Handler()
	inspect := func(action, path string, status int, expected string) {
		t.Helper()
		p := options.Params
		values := url.Values{p.Client: {app.ClientID}, p.Ticket: {ticket.Ticket}, p.CodeVerifier: {verifier}}
		values = options.ReplayProtection.stamp(values, p, action)
		w := replayTestRequest(router, http.MethodPost, path, NewSignerWithParams(app.SecretKey, p).AttachSign(values))
		if w.Code != status || !strings.Contains(w.Body.String(), expected) || (expected != session.LoginID && strings.Contains(w.Body.String(), session.LoginID)) {
			t.Fatalf("%s: unexpected response %d %s", action, w.Code, w.Body.String())
		}
	}
	inspect(ActionIntrospect, options.Endpoints.Introspect, 200, session.LoginID)
	inspect(ActionUserInfo, options.Endpoints.UserInfo, 200, session.LoginID)
	auth.fail = "get"
	inspect(ActionIntrospect, options.Endpoints.Introspect, 500, "")
	auth.fail = ""
	if err := auth.Expire(ctx, "dtoken:sso:store:v3:company:token:"+session.CenterSessionID, 0); err != nil {
		t.Fatal(err)
	}
	inspect(ActionIntrospect, options.Endpoints.Introspect, 200, `"active":false`)
	inspect(ActionUserInfo, options.Endpoints.UserInfo, 401, "")
	if _, err := server.ValidateTicket(ctx, ticket.Ticket); err != nil {
		t.Fatalf("inspection consumed the pending Ticket: %v", err)
	}

	if err := server.RevokeTicket(ctx, ticket.Ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ValidateTicket(ctx, ticket.Ticket); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("revoked Ticket: %v", err)
	}
}
