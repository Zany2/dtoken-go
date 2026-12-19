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
	session := &SessionInfo{LoginID: "alice", Token: "private-center-token", ActiveExpiresAt: time.Now().Add(time.Hour)}
	backend := &sharedTestBackend{current: session}
	opts := DefaultHTTPOptions()
	opts.Cookie.Domain, opts.Cookie.SecretKey, opts.Cookie.Secure = "example.com", "cookie-key", true
	opts.SecretKey, opts.LoginPageURL, opts.Sessions = "request-key", "/login", backend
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
		opts.Clients[id] = Client{SharedCookie: true, RedirectURIs: []string{"https://" + id + ".example.com/sso/callback"}}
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
		callback := opts.Clients[id].RedirectURIs[0]
		cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Sessions: backend, Cookie: opts.Cookie,
			Client: ClientConfig{ClientID: id, ServerURL: "https://center.example.com", CheckSign: true, SecretKey: opts.SecretKey, ReplayProtection: opts.ReplayProtection}}
		browser, err = cfg.NewBrowserClient(BrowserClientOptions{Storage: NewMemoryStorage(), CallbackURL: callback, StateCookie: CookieOptions{SecretKey: "state-key"}})
		if err != nil {
			t.Fatal(err)
		}
		begin := func() (string, *http.Cookie) {
			t.Helper()
			w := httptest.NewRecorder()
			c := ginTestContext(w, httptest.NewRequest(http.MethodGet, origin+"/login", nil))
			if err := browser.BeginLogin(c, "/orders?page=2", nil); err != nil {
				t.Fatal(err)
			}
			return w.Header().Get("Location"), w.Result().Cookies()[0]
		}
		target, binding := begin()
		if !strings.HasPrefix(get(router, target, 302).Header().Get("Location"), "/login?") {
			t.Fatal("missing login redirect")
		}
		backend.failure = errors.New("private failure")
		get(router, target, 500, signed)
		backend.failure = nil
		result := get(router, target, 302, signed).Header().Get("Location")
		u, err := url.Parse(result)
		if err != nil || !strings.HasPrefix(result, callback+"?") || len(u.Query()) != 2 || u.Query().Get("back") == "" || u.Query().Get("sign") == "" || strings.Contains(result, session.Token) || strings.Contains(result, session.LoginID) {
			t.Fatalf("unexpected return: %s", result)
		}
		get(router, target, 401, signed)

		handler := ginTestHandler(browser.CallbackHandler(nil))
		get(handler, result, 401, binding)
		get(handler, result+"a", 401, binding, signed)
		get(handler, result+"&ticket=unexpected", 400, binding, signed)
		backend.current = &SessionInfo{LoginID: session.LoginID, Token: "another-token"}
		get(handler, result, 401, binding, sharedTestCookie(opts.Cookie, backend.current.Token))
		backend.current = session
		if got := get(handler, result, 303, binding, signed).Header().Get("Location"); got != "/orders?page=2" {
			t.Fatal(got)
		}
		get(handler, result, 400, binding, signed)

		allowed = false
		denied, _ := begin()
		get(router, denied, 403, signed)
		allowed = true
		if _, err := server.GenerateTicket(context.Background(), id, "alice", callback, nil, nil); !errors.Is(err, ErrModeUnsupported) {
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
	ginTestHandler(browser.LogoutHandler(nil, true, "/"))(w, req)
	if w.Code != 303 || len(w.Result().Cookies()) != 0 || backend.current == nil {
		t.Fatal("shared session cleared before center logout")
	}
	out := get(router, w.Header().Get("Location"), 200, signed)
	if backend.revoked != (SessionRevoke{Scope: RevokeSessionAccount, LoginID: "alice"}) || len(out.Result().Cookies()) != 1 || out.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatal("center did not revoke account and clear cookie")
	}
	for _, id := range apps {
		r := httptest.NewRequest(http.MethodGet, "https://"+id+".example.com/", nil)
		r.AddCookie(signed)
		if info, err := ResolveSessionCookie(r, opts.Cookie, backend); err != nil || info != nil {
			t.Fatal("revoked cookie accepted")
		}
	}
}

// TestSharedCookieConfiguration rejects conflicting identity sources and unreachable cookies. TestSharedCookieConfiguration 拒绝冲突的身份来源和无法送达的 Cookie。
func TestSharedCookieConfiguration(t *testing.T) {
	opts := DefaultHTTPOptions()
	opts.SecretKey = "request-key"
	opts.Cookie = CookieOptions{Domain: "example.com", SecretKey: "cookie-key", Secure: true}
	opts.Clients["app"] = Client{SharedCookie: true, RedirectURIs: []string{"https://app.example.com/callback"}}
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
	for _, target := range []string{"https://badexample.com/callback", "http://app.example.com/callback", "https://app.example.com/callback?x=1"} {
		opts.Clients["app"].RedirectURIs[0] = target
		if !errors.Is(opts.Validate(), ErrInvalidRedirectURI) {
			t.Fatalf("center accepted %s", target)
		}
		if _, err := cfg.NewBrowserClient(BrowserClientOptions{Storage: NewMemoryStorage(), CallbackURL: target, StateCookie: CookieOptions{SecretKey: "state-key"}}); !errors.Is(err, ErrBrowserConfig) {
			t.Fatalf("callback %s: %v", target, err)
		}
	}
	cfg.Cookie.Path = "/sso/authorize"
	if !errors.Is(cfg.Validate(), ErrSSOConfig) {
		t.Fatal("cookie missing logout accepted")
	}
}
