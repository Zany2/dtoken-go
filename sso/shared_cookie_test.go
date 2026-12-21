package sso

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// sharedTestBackend rejects any attempt to create a second session. sharedTestBackend 禁止创建第二个会话。
type sharedTestBackend struct {
	deploymentTestBackend
	current       *SessionInfo
	fixedResponse bool // Simulate a backend returning a fixed session. 模拟后端返回固定会话。
	failure       error
	revoked       SessionRevoke
}

// Resolve returns the current center session for its token. Resolve 按令牌返回当前中心会话。
func (b *sharedTestBackend) Resolve(_ context.Context, token string) (*SessionInfo, error) {
	if b.failure != nil {
		return nil, b.failure
	}
	if !b.fixedResponse && (b.current == nil || b.current.Token != token) {
		return nil, nil
	}
	return b.current, nil
}

// Revoke records the target and invalidates the center session. Revoke 记录撤销目标并使中心会话失效。
func (b *sharedTestBackend) Revoke(_ context.Context, request SessionRevoke) error {
	b.revoked, b.current = request, nil
	return nil
}

// sharedTestCookie signs a token as the business login handler would. sharedTestCookie 模拟业务登录处理器签入令牌。
func sharedTestCookie(options CookieOptions, token string) *http.Cookie {
	w := httptest.NewRecorder()
	SetLoginIDCookie(w, options, token)
	return w.Result().Cookies()[0]
}

// TestResolveSessionCookie checks deadlines, duplicate cookies and backend failures. TestResolveSessionCookie 检查会话期限、重复 Cookie 和后端故障。
func TestResolveSessionCookie(t *testing.T) {
	cookie := CookieOptions{SecretKey: "new-key", VerificationKey: "old-key"}
	signed := sharedTestCookie(CookieOptions{SecretKey: "old-key"}, "token")
	r := httptest.NewRequest(http.MethodGet, "https://alpha.example.com/", nil)
	r.AddCookie(signed)
	current := &SessionInfo{LoginID: "alice", Token: "token"}
	backend := &sharedTestBackend{current: current}
	info, err := ResolveSessionCookie(r, cookie, backend)
	if err != nil || info == current || info == nil || *info != *current {
		t.Fatalf("session: %v, %v", info, err)
	}

	inconsistent := &sharedTestBackend{fixedResponse: true, current: &SessionInfo{LoginID: "alice", Token: "other"}}
	if got, err := ResolveSessionCookie(r, cookie, inconsistent); got != nil || !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("inconsistent backend response: %v", err)
	}
	inconsistent.current.Token = ""
	if got, err := ResolveSessionCookie(r, cookie, inconsistent); err != nil || got == nil || got.Token != "token" || inconsistent.current.Token != "" {
		t.Fatal("backend may omit the token without changing the stored record")
	}

	past := time.Now().Add(-time.Minute)
	for _, session := range []*SessionInfo{nil, {Token: "token"}, {LoginID: "alice", Token: "token", ExpiresAt: past}, {LoginID: "alice", Token: "token", ActiveExpiresAt: past}} {
		backend.current = session
		if info, err := ResolveSessionCookie(r, cookie, backend); err != nil || info != nil {
			t.Fatal("inactive session accepted")
		}
	}
	backend.failure = errors.New("private storage failure")
	if _, err := ResolveSessionCookie(r, cookie, backend); !errors.Is(err, ErrStorageUnavailable) || !errors.Is(err, backend.failure) {
		t.Fatal(err)
	}
	r.AddCookie(signed)
	if info, err := ResolveSessionCookie(r, cookie, deploymentTestBackend{}); err != nil || info != nil {
		t.Fatal("duplicate cookie accepted")
	}
}

