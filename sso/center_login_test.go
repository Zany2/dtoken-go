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
	const appOrigin = "https://alpha.example.com"
	server := NewServer()
	defer server.Close()
	opts := DefaultHTTPOptions()
	store := &browserFaultStorage{Storage: NewMemoryStorage()}
	opts.Sessions = testSessionBackend(t, store, "login")
	opts.LoginPageURL = "/login"
	opts.Cookie = CookieOptions{SecretKey: "cookie-key", Secure: true, Domain: "example.com"}
	opts.SecretKey = "request-key"
	opts.ReplayProtection = newReplayTestProtection(t, nil)
	opts.Clients["alpha"] = Client{SharedCookie: true, AllowOrigins: []string{appOrigin}}
	allowed := true
	opts.AuthorizationPolicy = func(_ context.Context, request AuthorizationRequest) (AuthorizationDecision, error) {
		if request.Phase != AuthorizationIssue || request.Deployment != DeploymentSharedCookie || request.ClientID != "alpha" || request.LoginID != "subject-42" {
			t.Fatal("unexpected shared-cookie authorization")
		}
		return AuthorizationDecision{Allowed: allowed}, nil
	}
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

	makeBack := func(redirect string) string {
		query := url.Values{"client": {"alpha"}, "redirect": {redirect}, "deployment": {"shared-cookie"}, opts.Params.SharedCookieMiss: {"1"}}
		query = opts.ReplayProtection.stamp(query, opts.Params, ActionAuthorize)
		return opts.Endpoints.Authorize + "?" + NewSignerWithParams(opts.SecretKey, opts.Params).AttachSign(query).Encode()
	}
	back := makeBack(appOrigin + "/orders?page=2")
	secondBack := makeBack(appOrigin + "/products")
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
	submit(login, form(makeBack("https://beta.example.com/other")), 400, nil)
	submit(login, form(back+"&extra=changed"), 401, nil)
	expired, err := url.Parse(back)
	if err != nil {
		t.Fatal(err)
	}
	query := expired.Query()
	query.Set(opts.Params.Timestamp, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano))
	expired.RawQuery = NewSignerWithParams(opts.SecretKey, opts.Params).AttachSign(query).Encode()
	if w := submit(login, form(expired.String()), 401, nil); !strings.Contains(w.Body.String(), "restart login") {
		t.Fatal("expired form did not explain how to restart login")
	}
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
	allowed = false
	submit(login, form(makeBack(appOrigin+"/denied")), 403, nil)
	allowed = true
	w := submit(login, body, 303, nil)
	cookies := w.Result().Cookies()
	if w.Header().Get("Location") != appOrigin+"/orders?page=2" || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure {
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
	allowed = false
	submit(login, form(makeBack(appOrigin+"/denied")), 403, withCookie)
	allowed = true
	submit(login, form(makeBack(appOrigin+"/orders?page=2")), 409, withCookie)
	existing := submit(login, form(secondBack), 303, withCookie)
	if len(existing.Result().Cookies()) != 0 || calls != before || existing.Header().Get("Location") != appOrigin+"/products" {
		t.Fatal("second tab recreated the session or lost its authorization request")
	}

	// Direct login consumes authorization for both the form and the original GET. 直跳完成后，登录表单和原授权 GET 都不能重复使用。
	submit(login, body, 401, nil)
	submit(login, form(secondBack), 401, withCookie)
	authorized := httptest.NewRecorder()
	ginTestHandler(h.HandleAuthorize)(authorized, r)
	if authorized.Code != http.StatusUnauthorized || authorized.Header().Get("Location") != "" {
		t.Fatalf("authorization replay returned %d", authorized.Code)
	}
	if calls != before {
		t.Fatal("consumed authorization reached authentication")
	}

	// Another request can finish authorization while the password check is in progress. 密码校验期间另一个请求可能已完成授权。
	raceBack := makeBack(appOrigin + "/other")
	other, err := url.Parse(raceBack)
	if err != nil {
		t.Fatal(err)
	}
	interleaved, err := h.LoginHandler(origin, func(ctx context.Context, _, _ string) (string, error) {
		if err := opts.ReplayProtection.claim(ctx, other.Query(), opts.Params, ActionAuthorize); err != nil {
			t.Fatal(err)
		}
		return "subject-42", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	submit(interleaved, form(raceBack), 401, nil)

	store.fail = "get"
	submit(login, form(makeBack(appOrigin+"/orders")), 500, withCookie)
	if calls != before {
		t.Fatal("storage failure triggered authentication")
	}
}

// TestCanceledLoginRetry checks that a canceled session write releases the form marker without consuming authorization. TestCanceledLoginRetry 验证会话写入后取消会释放表单标记并保留原授权。
func TestCanceledLoginRetry(t *testing.T) {
	const origin = "https://login.example.com"
	const target = "https://alpha.example.com/orders"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &sessionWriteStore{MemoryStorage: NewMemoryStorage(), afterWrite: cancel}
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: store}, CookieOptions{Domain: "example.com", Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	opts.LoginPageURL = "/login"
	opts.Clients["alpha"] = Client{SharedCookie: true, SecretKey: "alpha-key", AllowOrigins: []string{"https://alpha.example.com"}}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	login, err := center.LoginHandler(origin, func(context.Context, string, string) (string, error) { return "alice", nil })
	if err != nil {
		t.Fatal(err)
	}
	p := opts.Params
	query := url.Values{p.Client: {"alpha"}, p.Deployment: {string(DeploymentSharedCookie)}, p.Redirect: {target}}
	query = opts.ReplayProtection.stamp(query, p, ActionAuthorize)
	back := opts.Endpoints.Authorize + "?" + NewSignerWithParams("alpha-key", p).AttachSign(query).Encode()
	form := url.Values{p.Back: {back}, p.Name: {"alice"}, p.Password: {"password"}}
	submit := func(ctx context.Context) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, origin+"/login", strings.NewReader(form.Encode())).WithContext(ctx)
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		ginTestHandler(login)(w, r)
		return w
	}
	failed := submit(ctx)
	if ctx.Err() == nil || failed.Code != 503 || len(failed.Result().Cookies()) != 0 || failed.Header().Get("Location") != "" {
		t.Fatalf("unexpected canceled login response: %d", failed.Code)
	}
	retry := submit(context.Background())
	if retry.Code != 303 || retry.Header().Get("Location") != target || len(retry.Result().Cookies()) != 1 {
		t.Fatalf("login retry failed: %d", retry.Code)
	}
	if duplicate := submit(context.Background()); duplicate.Code != 401 {
		t.Fatalf("reused authorization returned %d", duplicate.Code)
	}
}

