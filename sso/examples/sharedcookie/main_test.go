package main

import (
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Zany2/dtoken-go/sso"
)

// TestSharedSites drives the actual Gin routes through a browser cookie jar without opening ports. TestSharedSites 通过浏览器 Cookie 容器驱动实际 Gin 路由，无需监听端口。
func TestSharedSites(t *testing.T) {
	server := sso.NewServer()
	defer server.Close()
	sites, err := demoRoutes(server, "test-password")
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
	authorize := next(request(alpha, nil, 302), centerHost, "/sso/authorize")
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
	resume := next(signedIn, centerHost, "/sso/authorize")
	if resume != authorize {
		t.Fatal("original authorization changed")
	}
	callback := next(request(resume, nil, 302), alphaHost, "/sso/callback")
	if restored := next(request(callback, nil, 303), alphaHost, "/"); restored != alpha {
		t.Fatal("lost original page or query")
	}
	for _, target := range []string{alpha, beta} {
		response := request(target, nil, 200)
		if response.Header.Get("Referrer-Policy") != "same-origin" || !strings.Contains(readPage(t, response), "demo-1001") || len(response.Cookies()) != 0 {
			t.Fatal("expected direct session reuse")
		}
	}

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
	for _, target := range []string{alpha, beta} {
		next(request(target, nil, 302), centerHost, "/sso/authorize")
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