// TestSharedCookieLifecycle uses one center, two subdomains and no credential exchange. TestSharedCookieLifecycle 使用一个中心和两个子域，不兑换凭证。
func TestSharedCookieLifecycle(t *testing.T) {
	server := NewServer()
	defer server.Close()
	session := &SessionInfo{LoginID: "alice", Token: "private-center-token", CenterSessionID: "center-link", ActiveExpiresAt: time.Now().Add(time.Hour)}
	backend := &sharedTestBackend{current: session}
	opts := DefaultHTTPOptions()
	opts.Cookie.Domain, opts.Cookie.SecretKey, opts.Cookie.Secure = "example.com", "cookie-key", true
	opts.SecretKey, opts.LoginPageURL, opts.Sessions = "request-key", "/login", backend
	opts.LogoutOrigin = "https://center.example.com"
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	allowed := true
	opts.AuthorizationPolicy = func(_ context.Context, req AuthorizationRequest) (AuthorizationDecision, error) {
		if req.LoginID != session.LoginID || req.Deployment != DeploymentSharedCookie || req.Mode != "" || req.Phase != AuthorizationIssue {
			t.Fatalf("unexpected policy input: %+v", req)
		}
		return AuthorizationDecision{Allowed: allowed}, nil
	}
	apps := []string{"alpha", "beta"}
	for _, id := range apps {
		opts.Clients[id] = Client{SharedCookie: true, AllowOrigins: []string{"https://" + id + ".example.com"}}
	}
	opts.Clients["tickets"] = Client{RedirectURIs: []string{"https://other.example.org/callback"}}
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	router := center.Handler()
	signed := sharedTestCookie(opts.Cookie, session.Token)

	get := func(handler http.Handler, target string, status int, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: got %d, want %d: %s", req.URL.Path, w.Code, status, w.Body.String())
		}
		return w
	}
	var browser *BrowserClient
	for _, id := range apps {
		origin := "https://" + id + ".example.com"
		cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Sessions: backend, Cookie: opts.Cookie,
			Client: ClientConfig{ClientID: id, ServerURL: "https://center.example.com", CheckSign: true, SecretKey: opts.SecretKey, ReplayProtection: opts.ReplayProtection}}
		browser, err = cfg.NewBrowserClient(BrowserClientOptions{Origin: origin})
		if err != nil {
			t.Fatal(err)
		}
		const page = "/orders/a%20b?page=2&filter=a%2Bb&tag=x&tag=y"
		begin := func() string {
			t.Helper()
			w := httptest.NewRecorder()
			c := ginTestContext(w, httptest.NewRequest(http.MethodGet, origin+"/login", nil))
			if err := browser.BeginLogin(c, page, nil); err != nil {
				t.Fatal(err)
			}
			target, err := w.Result().Location()
			if err != nil || w.Code != 302 || len(w.Result().Cookies()) != 0 || target.Query().Has("back") ||
				target.Query().Has(opts.Params.SharedCookieMiss) || target.Query().Get("redirect") != origin+page {
				t.Fatalf("unexpected shared-cookie login: %v", err)
			}
			return target.String()
		}
		target := begin()
		if !strings.HasPrefix(get(router, target, 302).Header().Get("Location"), "/login?") {
			t.Fatal("missing login redirect")
		}
		backend.failure = errors.New("private failure")
		get(router, target, 500, signed)
		backend.failure = nil
		result := get(router, target, 302, signed).Header().Get("Location")
		if result != origin+page {
			t.Fatalf("unexpected return: %s", result)
		}
		get(router, target, 401, signed)

		// Count the entire encoded query. Rejecting an oversized URL must leave the nonce available. 按完整编码查询串计量，拒绝超长地址不能消耗随机值。
		longURL, err := url.Parse(begin())
		if err != nil {
			t.Fatal(err)
		}
		query := longURL.Query()
		base := origin + page + "&filter=" + strings.Repeat("%20", 500)
		query.Set("redirect", base)
		padding := int(opts.RequestLimits.MaxQueryBytes) - len(query.Encode())
		if padding < 0 {
			t.Fatal("test query already exceeds the default limit")
		}
		exact := base + strings.Repeat("x", padding)
		authorize := func(destination string, status int) string {
			t.Helper()
			query.Set("redirect", destination)
			longURL.RawQuery = NewSigner(opts.SecretKey).AttachSign(query).Encode()
			return get(router, longURL.String(), status, signed).Header().Get("Location")
		}
		if authorize(exact+"x", 413) != "" || authorize(exact, 302) != exact {
			t.Fatal("unexpected redirect at the encoded query limit")
		}

		if _, err := browser.CompleteLogin(ginTestContext(httptest.NewRecorder(), httptest.NewRequest("GET", result, nil))); !errors.Is(err, ErrModeUnsupported) {
			t.Fatalf("shared cookie accepted a credential callback: %v", err)
		}

		allowed = false
		get(router, begin(), 403, signed)
		allowed = true
		if _, err := server.GenerateTicket(context.Background(), id, "alice", origin+page, nil, nil); !errors.Is(err, ErrModeUnsupported) {
			t.Fatalf("unexpected ticket result: %v", err)
		}
	}
	if _, err := server.GenerateTicket(context.Background(), "tickets", "alice", opts.Clients["tickets"].RedirectURIs[0], nil, nil); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "https://beta.example.com/logout", nil)
	req.Header.Set("Origin", "https://beta.example.com")
	req.AddCookie(signed)
	w := httptest.NewRecorder()
	ginTestHandler(browser.LogoutHandler(nil, true, ""))(w, req)
	if w.Code != 303 || len(w.Result().Cookies()) != 0 || backend.current == nil {
		t.Fatal("shared session cleared before center logout")
	}
	confirm := get(router, w.Header().Get("Location"), 200, signed)
	_, query, found := strings.Cut(confirm.Body.String(), `action="?`)
	if !found {
		t.Fatal("missing browser confirmation")
	}
	query, _, _ = strings.Cut(query, `"`)
	post := httptest.NewRequest(http.MethodPost, opts.LogoutOrigin+opts.Endpoints.Logout+"?"+html.UnescapeString(query), nil)
	post.Header.Set("Origin", opts.LogoutOrigin)
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(signed)
	out := httptest.NewRecorder()
	router.ServeHTTP(out, post)
	if out.Code != 200 || backend.revoked != (SessionRevoke{Scope: RevokeSessionToken, Token: session.Token}) || len(out.Result().Cookies()) != 1 || out.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("center did not revoke browser and clear cookie")
	}
	for _, id := range apps {
		r := httptest.NewRequest(http.MethodGet, "https://"+id+".example.com/", nil)
		r.AddCookie(signed)
		if info, err := ResolveSessionCookie(r, opts.Cookie, backend); err != nil || info != nil {
			t.Fatal("revoked cookie accepted")
		}
	}
}

