package sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

// recheckedSession changes the local backend's answer between creation and the final check. recheckedSession 模拟本地会话在创建与最后复查之间发生变化。
type recheckedSession struct {
	SessionBackend
	token string
	idle  time.Time
}

// Resolve simulates a mismatched token or a shorter idle deadline. Resolve 模拟令牌不匹配或活跃期限缩短。
func (s recheckedSession) Resolve(ctx context.Context, token string) (*SessionInfo, error) {
	info, err := s.SessionBackend.Resolve(ctx, token)
	if info != nil {
		info.Token, info.ActiveExpiresAt = s.token, s.idle
	}
	return info, err
}

// TestIndependentTerminalRecheck verifies the last local read before publishing a cookie. TestIndependentTerminalRecheck 验证写入 Cookie 前最后一次本地复查。
func TestIndependentTerminalRecheck(t *testing.T) {
	for _, tc := range []struct {
		name, token string
		idle        time.Duration
		want        error
	}{
		{"mismatch", "different", time.Minute, ErrSharedSession},
		{"expired", "", -time.Minute, ErrSessionRevoked},
		{"shorter", "", time.Minute, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := recheckedSession{SessionBackend: testSessionBackend(t, NewMemoryStorage(), "app"), token: tc.token, idle: time.Now().Add(tc.idle)}
			browser := &BrowserClient{
				app:    &ClientApp{config: ClientConfig{ClientID: "alpha"}},
				shared: &DeploymentConfig{Deployment: DeploymentHTTP, Sessions: local, Cookie: CookieOptions{Name: "site", SecretKey: "test-key", MaxAge: time.Hour}},
			}
			grant := &SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "first", ExpiresAt: time.Now().Add(time.Hour)}
			result := &BrowserLoginResult{ExpiresAt: grant.ExpiresAt, Identity: TicketExchangeResult{LoginID: "alice", CenterID: "alice", Grant: grant}}
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "https://alpha.test/callback", nil)
			err := browser.establishTerminal(ginTestContext(w, r), result)
			if !errors.Is(err, tc.want) {
				t.Fatalf("recheck returned %v, want %v", err, tc.want)
			}
			cookies := w.Result().Cookies()
			if err != nil && len(cookies) != 0 {
				t.Fatal("failed recheck published a cookie")
			}
			if err == nil && (len(cookies) != 1 || !result.ExpiresAt.Equal(local.idle)) {
				t.Fatal("cookie ignored the updated idle deadline")
			}
		})
	}
}

