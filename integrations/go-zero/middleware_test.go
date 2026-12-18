package gozero

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zany2/dtoken-go"
	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/rest"
)

type observedStore struct {
	contract.Storage
	reads   int
	readErr error
}

func (s *observedStore) Get(ctx context.Context, key string) (any, error) {
	s.reads++
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.Storage.Get(ctx, key)
}

type observedCodec struct {
	jsoncodec.JSONSerializer
	decodes int
}

func (c *observedCodec) Decode(data []byte, target any) error {
	c.decodes++
	return c.JSONSerializer.Decode(data, target)
}

func newInstance(t *testing.T, name string) (*dtoken.Auth, *observedStore, *observedCodec) {
	t.Helper()
	store := &observedStore{Storage: memory.NewStorage()}
	codec := &observedCodec{}
	a, err := dtoken.NewBuilder().AuthType(name).Storage(store).SetCodec(codec).IsPrintBanner(false).IsLog(false).AutoRenew(false).AsyncEvent(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Manager().CloseManager)
	return a, store, codec
}

func newServer(t *testing.T, opts ...rest.RunOption) *rest.Server {
	t.Helper()
	var cfg rest.RestConf
	if err := conf.LoadFromYamlBytes([]byte("Name: gozero-test\nHost: localhost\nPort: 0\n"), &cfg); err != nil {
		t.Fatal(err)
	}
	s, err := rest.NewServer(cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestNativeMiddleware checks namespace isolation, identity lifetime and failure handling. TestNativeMiddleware 检查体系隔离、身份生命周期和失败处理。
func TestNativeMiddleware(t *testing.T) {
	user, _, _ := newInstance(t, "user")
	admin, _, _ := newInstance(t, "admin")
	if _, err := WithAuth(nil); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatal(err)
	}
	token, err := user.Manager().Login(context.Background(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	req := func() *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	bind, err := Context(user)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	bind(RequireLogin()(func(w http.ResponseWriter, r *http.Request) {
		calls++
		adapter, err := GetRequestContextByCtx(r.Context())
		if err != nil || adapter.(contract.RequestContextExt).GetRawRequest() != r {
			t.Error("adapter and handler received different requests")
		}
		if id, err := GetCurrentLoginIDByCtx(r.Context()); id != "reader" || err != nil {
			t.Error(id, err)
		}
		RegisterDTokenContextMiddleware(WithManager(admin.Manager()))(func(_ http.ResponseWriter, other *http.Request) {
			calls++
			if _, err := GetCurrentLoginIDByCtx(other.Context()); !errors.Is(err, derror.ErrNotLogin) {
				t.Error("inherited another namespace")
			}
		})(w, r)
		r.Header.Set("Authorization", "Bearer changed")
		if _, err := GetCurrentLoginIDByCtx(r.Context()); !errors.Is(err, derror.ErrNotLogin) {
			t.Error("stale identity")
		}
	}))(httptest.NewRecorder(), req())
	if calls != 2 {
		t.Fatal(calls)
	}
	fail := WithFailFunc(func(w http.ResponseWriter, r *http.Request, err error) { w.WriteHeader(418) })
	resolver := WithManagerResolver(func(...string) (*dtoken.Manager, error) { return user.Manager(), nil })
	for _, mw := range []rest.Middleware{
		AuthMiddleware(nil, resolver, fail),
		AuthMiddleware(WithManager(nil), resolver, fail),
		AuthMiddleware(WithAuthType("admin"), resolver, fail),
		AuthMiddleware(WithAuthType("admin"), WithManager(user.Manager()), fail),
		RoleMiddleware([]string{"missing"}, resolver, fail),
		PermissionMiddleware([]string{"missing"}, resolver, fail),
		DynamicAccessMiddleware(func(*http.Request) (RouteRule, error) { return RouteRule{}, derror.ErrInvalidParam }, fail),
	} {
		w := httptest.NewRecorder()
		mw(func(http.ResponseWriter, *http.Request) { t.Error("called after failure") })(w, req())
		if w.Code != 418 {
			t.Fatal(w.Code)
		}
	}
}

// TestNativeGrantLogic checks the default logic and per-group overrides. TestNativeGrantLogic 检查默认匹配方式及角色和权限各自的覆盖规则。
func TestNativeGrantLogic(t *testing.T) {
	a, _, _ := newInstance(t, "user")
	mgr := a.Manager()
	ctx := context.Background()
	token, err := mgr.Login(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddRoles(ctx, "reader", []string{"reader"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddPermissions(ctx, "reader", []string{"read"}); err != nil {
		t.Fatal(err)
	}

	opt := WithManager(mgr)
	anyGrant := WithLogicType(LogicOr)
	roles := []string{"reader", "admin"}
	perms := []string{"read", "delete"}
	mixed := RouteRule{Roles: roles, RoleLogic: LogicOr, Permissions: perms, PermissionLogic: LogicAnd}
	for _, tc := range []struct {
		name   string
		mw     rest.Middleware
		status int
	}{
		{"all roles", RoleMiddleware(roles, opt), 403},
		{"any role", RoleMiddleware(roles, opt, anyGrant), 204},
		{"all permissions", PermissionMiddleware(perms, opt), 403},
		{"any permission", PermissionMiddleware(perms, opt, anyGrant), 204},
		{"both groups", AccessMiddleware(RouteRule{Roles: roles, Permissions: perms}, opt, anyGrant), 204},
		{"permission override", AccessMiddleware(mixed, opt, anyGrant), 403},
		{"role required", AccessMiddleware(RouteRule{Roles: []string{"admin"}, Permissions: perms}, opt, anyGrant), 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			tc.mw(func(w http.ResponseWriter, r *http.Request) {
				if id, err := GetCurrentLoginIDByCtx(r.Context()); err != nil || id != "reader" {
					t.Errorf("identity %q: %v", id, err)
				}
				w.WriteHeader(204)
			})(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d, want %d", w.Code, tc.status)
			}
		})
	}
}

// TestDynamicAccessPerRequest checks that a shared handler resolves each request exactly once. TestDynamicAccessPerRequest 验证共用处理器对每个请求仅解析一次规则。
func TestDynamicAccessPerRequest(t *testing.T) {
	a, _, _ := newInstance(t, "user")
	ctx := context.Background()
	token, err := a.Manager().Login(ctx, "reader")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Manager().AddPermissions(ctx, "reader", []string{"read"}); err != nil {
		t.Fatal(err)
	}

	calls := 0
	mw := DynamicAccessMiddleware(func(r *http.Request) (RouteRule, error) {
		calls++
		action := r.URL.Query().Get("action")
		if action == "" {
			return RouteRule{Level: 1}, nil
		}
		return RouteRule{Permissions: []string{action}}, nil
	}, WithManager(a.Manager()))
	handle := mw(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for i, tc := range []struct {
		action string
		status int
	}{{"read", 204}, {"delete", 403}, {"", 400}, {"read", 204}} {
		r := httptest.NewRequest("GET", "/orders?action="+tc.action, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handle(w, r)
		if w.Code != tc.status || calls != i+1 {
			t.Fatalf("action %q: status=%d calls=%d, want %d and %d", tc.action, w.Code, calls, tc.status, i+1)
		}
	}
}
