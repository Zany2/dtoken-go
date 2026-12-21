package sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestRegisterWithLogin checks public gateway paths and rejects conflicts before mounting. TestRegisterWithLogin 检查网关公开路径并在挂载前拒绝冲突。
func TestRegisterWithLogin(t *testing.T) {
	const base = "https://login.example.com/gateway"
	server := NewServer()
	defer server.Close()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: NewMemoryStorage()}, CookieOptions{SecretKey: "center"})
	if err != nil {
		t.Fatal(err)
	}
	opts.LoginPageURL = base + "/login"
	opts.Cookie.Path = "/gateway"
	opts.Endpoints.Authorize = "/center/%61uth"
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	page := func(c *gin.Context) { c.String(200, "login") }
	auth := func(context.Context, string, string) (string, error) {
		t.Fatal("invalid form reached authentication")
		return "", nil
	}
	router := gin.New()
	router.Handle("PROPFIND", "/gateway/sso/token", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	if err := center.RegisterWithLogin(router, base, page, auth); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/gateway/login", 200},
		{"POST", "/gateway/login", 403},
		{"POST", "/gateway/center/auth", 405},
		{"PROPFIND", "/gateway/sso/token", 204},
		{"GET", "/gateway/sso/token", 405},
		{"GET", "/sso/token", 404},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status {
			t.Fatalf("%s %s: %d", tc.method, tc.path, w.Code)
		}
	}
	// Compare against Gin itself so a change to Any's method list is visible. 直接对照 Gin 的 Any，及时发现请求方法列表变化。
	reference := gin.New()
	reference.Any("/gateway/sso/token", page)
	for _, route := range reference.Routes() {
		conflict := gin.New()
		conflict.Handle(route.Method, route.Path, page)
		if err := center.RegisterWithLogin(conflict, base, page, auth); !errors.Is(err, ErrSSOConfig) || len(conflict.Routes()) != 1 {
			t.Fatalf("missed %s conflict or mounted partial routes: %v", route.Method, err)
		}
	}
	for _, path := range []string{"/gateway/login", "/gateway/sso/logout", "/gateway/*path"} {
		conflict := gin.New()
		conflict.POST(path, page)
		if err := center.RegisterWithLogin(conflict, base, page, auth); !errors.Is(err, ErrSSOConfig) || len(conflict.Routes()) != 1 {
			t.Fatalf("partial registration at %s: %v", path, err)
		}
	}
	opts.LoginPageURL = "/gateway/center/auth"
	overlap, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	empty := gin.New()
	if err := overlap.RegisterWithLogin(empty, base, page, auth); !errors.Is(err, ErrSSOConfig) || len(empty.Routes()) != 0 {
		t.Fatalf("overlapping login page: %v", err)
	}

	// The login form posts to the page itself, outside the protocol prefix in this configuration. 该配置的登录表单提交至协议前缀之外的登录页本身。
	for _, loginPage := range []string{"/login", "https://login.example.com/gateway-other/login"} {
		opts.LoginPageURL = loginPage
		uncovered, err := NewHTTPServerChecked(server, opts)
		if err != nil {
			t.Fatal(err)
		}
		var detail *ConfigurationError
		err = uncovered.RegisterWithLogin(empty, base, page, auth)
		if !errors.As(err, &detail) || detail.Field != "LoginHandler.Cookie" || len(empty.Routes()) != 0 {
			t.Fatalf("uncovered login POST at %s: %v", loginPage, err)
		}
	}
}

