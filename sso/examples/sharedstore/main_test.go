package main

import (
	"context"
	"errors"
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

// TestSharedStoreSites drives the actual Gin routes through a browser cookie jar without opening ports. TestSharedStoreSites 通过浏览器 Cookie 容器驱动实际 Gin 路由，无需监听端口。
func TestSharedStoreSites(t *testing.T) {
	protocol := sso.NewMemoryStorage()
	server := sso.NewServer(sso.WithStorage(protocol))
	defer server.Close()
	peer := sso.NewServer(sso.WithStorage(protocol))
	defer peer.Close()
	auth, err := demoAuth()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	sites, err := demoRoutes(server, peer, auth, "test-password")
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
	if back == "" || !strings.Contains(html.UnescapeString(readPage(t, login)), back) {
		t.Fatal("missing authorization return in form")
	}
	form := url.Values{"back": {back}, "name": {"demo"}, "pwd": {"wrong"}}
	if bad := request(centerURL+"/login", form, 401); len(bad.Cookies()) != 0 {
		t.Fatal("login cookie on failure")
	}
	form.Set("pwd", "test-password")
	signedIn := request(centerURL+"/login", form, 303)
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if len(signedIn.Cookies()) != 1 || !signedIn.Cookies()[0].HttpOnly || signedIn.Cookies()[0].Domain != "" || !uuid.MatchString(signedIn.Cookies()[0].Value) {
		t.Fatal("expected one host-only center cookie")
	}
	token := signedIn.Cookies()[0].Value
	if id, err := auth.GetLoginID(t.Context(), token); err != nil || id != "demo-1001" {
		t.Fatalf("missing center engine login: %v", err)
	}
	callback := next(signedIn, alphaHost, "/sso/callback")
	if duplicate := request(centerURL+"/login", form, 401); len(duplicate.Cookies()) != 0 || duplicate.Header.Get("Location") != "" {
		t.Fatal("a consumed authorization allowed another login submission")
	}
	complete := func(callback, host, id, target string) {
		t.Helper()
		u, err := url.Parse(callback)
		if err != nil || strings.Contains(callback, token) || len(u.Query()) != 2 || u.Query().Get("ticket") == "" || u.Query().Get("back") == "" {
			t.Fatal("expected Ticket and state")
		}
		done := request(callback, nil, 303)
		if next(done, host, "/") != target {
			t.Fatal("lost original path or query")
		}
		for _, cookie := range done.Cookies() {
			if cookie.Name == "local_"+id && cookie.Domain == "" && cookie.HttpOnly && cookie.MaxAge > 0 {
				if cookie.Value != token {
					t.Fatal("application did not reuse the center UUID")
				}
				return
			}
		}
		t.Fatal("missing host-only application cookie")
	}
	complete(callback, alphaHost, "alpha", alpha)
	request(callback, nil, 400)
	visit := func(target, host, id string) {
		t.Helper()
		targetURL := next(request(target, nil, 302), centerHost, "/sso/authorize")
		complete(next(request(targetURL, nil, 302), host, "/sso/callback"), host, id, target)
	}
	visit(beta, betaHost, "beta")
	for _, target := range []string{alpha, beta} {
		response := request(target, nil, 200)
		if !strings.Contains(readPage(t, response), "demo-1001") || len(response.Cookies()) != 0 {
			t.Fatal("expected direct session reuse")
		}
	}

	next(request("http://"+alphaHost+"/leave", url.Values{}, 303), alphaHost, "/signed-out")
	if tokens, err := auth.GetTokenValueListByLoginID(t.Context(), "demo-1001", false); err != nil || len(tokens) != 1 || tokens[0] != token {
		t.Fatalf("application login or logout changed the shared terminal: %v", err)
	}
	request(beta, nil, 200)
	visit(alpha, alphaHost, "alpha")

	// A pending callback must not restore access after browser logout. 退出浏览器后，尚未完成的回调不能恢复登录。
	request("http://"+alphaHost+"/leave", url.Values{}, 303)
	pending := next(request(alpha, nil, 302), centerHost, "/sso/authorize")
	late := next(request(pending, nil, 302), alphaHost, "/sso/callback")
	lateURL, err := url.Parse(late)
	if err != nil {
		t.Fatal(err)
	}
	ticket := lateURL.Query().Get("ticket")
	if got, err := server.ValidateTicket(context.Background(), ticket); err != nil || got == nil || got.Ticket != ticket || !strings.HasPrefix(ticket, "st2.") {
		t.Fatalf("missing pending ticket: %v", err)
	}
	visit(alpha, alphaHost, "alpha")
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
	if auth.IsLogin(t.Context(), token) {
		t.Fatal("browser logout left the shared engine login active")
	}
	if len(out.Cookies()) != 1 || out.Cookies()[0].MaxAge >= 0 {
		t.Fatal("missing logout cookie removal")
	}
	if _, err := server.ValidateTicket(context.Background(), ticket); !errors.Is(err, sso.ErrInvalidTicket) {
		t.Fatalf("pending ticket still valid: %v", err)
	}
	request(late, nil, 502)
	for _, target := range []string{alpha, beta} {
		auth := next(request(target, nil, 302), centerHost, "/sso/authorize")
		next(request(auth, nil, 302), centerHost, "/login")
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
