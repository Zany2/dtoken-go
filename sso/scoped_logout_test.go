package sso

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestScopedLogoutMixed exercises two browsers of one account across all three deployments. TestScopedLogoutMixed 覆盖同一账号在两个浏览器和三种部署间的分范围注销。
func TestScopedLogoutMixed(t *testing.T) {
	ctx := context.Background()
	const origin = "https://login.center.test"
	const notify = "https://app.remote.test/notify"
	sites := map[string]string{"portal": "https://app.center.test", "store": "https://app.store.test", "remote": "https://app.remote.test"}
	protocol, auth := NewMemoryStorage(), NewMemoryStorage()
	server := NewServer(WithStorage(protocol))
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.Cookie.Domain, opts.Cookie.SecretKey, opts.Cookie.Secure = "center.test", "cookie-key", true
	opts.Sessions = testSessionBackend(t, auth, "company")
	opts.LogoutOrigin = origin
	opts.ReplayProtection = newReplayTestProtection(t, protocol)
	opts.Params.LogoutScope = "exitScope"
	opts.LogoutCallbackBestEffort = true
	opts.Clients["portal"] = Client{SharedCookie: true, SecretKey: "portal-key", AllowOrigins: []string{sites["portal"]}}
	opts.Clients["store"] = Client{SharedStore: true, SecretKey: "store-key", RedirectURIs: []string{sites["store"] + "/callback"}}
	opts.Clients["remote"] = Client{IndependentCallbackURL: notify, BrowserLogout: true, SecretKey: "remote-key", RedirectURIs: []string{sites["remote"] + "/callback"}}

	var observed LogoutResult
	opts.OnLogoutResult = func(_ *http.Request, r LogoutResult) { observed = r }
	apps := map[string]*BrowserClient{}
	var unavailable atomic.Bool
	var deliveries atomic.Int32
	opts.LogoutHTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.String() != notify || r.Method != "POST" {
			return nil, ErrInvalidCallbackURL
		}
		deliveries.Add(1)
		if unavailable.Load() {
			return nil, errors.New("private delivery error")
		}
		w := httptest.NewRecorder()
		ginTestHandler(apps["remote"].LogoutCallbackHandler())(w, r)
		if r.Form.Get("exitScope") != string(LogoutScopeBrowser) && r.Form.Get("exitScope") != string(LogoutScopeAccount) {
			return nil, ErrInvalidRequest
		}
		return w.Result(), nil
	})}
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := NewExchangeService(server, center.exchangeCore(nil).options)
	if err != nil {
		t.Fatal(err)
	}
	for id, site := range sites {
		client := DefaultClientConfig()
		client.ClientID, client.ServerURL, client.SecretKey, client.Params = id, origin, id+"-key", opts.Params
		client.ReplayProtection = newReplayTestProtection(t, nil)
		cfg := DeploymentConfig{Sessions: testSessionBackend(t, auth, "company"), Cookie: CookieOptions{SecretKey: id + "-cookie"}}
		switch id {
		case "portal":
			cfg.Deployment, cfg.Cookie = DeploymentSharedCookie, opts.Cookie
		case "store":
			cfg.Deployment = DeploymentSharedStore
			client.ExchangeService = exchange
		case "remote":
			cfg.Deployment = DeploymentHTTP
			cfg.Sessions = testSessionBackend(t, NewMemoryStorage(), "remote")
			cfg.MapLoginID = func(_ context.Context, id string) (string, error) { return "mapped-" + id, nil }
			client.RegisterCallback, client.LogoutCallbackURL = true, notify
			client.HTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				w := httptest.NewRecorder()
				ginTestHandler(center.HandleToken)(w, r)
				return w.Result(), nil
			})}
		}
		cfg.Client = client
		options := BrowserClientOptions{Origin: site}
		if id != "portal" {
			options = BrowserClientOptions{CallbackURL: site + "/callback", PKCE: true, Storage: NewMemoryStorage(), StateCookie: CookieOptions{SecretKey: "state-" + id}}
		}
		apps[id], err = cfg.NewBrowserClient(options)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Each browser keeps separate application cookies, including stale cookies after remote logout. 两个浏览器独立保管 Cookie，远端退出后也保留原 Cookie 供验证。
	type profile struct {
		session *SessionInfo
		cookies map[string]*http.Cookie
	}
	issue := func(p *profile, id string) *http.Request {
		t.Helper()
		start := httptest.NewRecorder()
		if err := apps[id].BeginLogin(ginTestContext(start, httptest.NewRequest("GET", sites[id]+"/", nil)), "/", nil); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", start.Header().Get("Location"), nil)
		req.AddCookie(p.cookies["portal"])
		w := httptest.NewRecorder()
		ginTestHandler(center.HandleAuthorize)(w, req)
		if w.Code != 302 {
			t.Fatalf("%s authorize: %d %s", id, w.Code, w.Body.String())
		}
		r := httptest.NewRequest("GET", w.Header().Get("Location"), nil)
		r.AddCookie(start.Result().Cookies()[0])
		return r
	}
	visit := func(p *profile, id string) {
		t.Helper()
		w := httptest.NewRecorder()
		if _, err := apps[id].CompleteLogin(ginTestContext(w, issue(p, id))); err != nil {
			t.Fatalf("%s callback: %v", id, err)
		}
		for _, cookie := range w.Result().Cookies() {
			if cookie.MaxAge > 0 {
				p.cookies[id] = cookie
			}
		}
		if p.cookies[id] == nil {
			t.Fatalf("missing %s cookie", id)
		}
	}
	login := func() *profile {
		t.Helper()
		current, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		p := &profile{current, map[string]*http.Cookie{"portal": sharedTestCookie(opts.Cookie, current.Token)}}
		visit(p, "store")
		visit(p, "remote")
		return p
	}
	active := func(p *profile, id string, want bool) {
		t.Helper()
		r := httptest.NewRequest("GET", sites[id]+"/", nil)
		r.AddCookie(p.cookies[id])
		info, err := apps[id].ResolveSession(r)
		if err != nil || (info != nil) != want {
			t.Fatalf("%s active=%v want %v: %v", id, info != nil, want, err)
		}
	}
	postApp := func(p *profile, id string, scope LogoutScope, returnTo string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", sites[id]+"/logout", nil)
		req.Header.Set("Origin", sites[id])
		req.AddCookie(p.cookies[id])
		w := httptest.NewRecorder()
		ginTestHandler(apps[id].ScopedLogoutHandler(scope, returnTo))(w, req)
		if w.Code != status || scope != LogoutScopeApplication && len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s start: %d %s", scope, w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	atCenter := func(p *profile, method, target, source string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, nil)
		r.AddCookie(p.cookies["portal"])
		if source != "" {
			r.Header.Set("Origin", source)
		}
		w := httptest.NewRecorder()
		ginTestHandler(center.HandleLogout)(w, r)
		if w.Code != status {
			t.Fatalf("%s returned %d, expected %d: %s", method, w.Code, status, w.Body.String())
		}
		for _, private := range []string{p.session.Token, p.session.CenterSessionID, "alice", "private delivery error"} {
			if strings.Contains(w.Body.String(), private) || strings.Contains(target, private) {
				t.Fatal("private logout data exposed")
			}
		}
		return w
	}
	confirm := func(p *profile, target string) string {
		t.Helper()
		w := atCenter(p, "GET", target, "", 200)
		_, form, ok := strings.Cut(w.Body.String(), `action="?`)
		if !ok || len(w.Result().Cookies()) != 0 {
			t.Fatal("missing confirmation or premature cookie change")
		}
		query, _, _ := strings.Cut(form, `"`)
		return origin + opts.Endpoints.Logout + "?" + html.UnescapeString(query)
	}

	a, b := login(), login()
	postApp(a, "portal", LogoutScopeApplication, "/", 409)
	postApp(a, "store", LogoutScopeApplication, "/done", 303)
	active(a, "store", false)
	active(a, "remote", true)
	active(b, "store", true)
	visit(a, "store")
	first, second := issue(a, "store"), issue(b, "store")
	ticket := func(r *http.Request) string { return r.URL.Query().Get(opts.Params.Ticket) }

	badReturn := postApp(a, "portal", LogoutScopeBrowser, "/unregistered", 303)
	atCenter(a, "GET", badReturn, "", 400)
	target := postApp(a, "portal", LogoutScopeBrowser, "", 303)
	atCenter(b, "GET", target, "", 400)
	action := confirm(a, target)
	atCenter(a, "POST", action, "https://other.test", 403)
	atCenter(a, "POST", target, origin, 400)
	atCenter(a, "POST", strings.Replace(action, "exitScope=browser", "exitScope=account", 1), origin, 401)
	for id := range sites {
		active(a, id, true)
	}
	if deliveries.Load() != 0 {
		t.Fatal("delivery before confirmation")
	}

	// A changed registration cannot turn a browser logout into an account notification. 客户端能力变化不得将浏览器退出扩大为账号通知。
	remote := opts.Clients["remote"]
	remote.ClientID = "remote"
	remote.BrowserLogout = false
	if err := server.RegisterClientChecked(&remote); err != nil {
		t.Fatal(err)
	}
	atCenter(a, "POST", action, origin, 409)
	if observed.Stage != "validation" || deliveries.Load() != 0 {
		t.Fatal("preflight had side effects")
	}
	remote.BrowserLogout = true
	if err := server.RegisterClientChecked(&remote); err != nil {
		t.Fatal(err)
	}
	unavailable.Store(true)
	retry := confirm(a, target)
	atCenter(a, "POST", retry, origin, 500)
	if observed.Stage != "notifications" || observed.CenterRevoked || observed.Notifications == nil || observed.Notifications.Complete {
		t.Fatal("delivery failure reported as success")
	}
	active(a, "portal", true)
	atCenter(a, "POST", retry, origin, 401)
	unavailable.Store(false)
	out := atCenter(a, "POST", confirm(a, target), origin, 200)
	if !observed.CenterRevoked || observed.Scope != LogoutScopeBrowser || observed.Stage != "complete" || len(out.Result().Cookies()) != 1 || deliveries.Load() != 2 {
		t.Fatal("browser logout incomplete")
	}
	for id := range sites {
		active(a, id, false)
		active(b, id, true)
	}
	if _, err := server.ValidateTicket(ctx, ticket(first)); !errors.Is(err, ErrInvalidTicket) {
		t.Fatal("old browser ticket survived")
	}
	if _, err := server.ValidateTicket(ctx, ticket(second)); err != nil {
		t.Fatalf("other ticket: %v", err)
	}
	if _, err := apps["store"].CompleteLogin(ginTestContext(httptest.NewRecorder(), first)); err == nil {
		t.Fatal("delayed login survived logout")
	}
	bindings, err := server.GetClientSessions(ctx, "alice")
	if err != nil || len(bindings) != 1 || bindings[0].CenterSessionID != b.session.CenterSessionID {
		t.Fatal("wrong bindings cleared")
	}

	c := login()
	account := postApp(b, "remote", LogoutScopeAccount, "", 303)
	atCenter(b, "POST", confirm(b, account), origin, 200)
	if observed.Scope != LogoutScopeAccount || observed.Stage != "complete" || deliveries.Load() != 4 {
		t.Fatal("account logout incomplete")
	}
	for id := range sites {
		active(b, id, false)
		active(c, id, false)
	}
	if _, err := server.ValidateTicket(ctx, ticket(second)); !errors.Is(err, ErrInvalidTicket) {
		t.Fatal("account ticket survived")
	}
	if bindings, err := server.GetClientSessions(ctx, "alice"); err != nil || len(bindings) != 0 {
		t.Fatal("account bindings remain")
	}
}

