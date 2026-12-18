package gozero

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestHTTPAdapter checks request metadata, body restoration and the response writer. TestHTTPAdapter 检查请求元数据、请求体恢复及响应写入。
func TestHTTPAdapter(t *testing.T) {
	req := httptest.NewRequest("POST", "/orders?sort=id", strings.NewReader("payload"))
	req.RemoteAddr = "[2001:db8::1]:8000"
	req.Header.Set("X-Forwarded-For", "192.0.2.10")
	req.Header.Set("X-Trace", "sample")
	req.AddCookie(&http.Cookie{Name: "sid", Value: "abc"})
	w := httptest.NewRecorder()
	var c contract.RequestContextExt = NewGoZeroContext(w, req)
	if c.GetMethod() != "POST" || c.GetPath() != "/orders" || c.GetQuery("sort") != "id" || c.GetCookie("sid") != "abc" || c.GetHeader("X-Trace") != "sample" || c.GetClientIP() != "2001:db8::1" {
		t.Fatal("incorrect request metadata")
	}
	body, err := c.GetBody()
	if err != nil || string(body) != "payload" {
		t.Fatalf("body=%q err=%v", body, err)
	}
	body[0] = 'X'
	restored, err := io.ReadAll(c.GetRawRequest().Body)
	if err != nil || string(restored) != "payload" {
		t.Fatalf("downstream body=%q err=%v", restored, err)
	}
	if _, err := c.GetRequired("trace"); !errors.Is(err, derror.ErrKeyNotFound) {
		t.Fatal(err)
	}
	c.Set("trace", "abc")
	if c.GetRawRequest().Context().Value("trace") != "abc" || c.GetRawResponseWriter() != w {
		t.Fatal("lost adapter binding")
	}
	c.SetCookieWithOptions(&contract.CookieOptions{Name: "sid", Value: "123", Path: "/", Secure: true, HttpOnly: true, SameSite: "Strict"})
	if err := c.JSON(http.StatusCreated, map[string]bool{"ok": true}); err != nil {
		t.Fatal(err)
	}
	res := w.Result()
	defer res.Body.Close()
	cookies := res.Cookies()
	if len(cookies) != 1 || cookies[0].Value != "123" || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("incorrect cookies: %v", cookies)
	}
	if res.StatusCode != 201 || res.Header.Get("Content-Type") != "application/json" || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("incorrect JSON: %d %s", w.Code, w.Body)
	}
}

// TestTokenSourcePriority checks credentials from the native request in configured order. TestTokenSourcePriority 检查原生请求各凭证来源的优先级。
func TestTokenSourcePriority(t *testing.T) {
	a, err := dtoken.NewBuilder().IsPrintBanner(false).IsLog(false).TokenName("X-User").IsReadHeader(true).IsReadCookie(true).IsReadQuery(true).IsReadBody(true).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	mw := RegisterDTokenContextMiddleware(WithManager(a.Manager()))
	for i, want := range []string{"custom", "bearer", "cookie", "query", "form", ""} {
		fields := url.Values{}
		if i <= 4 {
			fields.Set("X-User", "form")
		}
		r := httptest.NewRequest("POST", "/", strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if i <= 3 {
			r.URL.RawQuery = "X-User=query"
		}
		if i <= 2 {
			r.AddCookie(&http.Cookie{Name: "X-User", Value: "cookie"})
		}
		if i <= 1 {
			r.Header.Set("Authorization", "Bearer bearer")
		}
		if i == 0 {
			r.Header.Set("X-User", "custom")
		}
		w := httptest.NewRecorder()
		mw(func(w http.ResponseWriter, r *http.Request) {
			got, err := GetTokenValueByCtx(r.Context())
			if got != want || (want == "" && !errors.Is(err, derror.ErrNotLogin)) || (want != "" && err != nil) {
				t.Errorf("got %q, %v, want %q", got, err, want)
			}
			w.WriteHeader(204)
		})(w, r)
		if w.Code != 204 {
			t.Fatal(w.Code)
		}
	}
}

// TestBodyTokenIsolation checks that a query token cannot substitute for a body field. TestBodyTokenIsolation 验证仅启用请求体时不会读取查询参数中的凭证。
func TestBodyTokenIsolation(t *testing.T) {
	a, err := dtoken.NewBuilder().IsPrintBanner(false).IsLog(false).AutoRenew(false).TokenName("credential").IsReadHeader(false).IsReadCookie(false).IsReadQuery(false).IsReadBody(true).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	token, err := a.Manager().Login(context.Background(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	mw := AuthMiddleware(WithManager(a.Manager()))
	for _, inBody := range []bool{false, true} {
		fields := url.Values{"order": {"42"}}
		if inBody {
			fields.Set("credential", token)
		}
		r := httptest.NewRequest("POST", "/?credential="+url.QueryEscape(token), strings.NewReader(fields.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "Bearer "+token)
		r.AddCookie(&http.Cookie{Name: "credential", Value: token})
		w := httptest.NewRecorder()
		mw(func(w http.ResponseWriter, r *http.Request) {
			if r.PostFormValue("order") != "42" {
				t.Error("lost business field")
			}
			w.WriteHeader(204)
		})(w, r)
		if inBody && w.Code != 204 || !inBody && w.Code != 401 {
			t.Fatalf("body=%v, status=%d", inBody, w.Code)
		}
	}
}