// TestSharedCookieInactiveLogin redirects invalid cookies and inactive sessions to the login page. TestSharedCookieInactiveLogin 验证无效 Cookie 和失效会话自动跳转登录页。
func TestSharedCookieInactiveLogin(t *testing.T) {
	const page = "https://app.example.com/orders?tab=open"
	backend := &sharedTestBackend{}
	opts := DefaultHTTPOptions()
	opts.Cookie = CookieOptions{Domain: "example.com", SecretKey: "cookie-key", Secure: true}
	opts.Sessions, opts.LoginPageURL, opts.SecretKey = backend, "/login", "request-key"
	opts.Params.SharedCookieMiss = "unresolved"
	opts.Clients["app"] = Client{SharedCookie: true, AllowOrigins: []string{"https://app.example.com"}}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Sessions: backend, Cookie: opts.Cookie,
		Client: ClientConfig{ClientID: "app", ServerURL: "https://center.example.com", Params: opts.Params, CheckSign: true, SecretKey: opts.SecretKey}}
	browser, err := cfg.NewBrowserClient(BrowserClientOptions{Origin: "https://app.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/orders", browser.RequireLogin(), func(*gin.Context) { t.Fatal("inactive session reached the page") })
	centerRouter := center.Handler()
	signed := sharedTestCookie(opts.Cookie, "token")

	// The legacy endpoint must not widen a shared-cookie logout to the whole account. 旧入口不能把模式一的退出范围扩大到整个账号。
	backend.current = &SessionInfo{LoginID: "alice", Token: "token"}
	legacy, err := browser.app.SignoutURL("", nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, legacy, nil)
	req.AddCookie(signed)
	recorder := httptest.NewRecorder()
	centerRouter.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusConflict || backend.current == nil || len(recorder.Result().Cookies()) != 0 {
		t.Fatal("legacy logout accepted a shared-cookie client")
	}

	past := time.Now().Add(-time.Minute)
	expired := &http.Cookie{Name: signed.Name, Value: encodeLoginIDCookie("token", opts.Cookie.SecretKey, past)}
	for _, tc := range []struct {
		name    string
		cookie  *http.Cookie
		session *SessionInfo
	}{
		{"invalid signature", sharedTestCookie(CookieOptions{SecretKey: "different"}, "token"), &SessionInfo{Token: "token", LoginID: "alice"}},
		{"expired cookie", expired, &SessionInfo{Token: "token", LoginID: "alice"}},
		{"missing session", signed, nil},
		{"expired session", signed, &SessionInfo{Token: "token", LoginID: "alice", ExpiresAt: past}},
		{"idle session", signed, &SessionInfo{Token: "token", LoginID: "alice", ActiveExpiresAt: past}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend.current = tc.session
			request := httptest.NewRequest(http.MethodGet, page, nil)
			request.AddCookie(tc.cookie)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, request)
			location, err := w.Result().Location()
			if err != nil || w.Code != 302 || location.Query().Get("unresolved") != "1" || location.Query().Get("redirect") != page {
				t.Fatal("application did not redirect to authorization")
			}
			request = httptest.NewRequest(http.MethodGet, location.String(), nil)
			request.AddCookie(tc.cookie)
			w = httptest.NewRecorder()
			centerRouter.ServeHTTP(w, request)
			login, err := w.Result().Location()
			if err != nil || w.Code != 302 || login.Path != "/login" || login.Query().Get(opts.Params.Back) != location.RequestURI() {
				t.Fatal("center did not redirect to login with the original authorization")
			}
		})
	}
}