// TestCenterLoginCookiePath checks public endpoints and manually mounted forms behind a gateway. TestCenterLoginCookiePath 检查网关下的公开端点和手动挂载的登录表单。
func TestCenterLoginCookiePath(t *testing.T) {
	server := NewServer()
	defer server.Close()
	opts := DefaultHTTPOptions()
	opts.Sessions = deploymentTestBackend{}
	opts.Cookie = CookieOptions{SecretKey: "cookie-key", Path: "/gateway/sso"}
	authenticate := func(context.Context, string, string) (string, error) {
		t.Fatal("uncovered login POST reached authentication")
		return "", nil
	}
	for _, tc := range []struct {
		page, logout string
		valid        bool
	}{
		{"/gateway/sso/login", "/sso/logout", true},
		{"/gateway/login", "/sso/logout", false},
		{"/gateway/sso/login", "/exit", false},
	} {
		opts.LoginPageURL, opts.Endpoints.Logout = tc.page, tc.logout
		h, err := NewHTTPServerChecked(server, opts)
		if err != nil {
			t.Fatal(err)
		}
		login, err := h.LoginHandler("https://center.example.com/gateway", authenticate)
		if !tc.valid {
			var detail *ConfigurationError
			if login != nil || !errors.As(err, &detail) || detail.Field != "LoginHandler.Cookie" {
				t.Fatalf("uncovered login or logout endpoint: %v", err)
			}
			continue
		}
		if err != nil || login == nil {
			t.Fatalf("covered endpoints: %v", err)
		}
		r := httptest.NewRequest(http.MethodPost, "https://center.example.com/gateway/sso-other/submit", nil)
		r.Header.Set("Origin", "https://center.example.com")
		w := httptest.NewRecorder()
		ginTestHandler(login)(w, r)
		if w.Code != http.StatusInternalServerError || len(w.Result().Cookies()) != 0 {
			t.Fatalf("uncovered manual POST: %d", w.Code)
		}
	}
}

// TestSharedSessionHandlerFailures prevents login loops and application access on backend failures. TestSharedSessionHandlerFailures 防止后端故障导致登录循环或业务放行。
func TestSharedSessionHandlerFailures(t *testing.T) {
	cookie := CookieOptions{Domain: "example.com", SecretKey: "cookie-key", Path: "/sso"}
	backend := &sharedTestBackend{failure: errors.New("private failure")}
	cfg := DeploymentConfig{Deployment: DeploymentSharedCookie, Cookie: cookie, Sessions: backend, Client: ClientConfig{ClientID: "alpha", ServerURL: "https://center.example.com"}}
	browser, err := cfg.NewBrowserClient(BrowserClientOptions{Origin: "https://alpha.example.com"})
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
