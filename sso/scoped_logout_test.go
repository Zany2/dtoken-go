package sso

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestManagedHTTPGlobalLogout confirms the existing logout scope before revoking either signed or UUID application sessions. TestManagedHTTPGlobalLogout 验证签名与 UUID 应用会话均先确认既有退出范围，再执行撤销。
func TestManagedHTTPGlobalLogout(t *testing.T) {
	for _, tc := range []struct {
		name                string
		centerUUID, appUUID bool
		scope               LogoutScope
	}{
		{"signed-center/signed-app", false, false, LogoutScopeBrowser},
		{"uuid-center/signed-app", true, false, LogoutScopeBrowser},
		{"signed-center/explicit-account", false, false, LogoutScopeAccount},
		{"signed-center/uuid-app", false, true, LogoutScopeBrowser},
		{"uuid-center/uuid-app", true, true, LogoutScopeBrowser},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const centerOrigin = "https://center.test"
			const appOrigin = "https://alpha.test"
			app := Application{Deployment: DeploymentHTTP, ClientID: "alpha", SecretKey: "request-key",
				CallbackURL: appOrigin + "/callback", LogoutCallbackURL: appOrigin + "/notify"}
			registration, err := app.Registration()
			if err != nil {
				t.Fatal(err)
			}
			registration.BrowserLogout, registration.LogoutRedirectURI = true, appOrigin+"/done"

			newCenter, cookie := NewCenterOptions, CookieOptions{SecretKey: "center-cookie", Secure: true}
			if tc.centerUUID {
				newCenter, cookie.SecretKey = NewIndependentCenterOptions, ""
			}
			opts, err := newCenter(SessionBackendOptions{Storage: NewMemoryStorage()}, cookie)
			if err != nil {
				t.Fatal(err)
			}
			opts.LogoutOrigin, opts.Clients[app.ClientID] = centerOrigin, registration
			var observed LogoutResult
			opts.OnLogoutResult = func(_ *http.Request, result LogoutResult) { observed = result }
			application := ApplicationOptions{ServerURL: centerOrigin, Storage: NewMemoryStorage(),
				StateCookie: CookieOptions{SecretKey: "state-key"}}
			if !tc.appUUID {
				application.Cookie.SecretKey = "application-cookie"
			}
			browser, err := app.NewBrowserClient(application)
			if err != nil {
				t.Fatal(err)
			}
			var deliveries atomic.Int32
			opts.LogoutHTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				deliveries.Add(1)
				w := httptest.NewRecorder()
				ginTestHandler(browser.LogoutCallbackHandler())(w, r)
				return w.Result(), nil
			})}
			server := NewServer(WithStorage(NewMemoryStorage()))
			defer server.Close()
			center, err := NewHTTPServerChecked(server, opts)
			if err != nil {
				t.Fatal(err)
			}

			// Two logins of one account distinguish browser logout from account logout. 同账号两次登录用于区分浏览器退出与账号退出。
			var logins, terminals []*SessionInfo
			for range 2 {
				login, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
				if err != nil {
					t.Fatal(err)
				}
				grant := &SessionGrant{Independent: true, ClientID: app.ClientID, CenterID: login.LoginID,
					CenterSessionID: login.CenterSessionID, ExpiresAt: login.ExpiresAt}
				terminal, err := browser.shared.Sessions.Create(ctx, SessionCreate{
					LoginID: "local-alice", ClientID: app.ClientID, Grant: grant})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := server.registerClientSession(ctx, login.LoginID, app.ClientID, app.LogoutCallbackURL, grant, 0); err != nil {
					t.Fatal(err)
				}
				logins, terminals = append(logins, login), append(terminals, terminal)
			}
			active := func(first, second bool) {
				t.Helper()
				for i, want := range []bool{first, second} {
					login, err := opts.Sessions.Resolve(ctx, logins[i].Token)
					if err != nil || (login != nil) != want {
						t.Fatalf("center login %d active=%v, want %v: %v", i, login != nil, want, err)
					}
					terminal, err := browser.shared.Sessions.Resolve(ctx, terminals[i].Token)
					if err != nil || (terminal != nil) != want {
						t.Fatalf("application login %d active=%v, want %v: %v", i, terminal != nil, want, err)
					}
				}
			}
			localCookie := &http.Cookie{Name: browser.shared.Cookie.Name, Value: terminals[0].Token}
			if !tc.appUUID {
				localCookie = sharedTestCookie(browser.shared.Cookie, terminals[0].Token)
			}
			centerCookie := &http.Cookie{Name: opts.Cookie.Name, Value: logins[0].Token}
			if !tc.centerUUID {
				centerCookie = sharedTestCookie(opts.Cookie, logins[0].Token)
			}

			request := httptest.NewRequest(http.MethodPost, appOrigin+"/logout", nil)
			request.Header.Set("Origin", appOrigin)
			request.AddCookie(localCookie)
			start := httptest.NewRecorder()
			handler := browser.LogoutHandler(nil, true, "/done")
			if tc.scope == LogoutScopeAccount {
				handler = browser.ScopedLogoutHandler(tc.scope, "/done")
			}
			ginTestHandler(handler)(start, request)
			target, err := start.Result().Location()
			if err != nil || start.Code != http.StatusSeeOther || len(start.Result().Cookies()) != 0 {
				t.Fatalf("logout initiation: %d %s: %v", start.Code, start.Body.String(), err)
			}
			if target.Query().Get(opts.Params.LogoutScope) != string(tc.scope) || target.Query().Get(opts.Params.Redirect) != appOrigin+"/done" {
				t.Fatal("incorrect logout scope or return URL")
			}
			active(true, true)

			request = httptest.NewRequest(http.MethodGet, target.String(), nil)
			request.AddCookie(centerCookie)
			confirmation := httptest.NewRecorder()
			ginTestHandler(center.HandleLogout)(confirmation, request)
			_, form, ok := strings.Cut(confirmation.Body.String(), `action="?`)
			if confirmation.Code != http.StatusOK || !ok || len(confirmation.Result().Cookies()) != 0 || deliveries.Load() != 0 {
				t.Fatalf("logout confirmation: %d %s", confirmation.Code, confirmation.Body.String())
			}
			active(true, true)

			query, _, _ := strings.Cut(form, `"`)
			request = httptest.NewRequest(http.MethodPost, centerOrigin+opts.Endpoints.Logout+"?"+html.UnescapeString(query), nil)
			request.Header.Set("Origin", centerOrigin)
			request.AddCookie(centerCookie)
			completed := httptest.NewRecorder()
			ginTestHandler(center.HandleLogout)(completed, request)
			wantDeliveries := int32(2)
			if tc.scope == LogoutScopeBrowser {
				wantDeliveries = 1
			}
			if completed.Code != http.StatusSeeOther || completed.Header().Get("Location") != appOrigin+"/done" ||
				observed.Stage != "complete" || observed.Scope != tc.scope || !observed.CenterRevoked || deliveries.Load() != wantDeliveries {
				t.Fatalf("logout completion: %d %s, stage=%s, deliveries=%d", completed.Code, completed.Body.String(), observed.Stage, deliveries.Load())
			}
			active(false, tc.scope == LogoutScopeBrowser)
		})
	}
}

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
	const partner = "https://partner.test/notify"
	opts.Clients["partner"] = Client{IndependentCallbackURL: partner, BrowserLogout: true, SecretKey: "partner-key", RedirectURIs: []string{"https://partner.test/callback"}}

	var observed LogoutResult
	opts.OnLogoutResult = func(_ *http.Request, r LogoutResult) { observed = r }
	apps := map[string]*BrowserClient{}
	var unavailable, lostAck atomic.Bool
	var deliveries atomic.Int32
	opts.LogoutHTTPClient = &http.Client{Transport: logoutReviewTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.String() == partner {
			if unavailable.Load() {
				return nil, errors.New("private delivery error")
			}
			return httptest.NewRecorder().Result(), nil
		}
		if r.URL.String() != notify || r.Method != "POST" {
			return nil, ErrInvalidCallbackURL
		}
		deliveries.Add(1)
		w := httptest.NewRecorder()
		ginTestHandler(apps["remote"].LogoutCallbackHandler())(w, r)
		if lostAck.Load() {
			return nil, errors.New("private delivery error")
		}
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

	// Deliver to one application while another is unavailable. 一个应用成功退出，另一个应用暂时无法接收通知。
	grant := &SessionGrant{Independent: true, ClientID: "partner", CenterID: "alice", CenterSessionID: a.session.CenterSessionID, ExpiresAt: a.session.ExpiresAt}
	if _, err := server.registerClientSession(ctx, "alice", "partner", partner, grant, 0); err != nil {
		t.Fatal(err)
	}
	unavailable.Store(true)
	retry := confirm(a, target)
	atCenter(a, "POST", retry, origin, 500)
	if observed.Stage != "notifications" || observed.CenterRevoked || observed.Notifications == nil || observed.Notifications.Complete {
		t.Fatal("delivery failure reported as success")
	}
	active(a, "portal", true)
	active(a, "remote", false)
	active(b, "remote", true)
	key := server.logoutRetryKey("alice", a.session.CenterSessionID, "remote")
	if ttl, err := protocol.TTL(ctx, key); err != nil || ttl <= 0 || ttl > time.Until(a.session.ExpiresAt)+time.Second {
		t.Fatalf("unexpected retry lifetime: %v %v", ttl, err)
	}
	if ticket(issue(b, "remote")) == "" {
		t.Fatal("unrelated browser could not authorize")
	}
	atCenter(a, "POST", retry, origin, 401)
	unavailable.Store(false)
	recoverLogout := func(p *profile, scope LogoutScope, old string) string {
		t.Helper()
		r := issue(p, "remote")
		if r.URL.String() == old || r.URL.Scheme+"://"+r.URL.Host+r.URL.Path != origin+opts.Endpoints.Logout ||
			r.URL.Query().Get(opts.Params.LogoutScope) != string(scope) || ticket(r) != "" {
			t.Fatal("expected a fresh confirmation for the original logout scope")
		}
		return confirm(p, r.URL.String())
	}
	fresh := recoverLogout(a, LogoutScopeBrowser, target)
	active(a, "portal", true)
	active(a, "remote", false)
	atCenter(b, "POST", fresh, origin, 400)
	out := atCenter(a, "POST", fresh, origin, 200)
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
	lostAck.Store(true)
	atCenter(b, "POST", confirm(b, account), origin, 500)
	lostAck.Store(false)
	active(b, "remote", false)
	active(c, "remote", false)
	active(c, "portal", true)
	atCenter(c, "POST", recoverLogout(c, LogoutScopeAccount, account), origin, 200)
	if observed.Scope != LogoutScopeAccount || observed.Stage != "complete" || deliveries.Load() != 6 {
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

// TestLogoutRetryNavigation preserves the center prefix and ignores unrelated or expired bindings. TestLogoutRetryNavigation 保留中心挂载前缀，忽略无关及过期绑定。
func TestLogoutRetryNavigation(t *testing.T) {
	ctx := context.Background()
	server := NewServer(WithStorage(NewMemoryStorage()))
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.LogoutOrigin = "https://center.test"
	opts.Cookie.SecretKey = "cookie"
	opts.Sessions = testSessionBackend(t, NewMemoryStorage(), "center")
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	client := Client{ClientID: "alpha", SecretKey: "key", IndependentCallbackURL: "https://alpha.test/notify",
		RedirectURIs: []string{"https://alpha.test/callback"}, LogoutRedirectURI: "https://alpha.test/done", BrowserLogout: true}
	opts.Clients[client.ClientID] = client
	h, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	binding := ClientSession{LoginID: "alice", CenterSessionID: "one", ClientID: client.ClientID, GrantExpiresAt: time.Now().Add(time.Hour)}
	expired := binding
	expired.CenterSessionID, expired.GrantExpiresAt = "expired", time.Now().Add(-time.Minute)
	result := LogoutResult{Scope: LogoutScopeBrowser, Notifications: &LogoutNotificationReport{Clients: []LogoutCallbackResult{{Attempts: 1}, {Attempts: 1}}}}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	h.recordLogoutRetry(canceled, []ClientSession{binding, expired}, &result)
	if result.Cause != nil {
		t.Fatal(result.Cause)
	}
	p := opts.Params
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.PostForm = url.Values{p.Back: {"/gateway" + opts.Endpoints.Authorize + "?login=1"}}
	grant := &SessionGrant{Independent: true, CenterID: "alice", CenterSessionID: "one", ClientID: client.ClientID}
	target, err := h.retryLogoutURL(req, &client, grant)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil || u.Scheme+"://"+u.Host+u.Path != opts.LogoutOrigin+"/gateway"+opts.Endpoints.Logout ||
		u.Query().Get(p.Redirect) != client.LogoutRedirectURI || u.Query().Get(p.LogoutScope) != string(LogoutScopeBrowser) {
		t.Fatal("lost center prefix or application redirect")
	}
	if err := h.verifyRequest(ctx, u.Query(), actionScopedLogout, false); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"expired", "new"} {
		grant.CenterSessionID = link
		if target, err := h.retryLogoutURL(req, &client, grant); err != nil || target != "" {
			t.Fatalf("unexpected recovery for %s: %v", link, err)
		}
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