// TestBrowserRoutes checks callback discovery, explicit login and opt-in logout routes. TestBrowserRoutes 检查自动回调、主动登录及按需启用的退出路由。
func TestBrowserRoutes(t *testing.T) {
	const origin = "https://orders.example.org"
	app := Application{
		Deployment: DeploymentHTTP, ClientID: "orders", SecretKey: "signing-key",
		CallbackURL: origin + "/app/callback", LogoutCallbackURL: origin + "/app/notify",
	}
	browser, err := app.NewBrowserClient(ApplicationOptions{
		ServerURL: "https://login.example.com", Storage: NewMemoryStorage(),
		Cookie: CookieOptions{SecretKey: "terminal", Path: "/app"}, StateCookie: CookieOptions{SecretKey: "state"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, options := range []BrowserRoutes{
		{Login: "/app/%63allback"},
		{Login: "/app/:login"},
		{Login: "/app/login", LoginReturnTo: "//example.org"},
		{AccountLogout: "/app/notify"},
		{BrowserLogout: "/app/exit", AccountLogout: "/app/exit"},
		{ApplicationLogout: "/outside"},
		{AccountLogout: "/app/logout", LogoutReturnTo: "https://example.org"},
		{BrowserLogout: "/app/logout", LogoutReturnTo: "/done#fragment"},
	} {
		router := gin.New()
		if err := browser.RegisterRoutes(router, options); !errors.Is(err, ErrSSOConfig) || len(router.Routes()) != 0 {
			t.Fatalf("invalid routes partially mounted: %v", err)
		}
	}
	// The browser follows landing pages with GET, even after a logout POST. 即使通过 POST 退出，浏览器也会用 GET 访问落地页。
	for _, tc := range []struct {
		options BrowserRoutes
		field   string
	}{
		{BrowserRoutes{Login: "/app/start", LoginReturnTo: "/app/start"}, "LoginReturnTo"},
		{BrowserRoutes{Login: "/app/%73tart", LoginReturnTo: "/app/start?tab=1#top"}, "LoginReturnTo"},
		{BrowserRoutes{Login: "/app/start", LoginReturnTo: "/app/other/../%73tart/"}, "LoginReturnTo"},
		{BrowserRoutes{Login: "/app/start", LoginReturnTo: "/app/callback"}, "LoginReturnTo"},
		{BrowserRoutes{ApplicationLogout: "/app/exit", ApplicationReturnTo: "/app/call%62ack#done"}, "ApplicationReturnTo"},
		{BrowserRoutes{BrowserLogout: "/app/exit", LogoutReturnTo: "/app/callback?done=1"}, "LogoutReturnTo"},
		{BrowserRoutes{AccountLogout: "/app/exit", LogoutReturnTo: "/app/%63allback"}, "LogoutReturnTo"},
	} {
		router := gin.New()
		err := browser.RegisterRoutes(router, tc.options)
		var detail *ConfigurationError
		if !errors.Is(err, ErrInvalidReturnTo) || !errors.As(err, &detail) || detail.Field != "BrowserRoutes."+tc.field || len(router.Routes()) != 0 {
			t.Fatalf("%s conflict should fail before registration: %v", tc.field, err)
		}
	}
	router := gin.New()
	if err := browser.RegisterRoutes(router, BrowserRoutes{Login: "/app/start", LoginReturnTo: "/app/orders?tab=all"}); err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for _, route := range router.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	if len(seen) != 3 || !seen["GET /app/callback"] || !seen["POST /app/notify"] || !seen["GET /app/start"] {
		t.Fatalf("unexpected application routes: %v", seen)
	}
	if err := browser.RegisterRoutes(router, BrowserRoutes{}); !errors.Is(err, ErrSSOConfig) || len(router.Routes()) != 3 {
		t.Fatalf("duplicate registration: %v", err)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", origin+"/app/start?back=/other", nil))
	target, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != 302 || target.Path != "/sso/authorize" || len(w.Result().Cookies()) != 1 {
		t.Fatalf("explicit login: %d, %v", w.Code, err)
	}
	req := httptest.NewRequest("GET", app.CallbackURL, nil)
	req.AddCookie(w.Result().Cookies()[0])
	state, err := browser.consumeState(req, target.Query().Get(browser.app.config.Params.Back))
	if err != nil || state.ReturnTo != "/app/orders?tab=all" {
		t.Fatalf("explicit login lost the configured landing page: %v", err)
	}
}

// TestRequireLogin checks GET-only access and request-scoped identities. TestRequireLogin 检查仅允许 GET 访问及登录身份的请求隔离。
func TestRequireLogin(t *testing.T) {
	cookie := CookieOptions{Domain: "example.com", SecretKey: "shared"}
	backend := &sharedTestBackend{current: &SessionInfo{Token: "token", LoginID: "alice"}}
	app := Application{Deployment: DeploymentSharedCookie, ClientID: "portal", SecretKey: "key", Origin: "https://app.example.com"}
	browser, err := app.NewBrowserClient(ApplicationOptions{
		ServerURL: "https://login.example.com", Sessions: backend, Cookie: cookie,
		Storage: NewMemoryStorage(),
	})
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	if err := browser.RegisterRoutes(router, BrowserRoutes{ApplicationLogout: "/leave"}); !errors.Is(err, ErrLogoutScopeUnsupported) || len(router.Routes()) != 0 {
		t.Fatalf("shared-cookie terminal logout: %v", err)
	}
	if err := browser.RegisterRoutes(router, BrowserRoutes{AccountLogout: "/all"}); !errors.Is(err, ErrLogoutScopeUnsupported) || len(router.Routes()) != 0 {
		t.Fatalf("shared-cookie account logout: %v", err)
	}
	if err := browser.RegisterRoutes(router, BrowserRoutes{}); err != nil || len(router.Routes()) != 0 {
		t.Fatalf("unexpected shared-cookie routes: %v", err)
	}
	calls := 0
	router.Group("/private", browser.RequireLogin()).Any("/page", func(c *gin.Context) {
		calls++
		c.String(200, "%s", CurrentLoginID(c))
	})
	router.GET("/public", func(c *gin.Context) { c.String(200, "%s", CurrentLoginID(c)) })
	for _, tc := range []struct {
		method, path string
		signed       bool
		status       int
	}{
		{"GET", "/private/page", true, 200},
		{"GET", "/public", false, 200},
		{"GET", "/private/page", false, 302},
		{"POST", "/private/page", true, 405},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.signed {
			req.AddCookie(sharedTestCookie(cookie, "token"))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.status || calls != 1 || (tc.status == 200 && (w.Body.String() == "alice") != tc.signed) {
			t.Fatalf("%s %s: %d, handler calls: %d", tc.method, tc.path, w.Code, calls)
		}
		if tc.status == http.StatusFound {
			target, err := w.Result().Location()
			if err != nil || target.Query().Get("redirect") != app.Origin+tc.path || len(w.Result().Cookies()) != 0 {
				t.Fatalf("expected direct return to registered origin, got %v", target)
			}
		}
	}
}