// TestIndependentSessions checks HTTP exchange, identity mapping and login-scoped notifications. TestIndependentSessions 检查 HTTP 兑换、身份映射及按中心登录关联的通知。
func TestIndependentSessions(t *testing.T) {
	const callback = "https://alpha.test/sso/callback"
	const notify = "https://alpha.test/sso/notify"
	ctx := context.Background()
	server := NewServer(WithStorage(NewMemoryStorage()))
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.Cookie.SecretKey = "center-cookie"
	opts.Sessions = testSessionBackend(t, NewMemoryStorage(), "center")
	opts.Clients["alpha"] = Client{SecretKey: "request-key", IndependentCallbackURL: notify, RedirectURIs: []string{callback}}
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	opts.AuthorizationPolicy = func(_ context.Context, r AuthorizationRequest) (AuthorizationDecision, error) {
		if r.Deployment != DeploymentHTTP || r.LoginID != "alice" || r.ClientID != "alpha" {
			return AuthorizationDecision{}, ErrInvalidRequest
		}
		return AuthorizationDecision{Allowed: true}, nil
	}
	var beforeRegistration func()
	opts.ExchangeEnricher = func(_ context.Context, _ string, result *TicketExchangeResult) error {
		if beforeRegistration != nil {
			beforeRegistration()
		}
		result.TokenValue = "private-token"
		result.Grant = &SessionGrant{CenterSessionID: "untrusted"}
		return nil
	}

	var browser *BrowserClient
	opts.LogoutHTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.String() != notify {
			return nil, ErrInvalidCallbackURL
		}
		w := httptest.NewRecorder()
		ginTestHandler(browser.LogoutCallbackHandler())(w, r)
		return w.Result(), nil
	})}
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultClientConfig()
	cfg.ClientID, cfg.ServerURL, cfg.SecretKey = "alpha", "https://center.test", "request-key"
	cfg.RegisterCallback, cfg.LogoutCallbackURL = true, notify
	cfg.ReplayProtection = newReplayTestProtection(t, nil)
	exchanges := 0
	var afterExchange func()
	cfg.HTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.Method != "POST" || r.URL.Path != opts.Endpoints.Token || r.URL.RawQuery != "" {
			return nil, ErrInvalidRequest
		}
		exchanges++
		w := httptest.NewRecorder()
		ginTestHandler(center.HandleToken)(w, r)
		if strings.Contains(w.Body.String(), "private-token") || strings.Contains(w.Body.String(), "untrusted") {
			t.Fatal("enrichment replaced trusted metadata")
		}
		if afterExchange != nil {
			afterExchange()
		}
		return w.Result(), nil
	})}
	localStore := NewMemoryStorage()
	local := testSessionBackend(t, localStore, "alpha")
	mappingErr := errors.New("no local account")
	deny := false
	deployment := DeploymentConfig{
		Deployment: DeploymentHTTP, Client: cfg, Sessions: local, Cookie: CookieOptions{Name: "alpha_session", SecretKey: "app-key"},
		MapLoginID: func(_ context.Context, id string) (string, error) {
			if deny || id != "alice" {
				return "", mappingErr
			}
			return "local-42", nil
		},
	}
	browser, err = deployment.NewBrowserClient(BrowserClientOptions{CallbackURL: callback, Storage: NewMemoryStorage(), StateCookie: CookieOptions{SecretKey: "state"}})
	if err != nil {
		t.Fatal(err)
	}
	login := func() *SessionInfo {
		t.Helper()
		info, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(25 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	issue := func(s *SessionInfo) *http.Request {
		t.Helper()
		start := httptest.NewRecorder()
		if err := browser.BeginLogin(ginTestContext(start, httptest.NewRequest("GET", "https://alpha.test/", nil)), "/orders", nil); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", start.Header().Get("Location"), nil)
		req.AddCookie(sharedTestCookie(opts.Cookie, s.Token))
		w := httptest.NewRecorder()
		ginTestHandler(center.HandleAuthorize)(w, req)
		target := w.Header().Get("Location")
		if w.Code != 302 || strings.Contains(target, s.Token) || strings.Contains(target, s.CenterSessionID) {
			t.Fatalf("authorization failed or leaked a center link: %d", w.Code)
		}
		r := httptest.NewRequest("GET", target, nil)
		r.AddCookie(start.Result().Cookies()[0])
		return r
	}
	complete := func(r *http.Request, s *SessionInfo) *http.Request {
		t.Helper()
		w := httptest.NewRecorder()
		result, err := browser.CompleteLogin(ginTestContext(w, r))
		if err != nil || result.Identity.LoginID != "local-42" || result.Identity.CenterID != "alice" || !result.ExpiresAt.Equal(s.ExpiresAt) {
			t.Fatalf("mapped login: %v", err)
		}
		page := httptest.NewRequest("GET", "https://alpha.test/orders", nil)
		for _, c := range w.Result().Cookies() {
			if c.Name == "alpha_session" && c.HttpOnly && c.Secure && c.Domain == "" && c.MaxAge > 0 {
				page.AddCookie(c)
			}
		}
		info, err := browser.ResolveSession(page)
		if err != nil || info == nil || info.LoginID != "local-42" || info.Grant.CenterSessionID != s.CenterSessionID || info.Token == s.Token {
			t.Fatalf("application session: %v", err)
		}
		return page
	}
	reject := func(r *http.Request, want error) {
		t.Helper()
		w := httptest.NewRecorder()
		if _, err := browser.CompleteLogin(ginTestContext(w, r)); !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
		for _, c := range w.Result().Cookies() {
			if c.Name == "alpha_session" {
				t.Fatal("changed application cookie after failure")
			}
		}
	}
	first, second := login(), login()
	pending := issue(first)
	if links, err := server.GetClientSessions(ctx, "alice"); err != nil || len(links) != 0 {
		t.Fatal("premature registration")
	}
	ticket := pending.URL.Query().Get("ticket")
	if _, err := server.ConsumeTicket(ctx, ticket, "alpha", "", callback); !errors.Is(err, ErrModeUnsupported) {
		t.Fatal("unmanaged exchange")
	}
	other := cfg
	other.LogoutCallbackURL = "https://alpha.test/other"
	if _, err := NewClientApp(other).ExchangeTicket(ctx, ticket, callback); err == nil {
		t.Fatal("changed logout target accepted")
	}
	a := complete(pending, first)
	b := complete(issue(second), second)
	deny = true
	failed := issue(first)
	for _, cookie := range a.Cookies() {
		failed.AddCookie(cookie)
	}
	reject(failed, mappingErr)
	deny = false
	links, err := server.GetClientSessions(ctx, "alice")
	if err != nil || len(links) != 2 {
		t.Fatalf("expected two login links: %v", err)
	}
	count := exchanges
	if info, err := browser.ResolveSession(a); err != nil || info == nil || count != exchanges {
		t.Fatal("mapping failure lost old terminal or required network")
	}
	if err := center.postLogoutCallback(httptest.NewRequest("POST", "/", nil), links[0]); err != nil {
		t.Fatal(err)
	}
	if info, err := browser.ResolveSession(a); err != nil || info != nil {
		t.Fatal("old login survived notification")
	}
	if info, err := browser.ResolveSession(b); err != nil || info == nil {
		t.Fatal("delayed notification affected new login")
	}

	// Deliver logout after consumption but before the application sees the response. 在消费后、应用收到响应前送达注销。
	third := login()
	late := issue(third)
	afterExchange = func() {
		result, err := center.LogoutAccount(httptest.NewRequest("POST", "/", nil), "alice")
		if err != nil || !result.Complete {
			t.Fatalf("account logout: %v", err)
		}
	}
	reject(late, ErrSessionRevoked)
	afterExchange = nil
	if info, err := browser.ResolveSession(b); err != nil || info != nil {
		t.Fatal("account logout missed second login")
	}
	fourth := login()
	old := issue(fourth)
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: fourth.Token}); err != nil {
		t.Fatal(err)
	}
	reject(old, ErrBrowserExchange)

	// A login revoked during enrichment is absent from the notification snapshot. 补充期间撤销的登录尚未进入通知快照。
	fifth := login()
	beforeRegistration = func() {
		if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: fifth.Token}); err != nil {
			t.Fatal(err)
		}
	}
	reject(issue(fifth), ErrBrowserExchange)
	if links, err := server.GetClientSessions(ctx, "alice"); err != nil || len(links) != 0 {
		t.Fatalf("revoked login left a callback binding: %+v %v", links, err)
	}
}

