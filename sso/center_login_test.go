package sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestCenterLoginHandler validates requests before authentication and reuses an existing session. TestCenterLoginHandler 验证认证前请求检查和已有会话复用。
func TestCenterLoginHandler(t *testing.T) {
	const origin = "https://center.example.com"
	const callback = "https://alpha.example.com/callback"
	server := NewServer()
	defer server.Close()
	opts := DefaultHTTPOptions()
	store := &browserFaultStorage{Storage: NewMemoryStorage()}
	opts.Sessions = testSessionBackend(t, store, "login")
	opts.LoginPageURL = "/login"
	opts.Cookie = CookieOptions{SecretKey: "cookie-key", Secure: true, Domain: "example.com"}
	opts.SecretKey = "request-key"
	opts.Clients["alpha"] = Client{SharedCookie: true, RedirectURIs: []string{callback}}
	opts.RequestLimits.MaxBodyBytes = 1024
	opts.Params.Name, opts.Params.Password, opts.Params.Back = "username", "password", "return"
	h, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	authenticate := func(ctx context.Context, name, password string) (string, error) {
		calls++
		if name != "alice" || password != "private-value" {
			t.Fatal("credentials changed")
		}
		return "subject-42", nil
	}
	if _, err := h.LoginHandler(origin, nil); !errors.Is(err, ErrSSOConfig) {
		t.Fatal("missing authenticator accepted")
	}
	if _, err := h.LoginHandler("http://center.example.com", authenticate); !errors.Is(err, ErrSSOConfig) {
		t.Fatal("secure cookie on plaintext center")
	}
	login, err := h.LoginHandler(origin, authenticate)
	if err != nil {
		t.Fatal(err)
	}

	makeBack := func(redirect, state string) string {
		query := url.Values{"client": {"alpha"}, "redirect": {redirect}, "deployment": {"shared-cookie"}, "return": {state}}
		return opts.Endpoints.Authorize + "?" + NewSignerWithParams(opts.SecretKey, opts.Params).AttachSign(query).Encode()
	}
	firstState := strings.Repeat("A", 26)
	back := makeBack(callback, firstState)
	secondBack := makeBack(callback, strings.Repeat("B", 26))
	form := func(target string) string {
		return url.Values{"username": {"alice"}, "password": {"private-value"}, "return": {target}}.Encode()
	}
	submit := func(handler gin.HandlerFunc, body string, status int, edit func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, origin+"/login", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
		r.Header.Set("Origin", origin)
		if edit != nil {
			edit(r)
		}
		w := httptest.NewRecorder()
		ginTestHandler(handler)(w, r)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-value") {
			t.Fatalf("login status %d, expected %d", w.Code, status)
		}
		if status != 303 && (len(w.Result().Cookies()) != 0 || w.Header().Get("Location") != "") {
			t.Fatal("failed login published a cookie or redirect")
		}
		return w
	}
	body := form(back)
	submit(login, body, 405, func(r *http.Request) { r.Method = http.MethodGet })
	submit(login, body, 403, func(r *http.Request) { r.Header.Del("Origin") })
	submit(login, body, 403, func(r *http.Request) { r.Header.Set("Origin", "https://alpha.example.com") })
	submit(login, body, 403, func(r *http.Request) { r.Header.Add("Origin", origin) })
	submit(login, body, 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	submit(login, body, 400, func(r *http.Request) { r.Header.Set("Content-Type", "application/json") })
	submit(login, body, 400, func(r *http.Request) { r.URL.RawQuery = "username=other" })
	submit(login, body+"&password=another", 400, nil)
	submit(login, body+"&loginId=other", 400, nil)
	submit(login, body+strings.Repeat("x", 1025), 413, nil)
	submit(login, form("//outside.example/"), 400, nil)
	submit(login, form("/sso/logout?client=alpha"), 400, nil)
	submit(login, form(makeBack("https://alpha.example.com/other", firstState)), 400, nil)
	submit(login, form(back+"&extra=changed"), 401, nil)
	if calls != 0 {
		t.Fatal("invalid request reached business authentication")
	}

	down, err := h.LoginHandler(origin, func(context.Context, string, string) (string, error) { return "", errors.New("private-value") })
	if err != nil {
		t.Fatal(err)
	}
	submit(down, body, 503, nil)
	store.fail = "set"
	submit(login, body, 503, nil)
	store.fail = ""
	w := submit(login, body, 303, nil)
	cookies := w.Result().Cookies()
	if w.Header().Get("Location") != back || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatal("missing signed session or original target")
	}
	// Both tabs share the browser's cookie jar but keep different authorization requests. 两个标签页共享浏览器 Cookie，各自保留原授权请求。
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(httptest.NewRequest(http.MethodPost, origin+"/login", nil).URL, cookies)
	withCookie := func(r *http.Request) {
		for _, cookie := range jar.Cookies(r.URL) {
			r.AddCookie(cookie)
		}
	}
	r := httptest.NewRequest(http.MethodGet, origin+back, nil)
	withCookie(r)
	info, err := h.centerSession(r)
	if err != nil || info == nil || info.LoginID != "subject-42" || info.Token == "subject-42" {
		t.Fatalf("unverified identity: %v", err)
	}
	before := calls
	existing := submit(login, form(secondBack), 303, withCookie)
	if len(existing.Result().Cookies()) != 0 || calls != before || existing.Header().Get("Location") != secondBack {
		t.Fatal("second tab recreated the session or lost its authorization request")
	}
	store.fail = "get"
	submit(login, body, 500, withCookie)
	if calls != before {
		t.Fatal("storage failure triggered authentication")
	}
}