// TestScopedLogoutBoundaries rejects invalid settings, old registrations and changes during delivery. TestScopedLogoutBoundaries 拒绝错误配置、旧登记和投递期间新增的绑定。
func TestScopedLogoutBoundaries(t *testing.T) {
	ctx := context.Background()
	opts := DefaultHTTPOptions()
	opts.Cookie.SecretKey = "cookie"
	opts.LogoutOrigin = "https://center.test"
	opts.Sessions = testSessionBackend(t, NewMemoryStorage(), "center")
	if !errors.Is(opts.Validate(), ErrLogoutScopeUnsupported) {
		t.Fatal("scoped logout requires replay protection")
	}
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	opts.Clients["legacy"] = Client{SecretKey: "key", RedirectURIs: []string{"https://legacy.test/callback"}}
	server := NewServer(WithStorage(NewMemoryStorage()))
	defer server.Close()
	h, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	login, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", opts.LogoutOrigin+opts.Endpoints.Logout, nil)
	r.AddCookie(sharedTestCookie(opts.Cookie, login.Token))
	targets, err := h.browserTargets(ctx, login)
	if err != nil || len(targets) != 0 {
		t.Fatal("unexpected initial targets")
	}
	if _, err := server.RegisterClientSession(ctx, "alice", "legacy", "https://legacy.test/logout"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.browserTargets(ctx, login); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("account-only target: %v", err)
	}
	for _, scope := range []LogoutScope{LogoutScopeBrowser, LogoutScopeAccount} {
		result := LogoutResult{Scope: scope}
		if err := h.revokeLogout(r, login, targets, &result); !errors.Is(err, ErrLogoutTargetsChanged) || result.CenterRevoked {
			t.Fatalf("unconfirmed target removed: %v", err)
		}
	}
	if current, err := opts.Sessions.Resolve(ctx, login.Token); err != nil || current == nil {
		t.Fatal("preflight revoked the login")
	}
	if links, err := server.GetClientSessions(ctx, "alice"); err != nil || len(links) != 1 {
		t.Fatal("unconfirmed binding lost")
	}

	// Opting in excludes the earlier GET operation that immediately signed the account out. 启用确认后拒绝旧版直接退出账号的 GET 请求。
	req := httptest.NewRequest("GET", opts.LogoutOrigin+opts.Endpoints.Logout, nil)
	req.AddCookie(sharedTestCookie(opts.Cookie, login.Token))
	w := httptest.NewRecorder()
	ginTestHandler(h.HandleLogout)(w, req)
	if w.Code != http.StatusConflict || len(w.Result().Cookies()) != 0 {
		t.Fatal("unscoped logout accepted")
	}

	// The same deadline may be decoded in different time zones on different replicas. 不同副本可能用不同时区解码同一截止时间。
	binding := ClientSession{LoginID: "alice", ClientID: "remote", CenterSessionID: login.CenterSessionID,
		BrowserLogout: true, LogoutCallbackURL: "https://remote.test/logout", GrantExpiresAt: time.Now().UTC().Add(time.Hour)}
	if err := server.writeClientSessions(ctx, "alice", []ClientSession{binding}); err != nil {
		t.Fatal(err)
	}
	result := LogoutResult{Scope: LogoutScopeBrowser}
	changed := binding
	changed.GrantExpiresAt = binding.GrantExpiresAt.Add(-time.Minute)
	if err := h.revokeLogout(r, login, []ClientSession{changed}, &result); !errors.Is(err, ErrLogoutTargetsChanged) {
		t.Fatalf("extended grant was not detected: %v", err)
	}
	binding.GrantExpiresAt = binding.GrantExpiresAt.In(time.FixedZone("offset", 8*60*60))
	if err := h.revokeLogout(r, login, []ClientSession{binding}, &result); err != nil || !result.CenterRevoked {
		t.Fatalf("equivalent deadline rejected: %v", err)
	}
}

// TestScopedLogoutRequiresAcknowledgement keeps missing targets visible to explicit logout. TestScopedLogoutRequiresAcknowledgement 验证显式注销不会忽略缺失的通知目标。
func TestScopedLogoutRequiresAcknowledgement(t *testing.T) {
	server := NewServer()
	defer server.Close()
	h := NewHTTPServer(server, DefaultHTTPOptions())
	req := httptest.NewRequest("POST", "/sso/logout", nil)
	for _, scope := range []LogoutScope{LogoutScopeBrowser, LogoutScopeAccount} {
		for _, callback := range []string{"", "https://removed.example/logout"} {
			target := ClientSession{LoginID: "alice", ClientID: "removed", LogoutCallbackURL: callback}
			report, err := h.notifyBindings(req, []ClientSession{target}, scope)
			if err == nil || report.Complete || report.Clients[0].Status != LogoutCallbackFailed {
				t.Fatalf("%s missing acknowledgement: %+v, %v", scope, report, err)
			}
		}
	}
}
