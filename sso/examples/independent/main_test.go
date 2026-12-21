package main

import (
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// siteTransport delivers outbound requests to the registered Gin engines. siteTransport 将出站请求送至登记的 Gin 路由。
type siteTransport func(*http.Request) (*http.Response, error)

// RoundTrip preserves form bodies, headers and host routing. RoundTrip 保留表单、请求头及主机路由。
func (send siteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return send(r) }

// TestIndependentSites drives the actual Gin routes through a browser cookie jar without opening ports. TestIndependentSites 通过浏览器 Cookie 容器驱动实际 Gin 路由，无需监听端口。
func TestIndependentSites(t *testing.T) {
	server := sso.NewServer(sso.WithStorage(sso.NewMemoryStorage()))
	defer server.Close()
	var sites map[string]*gin.Engine
	var profileFailure *http.Response
	var alphaNotifications atomic.Int32
	client := &http.Client{Transport: siteTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		site := sites[r.URL.Host]
		if site == nil || r.Method != "POST" || r.URL.RawQuery != "" {
			return nil, sso.ErrInvalidRequest
		}
		if profileFailure != nil && r.URL.Host == centerHost && r.URL.Path == "/sso/messages" {
			return profileFailure, nil
		}
		w := httptest.NewRecorder()
		site.ServeHTTP(w, r)
		// Lose the first acknowledgement after the application has already persisted logout. 应用已完成撤销后模拟首次确认响应丢失。
		if r.URL.Host == alphaHost && r.URL.Path == "/sso/notify" && w.Code == http.StatusOK && alphaNotifications.Add(1) == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return w.Result(), nil
	})}
	auths, err := demoAuth()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDemoAuth(auths)
	sites, err = demoRoutes(server, auths, client, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	request := func(target string, form url.Values, status int) *http.Response {
		t.Helper()
		method := http.MethodGet
		if form != nil {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "http://"+r.Host)
		}
		for _, cookie := range jar.Cookies(r.URL) {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		site := sites[r.Host]
		if site == nil {
			t.Fatalf("unknown site: %s", r.Host)
		}
		site.ServeHTTP(w, r)
		response := w.Result()
		response.Request = r
		jar.SetCookies(r.URL, response.Cookies())
		if w.Code != status {
			t.Fatalf("%s%s returned %d, want %d", r.Host, r.URL.Path, w.Code, status)
		}
		return response
	}
	next := func(resp *http.Response, host, path string) string {
		t.Helper()
		u, err := resp.Location()
		if err != nil || u.Scheme != "http" || u.Host != host || u.Path != path {
			t.Fatalf("expected redirect to %s%s, got %v (%v)", host, path, u, err)
		}
		return u.String()
	}

	var centerToken string
	alpha, beta := "http://"+alphaHost+"/?tab=orders", "http://"+betaHost+"/"
	signIn := func() string {
		t.Helper()
		authorize := next(request(alpha, nil, 302), centerHost, "/sso/authorize")
		page := next(request(authorize, nil, 302), centerHost, "/login")
		login := request(page, nil, 200)
		back := login.Request.URL.Query().Get("back")
		if back == "" || !strings.Contains(html.UnescapeString(readPage(t, login)), back) {
			t.Fatal("missing authorization return in form")
		}
		form := url.Values{"back": {back}, "name": {"demo"}, "pwd": {"wrong"}}
		if bad := request(centerURL+"/login", form, 401); len(bad.Cookies()) != 0 {
			t.Fatal("login cookie on failure")
		}
		form.Set("pwd", "test-password")
		signedIn := request(centerURL+"/login", form, 303)
		if len(signedIn.Cookies()) != 1 || !signedIn.Cookies()[0].HttpOnly || signedIn.Cookies()[0].Domain != "" {
			t.Fatal("expected one host-only center cookie")
		}
		centerToken = signedIn.Cookies()[0].Value
		if subject, err := auths["center"].GetLoginID(t.Context(), centerToken); err != nil || subject != "demo-1001" {
			t.Fatalf("missing center engine login: %v", err)
		}
		if len(centerToken) != 36 {
			t.Fatal("expected a UUID center cookie")
		}
		return next(signedIn, alphaHost, "/sso/callback")
	}
	local := map[string]string{}
	complete := func(callback, host, id, target string) {
		t.Helper()
		u, err := url.Parse(callback)
		if err != nil || len(u.Query()) != 2 || u.Query().Get("ticket") == "" || u.Query().Get("back") == "" {
			t.Fatal("expected Ticket and state")
		}
		done := request(callback, nil, 303)
		if next(done, host, "/") != target {
			t.Fatal("lost original path or query")
		}
		for _, cookie := range done.Cookies() {
			if cookie.Name == "local_"+id && cookie.Domain == "" && cookie.HttpOnly && cookie.MaxAge > 0 {
				if len(cookie.Value) != 36 || cookie.Value == centerToken {
					t.Fatal("expected an independent UUID for this host")
				}
				if subject, err := auths[id].GetLoginID(t.Context(), cookie.Value); err != nil || subject != id+"-1001" || auths[id].IsLogin(t.Context(), centerToken) {
					t.Fatalf("expected isolated local engine identity: %v", err)
				}
				local[id] = cookie.Value
				return
			}
		}
		t.Fatal("missing host-only application cookie")
	}
	callback := signIn()
	complete(callback, alphaHost, "alpha", alpha)
	request(callback, nil, 400)
	visit := func(target, host, id string) {
		t.Helper()
		targetURL := next(request(target, nil, 302), centerHost, "/sso/authorize")
		complete(next(request(targetURL, nil, 302), host, "/sso/callback"), host, id, target)
	}
	visit(beta, betaHost, "beta")
	for target, subject := range map[string]string{alpha: "alpha-1001", beta: "beta-1001"} {
		response := request(target, nil, 200)
		if !strings.Contains(readPage(t, response), subject) || len(response.Cookies()) != 0 {
			t.Fatal("expected direct session reuse")
		}
		profile := readPage(t, request("http://"+response.Request.Host+"/profile", nil, 200))
		if !strings.Contains(profile, subject) || !strings.Contains(profile, "demo-1001") || !strings.Contains(profile, "Demo") {
			t.Fatal("expected distinct local and center identities with a display name")
		}
	}

	// A rejected application request must not be treated as an expired user login. 应用请求认证失败不能视为用户登录失效。
	for _, tc := range []struct {
		status int
		reason string
		want   int
	}{
		{401, "session_revoked", 401},
		{401, "invalid_client", 502},
		{403, "authorization_denied", 403},
		{500, "storage_unavailable", 503},
		{503, "policy_unavailable", 503},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.JSON(tc.status, gin.H{"code": tc.status, "extra": gin.H{"reason": tc.reason}})
		profileFailure = w.Result()
		request("http://"+alphaHost+"/profile", nil, tc.want).Body.Close()
	}
	profileFailure = nil

	next(request("http://"+alphaHost+"/leave", url.Values{}, 303), alphaHost, "/signed-out")
	if auths["alpha"].IsLogin(t.Context(), local["alpha"]) || !auths["center"].IsLogin(t.Context(), centerToken) {
		t.Fatal("application logout changed the wrong engine login")
	}
	request(beta, nil, 200)
	visit(alpha, alphaHost, "alpha")

	confirmLogout := func(path, label string) {
		t.Helper()
		logout := next(request(beta+path, url.Values{}, 303), centerHost, "/sso/logout")
		confirmation := readPage(t, request(logout, nil, 200))
		_, query, ok := strings.Cut(confirmation, `action="?`)
		if !ok || !strings.Contains(confirmation, label) {
			t.Fatalf("missing confirmation for %s", path)
		}
		query, _, _ = strings.Cut(query, `"`)
		request(alpha, nil, 200)
		request(beta, nil, 200)
		out := request(centerURL+"/sso/logout?"+html.UnescapeString(query), url.Values{}, 303)
		request(next(out, betaHost, "/done"), nil, 200)
		if len(out.Cookies()) != 1 || out.Cookies()[0].MaxAge >= 0 {
			t.Fatal("missing logout cookie removal")
		}
	}
	requireSignIn := func() {
		t.Helper()
		for _, target := range []string{alpha, beta} {
			auth := next(request(target, nil, 302), centerHost, "/sso/authorize")
			next(request(auth, nil, 302), centerHost, "/login")
		}
	}

	// The same account has two independent center logins and four application sessions. 同一账号在两个浏览器分别登录中心，共有四个应用会话。
	first := jar
	firstTokens := map[string]string{"center": centerToken, "alpha": local["alpha"], "beta": local["beta"]}
	second, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar = second
	complete(signIn(), alphaHost, "alpha", alpha)
	visit(beta, betaHost, "beta")

	jar = first
	confirmLogout("browser-logout", "当前浏览器")
	for id, token := range firstTokens {
		if auths[id].IsLogin(t.Context(), token) {
			t.Fatalf("browser logout left %s active", id)
		}
	}
	if alphaNotifications.Load() != 2 {
		t.Fatal("lost acknowledgement did not trigger one successful retry")
	}
	requireSignIn()
	jar = second
	request(alpha, nil, 200)
	request(beta, nil, 200)

	// A fresh login joins the account-wide logout together with the surviving browser. 重新登录后，账号退出应同时覆盖新登录和仍在线的浏览器。
	jar = first
	complete(signIn(), alphaHost, "alpha", alpha)
	visit(beta, betaHost, "beta")
	confirmLogout("logout", "所有设备")
	for id, subject := range map[string]string{"center": "demo-1001", "alpha": "alpha-1001", "beta": "beta-1001"} {
		if tokens, err := auths[id].GetTokenValueListByLoginID(t.Context(), subject, true); err != nil || len(tokens) != 0 {
			t.Fatalf("account logout left %s active: %v", id, err)
		}
	}
	requireSignIn()
	jar = second
	requireSignIn()
}

// readPage reads the in-memory page for form and identity assertions. readPage 读取内存页面供表单和身份断言使用。
func readPage(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