// TestCenterLoginCookiePath checks both public endpoints behind a gateway. TestCenterLoginCookiePath 检查网关下授权和注销两个公开端点的 Cookie 路径。
func TestCenterLoginCookiePath(t *testing.T) {
	server := NewServer()
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.Sessions = deploymentTestBackend{}
	opts.LoginPageURL = "/gateway/login"
	opts.Cookie = CookieOptions{SecretKey: "cookie-key", Path: "/gateway/sso"}
	authenticate := func(context.Context, string, string) (string, error) { return "", nil }
	for _, path := range []string{"/sso/logout", "/exit"} {
		opts.Endpoints.Logout = path
		h, err := NewHTTPServerChecked(server, opts)
		if err != nil {
			t.Fatal(err)
		}
		login, err := h.LoginHandler("https://center.example.com/gateway", authenticate)
		if path == "/exit" {
			var detail *ConfigurationError
			if login != nil || !errors.As(err, &detail) || detail.Field != "LoginHandler.Cookie" {
				t.Fatalf("uncovered logout endpoint: %v", err)
			}
		} else if err != nil || login == nil {
			t.Fatalf("covered logout endpoint: %v", err)
		}
	}
}

// TestSharedSessionHandlerFailures prevents login loops and application access on backend failures. TestSharedSessionHandlerFailures 防止后端故障导致登录循环或业务放行。
func TestSharedSessionHandlerFailures(t *testing.T) {
	cookie := CookieOptions{Domain: "example.com", SecretKey: "cookie-key", Path: "/sso"}
	backend := &sharedTestBackend{failure: errors.New("private failure")}
	cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Cookie: cookie, Sessions: backend, Client: ClientConfig{ClientID: "alpha", ServerURL: "https://center.example.com"}}
	browser, err := cfg.NewBrowserClient(BrowserClientOptions{Storage: NewMemoryStorage(), CallbackURL: "https://alpha.example.com/sso/callback", StateCookie: CookieOptions{SecretKey: "state-key"}})
	if err != nil {
		t.Fatal(err)
	}
	page := ginTestHandler(browser.SharedSessionHandler(func(*gin.Context, string) { t.Fatal("unexpected page access") }))
	check := func(method, path string, status int) {
		t.Helper()
		r := httptest.NewRequest(method, "https://alpha.example.com"+path, nil)
		r.AddCookie(sharedTestCookie(cookie, "token"))
		w := httptest.NewRecorder()
		page(w, r)
		if w.Code != status || w.Header().Get("Location") != "" || len(w.Result().Cookies()) != 0 || strings.Contains(w.Body.String(), "private failure") {
			t.Fatalf("unexpected page response: %d", w.Code)
		}
	}
	check("POST", "/sso/page", 405)
	check("GET", "/outside", 500)
	check("GET", "/sso/page", 500)
	for _, cause := range []error{ErrSessionRevoked, ErrSharedSession, ErrInvalidRequest} {
		backend.failure = errors.Join(errors.New("private failure"), cause)
		check("GET", "/sso/page", 500)
	}
	backend.failure = nil
	backend.current = &SessionInfo{LoginID: "alice", Token: "token", ExpiresAt: time.Now().Add(time.Minute), Grant: &SessionGrant{ClientID: "beta"}}
	check("GET", "/sso/page", 401)
}