// TestSharedCookieSessionMismatch allows one return before stopping a repeated redirect. TestSharedCookieSessionMismatch 验证首次自动返回后阻止同一会话反复跳转。
func TestSharedCookieSessionMismatch(t *testing.T) {
	const origin = "https://app.example.com"
	const page = origin + "/orders?page=2&tag=x&tag=y"
	store := NewMemoryStorage()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: store, Namespace: "center"}, CookieOptions{Domain: "example.com", Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	app := Application{Deployment: DeploymentSharedCookie, ClientID: "app", Origin: origin, SecretKey: "request-key"}
	opts.LoginPageURL = "/login"
	opts.Clients["app"], err = app.Registration()
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	session, err := opts.Sessions.Create(context.Background(), SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: opts.Cookie.Name, Value: session.Token}
	other, err := NewSharedCookieBackend(SessionBackendOptions{Storage: store, Namespace: "other"})
	if err != nil {
		t.Fatal(err)
	}
	browser, err := app.NewBrowserClient(ApplicationOptions{
		ServerURL: "https://center.example.com", Storage: store, Cookie: opts.Cookie,
		Sessions: other,
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/orders", browser.RequireLogin(), func(*gin.Context) { t.Fatal("unresolved session reached the page") })
	visit := func(handler http.Handler, target string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	centerRouter := center.Handler()
	automatic := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		w := visit(router, target)
		link, err := w.Result().Location()
		if err != nil || w.Code != http.StatusFound || link.Host != "center.example.com" ||
			link.Query().Get(opts.Params.SharedCookieMiss) != "1" || link.Query().Get(opts.Params.Redirect) != target ||
			len(w.Result().Cookies()) != 0 || strings.Contains(link.String(), cookie.Value) || strings.Contains(link.String(), session.Token) {
			t.Fatal("expected an automatic redirect without sharing credentials in the URL")
		}
		return visit(centerRouter, link.String())
	}
	if w := automatic(page); w.Code != http.StatusFound || w.Header().Get("Location") != page {
		t.Fatal("first return lost the page or query")
	}

	// A different center replica must still recognize the previous return. 另一台认证中心也应识别前一次跳转。
	replica := NewServer()
	defer replica.Close()
	opts.ReplayProtection = newReplayTestProtection(t, store)
	second, err := NewHTTPServerChecked(replica, opts)
	if err != nil {
		t.Fatal(err)
	}
	centerRouter = second.Handler()
	if w := automatic(page); w.Code != http.StatusConflict || w.Header().Get("Location") != "" ||
		len(w.Result().Cookies()) != 0 || !strings.Contains(w.Body.String(), ErrSharedLoginLoop.Error()) {
		t.Fatal("repeated authorization did not stop the loop")
	}
	if w := automatic(page + "&view=other"); w.Code != http.StatusFound {
		t.Fatal("another destination was blocked")
	}

	// Revocation must lead to login even while a previous return is recorded. 即使保留着上一轮的跳转记录，撤销会话后仍应进入登录页。
	if err := opts.Sessions.Revoke(context.Background(), SessionRevoke{Scope: RevokeSessionToken, Token: session.Token}); err != nil {
		t.Fatal(err)
	}
	if w := automatic(page); w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "/login?") {
		t.Fatal("a revoked session did not reach login")
	}
	replacement, err := opts.Sessions.Create(context.Background(), SessionCreate{LoginID: session.LoginID})
	if err != nil {
		t.Fatal(err)
	}
	cookie = &http.Cookie{Name: opts.Cookie.Name, Value: replacement.Token}
	if w := automatic(page); w.Code != http.StatusFound || w.Header().Get("Location") != page {
		t.Fatal("a new session inherited the previous redirect guard")
	}
}

// TestSharedCookieReturnStorage checks the ordinary protocol store without replay protection. TestSharedCookieReturnStorage 验证未启用防重放时使用普通协议存储。
func TestSharedCookieReturnStorage(t *testing.T) {
	server := NewServer(WithStorage(&basicSSOStorage{inner: NewMemoryStorage()}))
	defer server.Close()
	h := &HTTPServer{server: server}
	r := httptest.NewRequest(http.MethodGet, "/sso/authorize", nil)
	for _, id := range []string{"alpha", "beta"} {
		if err := h.guardSharedReturn(r, id, "token", "https://app.example.com/"); err != nil {
			t.Fatal(err)
		}
		if err := h.guardSharedReturn(r, id, "token", "https://app.example.com/"); !errors.Is(err, ErrSharedLoginLoop) {
			t.Fatalf("expected a repeated return for %s, got %v", id, err)
		}
	}
}

// TestSharedCookieDirectReturn checks application origin and cookie path restrictions. TestSharedCookieDirectReturn 检查应用来源和共享 Cookie 路径限制。
func TestSharedCookieDirectReturn(t *testing.T) {
	opts := DefaultHTTPOptions()
	opts.Sessions = deploymentTestBackend{}
	opts.Cookie = CookieOptions{Domain: "example.com", Path: "/app", Secure: true}
	h := &HTTPServer{options: opts}
	const origin = "https://app.example.com"
	client := &Client{ClientID: "app", SharedCookie: true, AllowOrigins: []string{origin}}
	p := opts.Params
	values := url.Values{p.Client: {"app"}, p.Deployment: {string(DeploymentSharedCookie)}, p.Redirect: {origin + "/app/orders?x=1"}}
	if err := h.validateSharedAuthorization(client, values); err != nil {
		t.Fatal(err)
	}
	values.Set(p.Back, "state")
	if !errors.Is(h.validateSharedAuthorization(client, values), ErrInvalidRequest) {
		t.Fatal("accepted callback state")
	}
	values.Del(p.Back)
	values.Set(p.SharedCookieMiss, "invalid")
	if !errors.Is(h.validateSharedAuthorization(client, values), ErrInvalidRequest) {
		t.Fatal("accepted invalid shared cookie marker")
	}
	values.Del(p.SharedCookieMiss)
	for _, target := range []string{
		"https://other.example.com/app", origin + ":8443/app", origin + "/application",
		origin + "/app/../outside", origin + "/app#fragment",
	} {
		values.Set(p.Redirect, target)
		if !errors.Is(h.validateSharedAuthorization(client, values), ErrInvalidRedirectURI) {
			t.Fatalf("accepted return to %s", target)
		}
	}
}

// TestSharedCookieConfiguration rejects conflicting identity sources and unreachable cookies. TestSharedCookieConfiguration 拒绝冲突的身份来源和无法送达的 Cookie。
func TestSharedCookieConfiguration(t *testing.T) {
	opts := DefaultHTTPOptions()
	opts.SecretKey = "request-key"
	opts.Cookie = CookieOptions{Domain: "example.com", SecretKey: "cookie-key", Secure: true}
	opts.Clients["app"] = Client{SharedCookie: true, AllowOrigins: []string{"https://app.example.com"}}
	if !errors.Is(opts.Validate(), ErrSSOConfig) {
		t.Fatal("missing backend accepted")
	}
	opts.Sessions = deploymentTestBackend{}
	opts.LoginIDResolver = LoginIDFromCookie(opts.Cookie)
	if !errors.Is(opts.Validate(), ErrSSOConfig) {
		t.Fatal("conflicting resolver accepted")
	}
	opts.LoginIDResolver = nil
	cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Client: ClientConfig{ClientID: "app", ServerURL: "https://center.example.com"}, Sessions: opts.Sessions, Cookie: opts.Cookie}
	for _, target := range []string{"https://badexample.com", "http://app.example.com", "https://app.example.com/callback", "https://app.example.com?x=1"} {
		opts.Clients["app"].AllowOrigins[0] = target
		if !errors.Is(opts.Validate(), ErrInvalidRedirectURI) {
			t.Fatalf("center accepted %s", target)
		}
		if _, err := cfg.NewBrowserClient(BrowserClientOptions{Origin: target}); !errors.Is(err, ErrBrowserConfig) {
			t.Fatalf("origin %s: %v", target, err)
		}
	}
	cfg.Cookie.Path = "/sso/authorize"
	if !errors.Is(cfg.Validate(), ErrSSOConfig) {
		t.Fatal("cookie missing logout accepted")
	}
}