// TestIndependentExchangeAccounts allows another account to finish while the first exchange awaits enrichment. TestIndependentExchangeAccounts 验证首个账号等待补充信息时其他账号仍可完成兑换。
func TestIndependentExchangeAccounts(t *testing.T) {
	const callback = "https://alpha.test/callback"
	const notify = "https://alpha.test/notify"
	server := NewServer(WithStorage(NewMemoryStorage()))
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.Cookie.SecretKey = "center-cookie"
	opts.Sessions = testSessionBackend(t, NewMemoryStorage(), "center")
	opts.Clients["alpha"] = Client{SecretKey: "request-key", IndependentCallbackURL: notify, RedirectURIs: []string{callback}}
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	opts.MaxRegisteredClient = 1
	entered, release := make(chan struct{}), make(chan struct{})
	opts.ExchangeEnricher = func(ctx context.Context, _ string, result *TicketExchangeResult) error {
		if result.LoginID == "alice" {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exchange := func(id string) <-chan error {
		t.Helper()
		login, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: id})
		if err != nil {
			t.Fatal(err)
		}
		grant := &SessionGrant{Independent: true, ClientID: "alpha", CenterID: id, CenterSessionID: login.CenterSessionID, ExpiresAt: login.ExpiresAt}
		ticket, err := server.generateTicket(ctx, "alpha", id, callback, nil, nil, OneTimeCredentialOptions{}, grant, "")
		if err != nil {
			t.Fatal(err)
		}
		p := opts.Params
		values := url.Values{p.Client: {"alpha"}, p.Redirect: {callback}, p.Callback: {notify}, p.Ticket: {ticket.Ticket}, p.Mode: {string(ModeTicket)}}
		values = opts.ReplayProtection.stamp(values, p, ActionToken)
		values = NewSignerWithParams("request-key", p).AttachSign(values)
		r := httptest.NewRequest(http.MethodPost, opts.Endpoints.Token, strings.NewReader(values.Encode())).WithContext(ctx)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		done := make(chan error, 1)
		go func() {
			_, err := center.exchangeRequest(r)
			done <- err
		}()
		return done
	}
	first := exchange("alice")
	select {
	case <-entered:
	case err := <-first:
		t.Fatalf("first exchange skipped enrichment: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := exchange("bob")
	err = <-second
	close(release)
	if firstErr := <-first; firstErr != nil || err != nil {
		t.Fatalf("independent exchanges: alice=%v bob=%v", firstErr, err)
	}
	for _, id := range []string{"alice", "bob"} {
		if bindings, err := server.GetClientSessions(ctx, id); err != nil || len(bindings) != 1 || bindings[0].LoginID != id {
			t.Fatalf("wrong bindings for %s: %v", id, err)
		}
	}
}

// TestIndependentGrantRevocation checks durable revocation before and after local creation. TestIndependentGrantRevocation 检查本地创建前后的持久撤销。
func TestIndependentGrantRevocation(t *testing.T) {
	ctx := context.Background()
	store := &basicSSOStorage{inner: NewMemoryStorage()}
	backend := testSessionBackend(t, store, "app")
	replica := testSessionBackend(t, store, "app")
	g := SessionGrant{Independent: true, CenterID: "alice", CenterSessionID: "session-1", ClientID: "alpha", ExpiresAt: time.Now().Add(time.Hour)}
	request := SessionCreate{LoginID: "42", ClientID: g.ClientID, Grant: &g}
	session, err := backend.Create(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := replica.(GrantRevoker).RevokeGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := backend.Resolve(ctx, session.Token); err != nil || info != nil {
		t.Fatal("revocation did not survive replica change")
	}
	if _, err := backend.Create(ctx, request); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("stale grant: %v", err)
	}
	g.CenterSessionID = "session-2"
	if _, err := backend.Create(ctx, request); err != nil {
		t.Fatal(err)
	}
}

// TestIndependentConfiguration rejects inconsistent client and center settings. TestIndependentConfiguration 拒绝不一致的应用及中心装配。
func TestIndependentConfiguration(t *testing.T) {
	app := DefaultClientConfig()
	app.ServerURL, app.ClientID, app.SecretKey = "https://center.test", "alpha", "key"
	app.RegisterCallback, app.LogoutCallbackURL = true, "https://app.test/notify"
	cfg := DeploymentConfig{Deployment: DeploymentHTTP, Client: app, Sessions: testSessionBackend(t, NewMemoryStorage(), "app"), Cookie: CookieOptions{SecretKey: "cookie"}}
	for _, change := range []func(*DeploymentConfig){
		func(c *DeploymentConfig) { c.Client.RegisterCallback = false },
		func(c *DeploymentConfig) { c.Client.CheckSign = false },
		func(c *DeploymentConfig) { c.Cookie.Domain = "app.test" },
		func(c *DeploymentConfig) { c.Sessions = deploymentTestBackend{} },
	} {
		bad := cfg
		change(&bad)
		if !errors.Is(bad.Validate(), ErrSSOConfig) {
			t.Fatal("invalid independent deployment")
		}
	}
	client := Client{ClientID: "alpha", IndependentCallbackURL: app.LogoutCallbackURL, RedirectURIs: []string{"https://app.test/callback"}}
	opts := DefaultHTTPOptions()
	opts.Cookie.SecretKey, opts.SecretKey = "cookie", "key"
	opts.Clients["alpha"] = client
	opts.Sessions = cfg.Sessions
	opts.EnableSLO = false
	if !errors.Is(opts.Validate(), ErrSSOConfig) {
		t.Fatal("missing SLO")
	}
	client.SharedStore = true
	if !errors.Is(client.Validate(), ErrModeUnsupported) {
		t.Fatal("conflicting deployments")
	}
	client.SharedStore = false
	client.IndependentCallbackURL = "https://other.test/notify"
	if !errors.Is(client.Validate(), ErrInvalidCallbackURL) {
		t.Fatal("foreign logout target")
	}
	browser, err := cfg.NewBrowserClient(BrowserClientOptions{CallbackURL: client.RedirectURIs[0], Storage: NewMemoryStorage(), StateCookie: CookieOptions{SecretKey: "state"}})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{app.Params.Client: {"alpha"}, app.Params.LoginID: {"alice"}, app.Params.SessionID: {"session-1"}}
	r := httptest.NewRequest("POST", app.LogoutCallbackURL, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	ginTestHandler(browser.LogoutCallbackHandler())(w, r)
	if w.Code < 400 {
		t.Fatal("unsigned notification acknowledged")
	}
}

// TestGrantRevocationLifetime keeps the longest deadline across out-of-order notifications. TestGrantRevocationLifetime 验证乱序通知保留最长撤销期限。
func TestGrantRevocationLifetime(t *testing.T) {
	ctx := context.Background()
	store := &basicSSOStorage{inner: NewMemoryStorage()}
	a := testSessionBackend(t, store, "app").(*sessionBackend)
	b := testSessionBackend(t, store, "app").(*sessionBackend)
	grant := SessionGrant{Independent: true, CenterID: "alice", CenterSessionID: "login", ClientID: "app"}
	key := a.grantKey(grant)
	for _, step := range []struct{ lifetime, minimum time.Duration }{
		{time.Minute, 50 * time.Second},
		{time.Hour, 59 * time.Minute},
		{time.Minute, 59 * time.Minute},
		{0, contract.TTLNoExpire},
		{time.Minute, contract.TTLNoExpire},
	} {
		lifetime := step.lifetime
		grant.ExpiresAt = time.Time{}
		if lifetime != 0 {
			grant.ExpiresAt = time.Now().Add(lifetime)
		}
		if err := a.RevokeGrant(ctx, grant); err != nil {
			t.Fatal(err)
		}
		a, b = b, a
		ttl, err := store.TTL(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if step.minimum == contract.TTLNoExpire {
			if ttl != contract.TTLNoExpire {
				t.Fatalf("persistent revocation shortened to %v", ttl)
			}
		} else if ttl < step.minimum {
			t.Fatalf("after %v: ttl = %v, expected at least %v", lifetime, ttl, step.minimum)
		}
	}
}
