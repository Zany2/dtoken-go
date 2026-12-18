package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/rest"
)

// TestExampleRoutes checks the example's generated rules against actual handlers and memory state. TestExampleRoutes 通过真实处理器与内存状态校验示例生成的规则。
func TestExampleRoutes(t *testing.T) {
	var cfg rest.RestConf
	if err := conf.LoadFromYamlBytes([]byte("Name: dtoken-example-test\nHost: 127.0.0.1\nPort: 0\n"), &cfg); err != nil {
		t.Fatal(err)
	}
	user, err := dtoken.NewBuilder().AuthType("user").TokenName("user-token").IsLog(false).IsPrintBanner(false).AutoRenew(false).AsyncEvent(false).Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(user.Close)
	s, err := newServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	app, err := rest.NewServerless(s)
	if err != nil {
		t.Fatal(err)
	}

	request := func(method, url, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, url, nil)
		if token != "" {
			r.Header.Set("user-token", token)
		}
		w := httptest.NewRecorder()
		app.Serve(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, url, w.Code, status)
		}
		if status >= 400 && strings.Contains(w.Body.String(), "account=") {
			t.Fatalf("profile returned after denial for %s", url)
		}
		return w
	}

	request("GET", "/api/health", "", 204)
	request("GET", "/api/me", "", 401)
	request("GET", "/api/profiles/42", "", 401)
	request("GET", "/api/unknown", "", 404)
	request("GET", "/api/login", "", 405)

	login := request("POST", "/api/login", "", 200)
	token := login.Body.String()
	if token == "" || login.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing credential or cache policy")
	}
	ctx := context.Background()
	mgr := user.Manager()
	if id, err := mgr.GetLoginID(ctx, token); err != nil || id != "demo" {
		t.Fatalf("stored identity %q: %v", id, err)
	}
	if ttl, err := mgr.GetTokenTTL(ctx, token); err != nil || ttl <= 0 {
		t.Fatalf("stored TTL %d: %v", ttl, err)
	}
	if got := request("GET", "/api/me", token, 200).Body.String(); !strings.HasPrefix(got, "account=user:demo ") {
		t.Fatalf("unexpected account %q", got)
	}
	const profile = "/api/profiles/42"
	if got := request("GET", profile, token, 200).Body.String(); got != "account=user:demo profile=42" {
		t.Fatalf("unexpected profile %q", got)
	}

	// Change the grants without rebuilding the router. 不重建路由，直接修改账号授权。
	if err := mgr.RemovePermissions(ctx, "demo", []string{"profile:export"}); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 403)
	request("GET", "/api/me", token, 200)
	if err := mgr.AddPermissions(ctx, "demo", []string{"profile:export"}); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 200)
	if err := mgr.RemoveRoles(ctx, "demo", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 403)
	if err := mgr.AddRoles(ctx, "demo", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 200)

	if err := mgr.DisableServiceLevel(ctx, "demo", "export", 2, time.Minute); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 403)
	request("GET", "/api/me", token, 200)
	if err := mgr.UntieService(ctx, "demo", "export"); err != nil {
		t.Fatal(err)
	}
	request("GET", profile, token, 200)

	if err := mgr.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	request("GET", "/api/me", token, 401)
	request("GET", profile, token, 401)
	request("GET", "/api/health", token, 204)
}

// TestUnboundHandlers checks that protected operations reject missing request bindings. TestUnboundHandlers 检查缺少请求绑定时处理器的失败响应。
func TestUnboundHandlers(t *testing.T) {
	for _, tc := range []struct {
		handler http.HandlerFunc
		status  int
	}{{login, 500}, {profile, 401}} {
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != tc.status {
			t.Fatalf("unbound handler returned %d, want %d", w.Code, tc.status)
		}
	}
}
