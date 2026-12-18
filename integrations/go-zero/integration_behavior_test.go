package gozero

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

// TestGeneratedRoutes exercises the native router without listening on a port. TestGeneratedRoutes 通过原生路由验证声明规则，无需监听端口。
func TestGeneratedRoutes(t *testing.T) {
	a, store, codec := newInstance(t, "user")
	mgr := a.Manager()
	ctx := context.Background()
	token, err := mgr.Login(ctx, "reader", "web", "pc")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddRoles(ctx, "reader", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddPermissions(ctx, "reader", []string{"read"}); err != nil {
		t.Fatal(err)
	}
	rules := []RouteRule{
		{Method: "GET", Path: "/api/health"},
		{Method: "POST", Path: "/api/login", AuthType: "user"},
		{Method: "GET", Path: "/api/users/:id", Auth: true},
		{Method: "POST", Path: "/api/users/:id", Roles: []string{"admin", "editor"}, RoleLogic: LogicOr, Permissions: []string{"read", "export"}, PermissionLogic: LogicAnd},
		{Method: "GET", Path: "/api/export", Disable: true, Service: "export", Level: 2},
	}
	opt, err := WithAuth(a)
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t, WithAccessRules(rules, opt))
	handle := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Called", "yes")
		id, name, err := GetCurrentIdentityByCtx(r.Context())
		switch r.URL.Path {
		case "/api/health":
			if _, ok := GetDTokenContext(r); ok || !errors.Is(err, derror.ErrNotLogin) {
				t.Error("public route received identity")
			}
		case "/api/login":
			if got, e := GetManagerByCtx(r.Context()); got != mgr || e != nil || !errors.Is(err, derror.ErrNotLogin) {
				t.Error("binding alone authenticated the user")
			}
		default:
			if err != nil || name != "user:" || id != "reader" {
				t.Errorf("identity %q %q %v", id, name, err)
			}
			if r.URL.Path != "/api/export" && pathvar.Vars(r)["id"] != "42" {
				t.Error("missing path parameter")
			}
			if current, e := GetCurrentLoginIDByCtx(r.Context()); current != id || e != nil {
				t.Error("identity not reused")
			}
		}
		w.WriteHeader(204)
	}
	s.AddRoutes([]rest.Route{
		{Method: "GET", Path: "/health", Handler: handle},
		{Method: "POST", Path: "/login", Handler: handle},
		{Method: "GET", Path: "/users/:id", Handler: handle},
		{Method: "POST", Path: "/users/:id", Handler: handle},
		{Method: "GET", Path: "/export", Handler: handle},
	}, rest.WithPrefix("/api"))
	if err := ValidateRoutes(s.Routes(), rules); err != nil {
		t.Fatal(err)
	}
	rules[3].Permissions[1] = "read"
	server, err := rest.NewServerless(s)
	if err != nil {
		t.Fatal(err)
	}
	check := func(method, url, value string, status, reads int) {
		t.Helper()
		store.reads, codec.decodes = 0, 0
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, url, nil)
		if value != "" {
			r.Header.Set("Authorization", "Bearer "+value)
		}
		server.Serve(w, r)
		if w.Code != status || (w.Header().Get("Called") == "yes") != (status == 204) {
			t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body)
		}
		if reads >= 0 && (store.reads != reads || reads <= 1 && codec.decodes != 0) {
			t.Fatalf("%s %s: reads=%d decodes=%d", method, url, store.reads, codec.decodes)
		}
	}
	check("GET", "/api/health", token, 204, 0)
	check("POST", "/api/login", "", 204, 0)
	check("GET", "/api/users/42", "", 401, 0)
	check("GET", "/api/users/42?x=1", token, 204, 1)
	check("POST", "/api/users/42", token, 403, 3)
	if err := mgr.AddPermissions(ctx, "reader", []string{"export"}); err != nil {
		t.Fatal(err)
	}
	check("POST", "/api/users/42", token, 204, 3)
	check("GET", "/api/export", token, 204, -1)
	if err := mgr.DisableServiceLevel(ctx, "reader", "export", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 204, -1)
	if err := mgr.DisableServiceLevel(ctx, "reader", "export", 2, time.Minute); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 403, -1)
	if err := mgr.UntieService(ctx, "reader", "export"); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 204, -1)

	// Isolate the device ID check from service and device type restrictions. 将具体设备 ID 校验与服务、设备类型封禁区分开。
	if err := mgr.DisableDeviceAndDeviceID(ctx, "reader", "web", "other", time.Minute); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 204, -1)
	if err := mgr.DisableDeviceAndDeviceID(ctx, "reader", "web", "pc", time.Minute); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 403, -1)
	if err := mgr.UntieDeviceAndDeviceID(ctx, "reader", "web", "pc"); err != nil {
		t.Fatal(err)
	}
	check("GET", "/api/export", token, 204, -1)
}

// TestNamespaceSelection resolves the same token independently on two routes. TestNamespaceSelection 验证两条路由在不同体系中独立解析同值 Token。
func TestNamespaceSelection(t *testing.T) {
	users, userStore, _ := newInstance(t, "user")
	admins, adminStore, _ := newInstance(t, "admin")
	for account, instance := range map[string]*dtoken.Auth{"reader": users, "operator": admins} {
		if _, err := instance.Manager().LoginWithOptions(context.Background(), dtoken.ManagerLoginOptions{LoginID: account, Token: "shared-token"}); err != nil {
			t.Fatal(err)
		}
	}
	resolve := WithManagerResolver(func(names ...string) (*dtoken.Manager, error) {
		if len(names) == 1 && names[0] == "admin" {
			return admins.Manager(), nil
		}
		return users.Manager(), nil
	})
	rules := []RouteRule{
		{Method: "GET", Path: "/me", Auth: true},
		{Method: "GET", Path: "/admin", Auth: true, AuthType: "admin"},
	}
	s := newServer(t, WithAccessRules(rules, resolve, WithAuthType("user")))
	for _, rule := range rules {
		s.AddRoute(rest.Route{Method: rule.Method, Path: rule.Path, Handler: func(w http.ResponseWriter, r *http.Request) {
			id, name, err := GetCurrentIdentityByCtx(r.Context())
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = w.Write([]byte(name + id))
		}})
	}
	srv, err := rest.NewServerless(s)
	if err != nil {
		t.Fatal(err)
	}
	userStore.reads, adminStore.reads = 0, 0
	for url, want := range map[string]string{"/me": "user:reader", "/admin": "admin:operator"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", url, nil)
		r.Header.Set("Authorization", "Bearer shared-token")
		srv.Serve(w, r)
		if w.Code != 200 || w.Body.String() != want {
			t.Fatalf("%s returned %d %s", url, w.Code, w.Body)
		}
	}
	if userStore.reads != 1 || adminStore.reads != 1 {
		t.Fatalf("user reads=%d admin reads=%d", userStore.reads, adminStore.reads)
	}
}
