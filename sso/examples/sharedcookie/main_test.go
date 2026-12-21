package main

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Zany2/dtoken-go/sso"
)

// TestSharedSites drives the actual Gin routes through a browser cookie jar without opening ports. TestSharedSites 通过浏览器 Cookie 容器驱动实际 Gin 路由，无需监听端口。
func TestSharedSites(t *testing.T) {
	server := sso.NewServer()
	defer server.Close()
	engineAuth, err := demoAuth()
	if err != nil {
		t.Fatal(err)
	}
	defer engineAuth.Close()
	sites, err := demoRoutes(server, engineAuth, "test-password")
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

	alpha, beta := "http://"+alphaHost+"/?tab=orders", "http://"+betaHost+"/"
	start := request(alpha, nil, 302)
	if len(start.Cookies()) != 0 {
		t.Fatal("shared-cookie login set a temporary cookie")
	}
	authorize := next(start, centerHost, "/sso/authorize")
	auth, err := url.Parse(authorize)
	if err != nil || auth.Query().Get("redirect") != alpha || auth.Query().Has("back") || auth.Query().Get("sharedCookieMiss") != "1" {
		t.Fatal("expected a direct return to the original page without state")
	}
	page := next(request(authorize, nil, 302), centerHost, "/login")
	login := request(page, nil, 200)
	back := login.Request.URL.Query().Get("back")
	if login.Header.Get("Referrer-Policy") != "same-origin" || back == "" || !strings.Contains(html.UnescapeString(readPage(t, login)), back) {
		t.Fatal("missing authorization return in form")
	}
	form := url.Values{"back": {back}, "name": {"demo"}, "pwd": {"wrong"}}
	if bad := request(centerURL+"/login", form, 401); len(bad.Cookies()) != 0 {
		t.Fatal("login cookie on failure")
	}
	form.Set("pwd", "test-password")
	signedIn := request(centerURL+"/login", form, 303)
	if len(signedIn.Cookies()) != 1 || !signedIn.Cookies()[0].HttpOnly || signedIn.Cookies()[0].Domain != "example.test" {
		t.Fatal("expected one shared session cookie")
	}
	token := signedIn.Cookies()[0].Value
	ctx := context.Background()
	if id, err := engineAuth.GetLoginID(ctx, token); err != nil || id != "demo-1001" {
		t.Fatalf("engine login ID = %q, error = %v", id, err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(token) {
		t.Fatal("expected a canonical lowercase UUID v4 cookie")
	}
	if restored := next(signedIn, alphaHost, "/"); restored != alpha {
		t.Fatal("lost original page or query")
	}
	if replay := request(centerURL+"/login", form, 401); len(replay.Cookies()) != 0 || replay.Header.Get("Location") != "" {
		t.Fatal("consumed authorization was reused")
	}
	request("http://"+alphaHost+"/sso/callback", nil, 404)
	for _, target := range []string{alpha, beta} {
		response := request(target, nil, 200)
		if response.Header.Get("Referrer-Policy") != "same-origin" || !strings.Contains(readPage(t, response), "demo-1001") || len(response.Cookies()) != 0 {
			t.Fatal("expected direct session reuse")
		}
	}

	// A second browser signs in independently with the same account. 第二个浏览器用同一账号独立登录。
	firstJar := jar
	secondJar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	jar = secondJar
	otherAuth := next(request(alpha, nil, 302), centerHost, "/sso/authorize")
	otherForm := request(next(request(otherAuth, nil, 302), centerHost, "/login"), nil, 200)
	form.Set("back", otherForm.Request.URL.Query().Get("back"))
	other := request(centerURL+"/login", form, 303)
	if len(other.Cookies()) != 1 || other.Cookies()[0].Value == token {
		t.Fatal("two browsers shared a token")
	}
	request(next(other, alphaHost, "/"), nil, 200)
	request(beta, nil, 200)

	jar = firstJar
	request(beta+"logout", url.Values{}, 404)
	logout := next(request(beta+"browser-logout", url.Values{}, 303), centerHost, "/sso/logout")
	confirmation := readPage(t, request(logout, nil, 200))
	_, query, ok := strings.Cut(confirmation, `action="?`)
	if !ok || !strings.Contains(confirmation, "当前浏览器") {
		t.Fatal("missing browser logout confirmation")
	}
	query, _, _ = strings.Cut(query, `"`)
	request(alpha, nil, 200)
	request(beta, nil, 200)
	out := request(centerURL+"/sso/logout?"+html.UnescapeString(query), url.Values{}, 200)
	if len(out.Cookies()) != 1 || out.Cookies()[0].MaxAge >= 0 {
		t.Fatal("missing logout cookie removal")
	}
	if engineAuth.IsLogin(ctx, token) || !engineAuth.IsLogin(ctx, other.Cookies()[0].Value) {
		t.Fatal("logout did not remove exactly the confirmed browser from the engine")
	}
	for _, target := range []string{alpha, beta} {
		next(request(target, nil, 302), centerHost, "/sso/authorize")
	}
	jar = secondJar
	request(alpha, nil, 200)
	request(beta, nil, 200)
	jar = firstJar

	// A browser may still send a revoked cookie. Follow the automatic login through a new session. 模拟浏览器仍携带已撤销的 Cookie，自动进入登录并建立新会话。
	jar.SetCookies(signedIn.Request.URL, signedIn.Cookies())
	restart := next(request(alpha, nil, 302), centerHost, "/sso/authorize")
	restartURL, err := url.Parse(restart)
	if err != nil || restartURL.Query().Get("sharedCookieMiss") != "1" || restartURL.Query().Get("redirect") != alpha {
		t.Fatal("expected automatic login with the original destination")
	}
	relogin := request(next(request(restart, nil, 302), centerHost, "/login"), nil, 200)
	form.Set("back", relogin.Request.URL.Query().Get("back"))
	if restored := next(request(centerURL+"/login", form, 303), alphaHost, "/"); restored != alpha {
		t.Fatal("automatic login lost the original page")
	}
	request(alpha, nil, 200)
	request(beta, nil, 200)

	// A disabled account cannot create a replacement session. 已封禁账号无法重新建立会话。
	if err := engineAuth.Manager().Disable(ctx, "demo-1001", 0); err != nil {
		t.Fatal(err)
	}
	blocked := next(request(beta, nil, 302), centerHost, "/sso/authorize")
	blockedForm := request(next(request(blocked, nil, 302), centerHost, "/login"), nil, 200)
	form.Set("back", blockedForm.Request.URL.Query().Get("back"))
	if denied := request(centerURL+"/login", form, 403); len(denied.Cookies()) != 0 {
		t.Fatal("disabled account received a session cookie")
	}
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
