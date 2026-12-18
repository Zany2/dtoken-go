package gozero

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestVerifiedIdentityAndLiveLookup distinguishes request identity from current login state. TestVerifiedIdentityAndLiveLookup 验证已校验身份快照和实时登录查询的区别。
func TestVerifiedIdentityAndLiveLookup(t *testing.T) {
	a, store, codec := newInstance(t, "user")
	mgr := a.Manager()
	token, err := mgr.Login(context.Background(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/me", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	store.reads, codec.decodes = 0, 0
	calls := 0
	handler := AuthMiddleware(WithManager(mgr))(func(w http.ResponseWriter, r *http.Request) {
		calls++
		ctx := r.Context()
		for range 3 {
			if id, err := GetCurrentLoginIDByCtx(ctx); id != "reader" || err != nil {
				t.Fatal(id, err)
			}
			if name, err := GetCurrentAuthTypeByCtx(ctx); name != "user:" || err != nil {
				t.Fatal(name, err)
			}
		}
		if store.reads != 1 || codec.decodes != 0 {
			t.Fatalf("reads=%d decodes=%d", store.reads, codec.decodes)
		}
		if err := LogoutByCtx(ctx); err != nil {
			t.Fatal(err)
		}
		if id, err := GetCurrentLoginIDByCtx(ctx); id != "reader" || err != nil {
			t.Fatal("lost request snapshot")
		}
		if id, err := GetLoginIDByCtx(ctx); id != "" || !errors.Is(err, derror.ErrInvalidToken) {
			t.Fatalf("live lookup after logout: id=%q err=%v", id, err)
		}
		w.WriteHeader(204)
	})
	w := httptest.NewRecorder()
	handler(w, r)
	if w.Code != 204 {
		t.Fatalf("first request: %d", w.Code)
	}
	w = httptest.NewRecorder()
	next := httptest.NewRequest("GET", "/me", nil)
	next.Header.Set("Authorization", "Bearer "+token)
	handler(w, next)
	if w.Code != 401 || calls != 1 {
		t.Fatalf("after logout: status=%d calls=%d", w.Code, calls)
	}
}

// TestIdentityEndsOnClose rejects identity reads after the selected manager shuts down. TestIdentityEndsOnClose 验证管理器关闭后无法复用已校验身份。
func TestIdentityEndsOnClose(t *testing.T) {
	a, _, _ := newInstance(t, "user")
	mgr := a.Manager()
	token, err := mgr.Login(context.Background(), "reader")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	AuthMiddleware(WithManager(mgr))(func(w http.ResponseWriter, r *http.Request) {
		a.Close()
		if _, _, err := GetCurrentIdentityByCtx(r.Context()); !errors.Is(err, derror.ErrManagerNotFound) {
			t.Fatalf("identity after close: %v", err)
		}
		if _, err := GetManagerByCtx(r.Context()); !errors.Is(err, derror.ErrManagerNotFound) {
			t.Fatalf("manager after close: %v", err)
		}
		w.WriteHeader(204)
	})(w, req)
	if w.Code != 204 {
		t.Fatalf("unexpected status %d", w.Code)
	}
}

// TestNestedAccess checks the identity visible during a second check and after denial. TestNestedAccess 检查二次鉴权期间和拒绝访问后的身份隔离。
func TestNestedAccess(t *testing.T) {
	user, _, _ := newInstance(t, "user")
	lookups, failures := 0, 0
	provider := contract.AccessProviderFunc{PermissionFunc: func(ctx context.Context, subject contract.AccessSubject) ([]string, error) {
		lookups++
		if subject.LoginID != "operator" {
			t.Errorf("wrong subject %q", subject.LoginID)
		}
		if _, err := GetCurrentLoginIDByCtx(ctx); !errors.Is(err, derror.ErrNotLogin) {
			t.Error("provider received outer identity")
		}
		return []string{"read"}, nil
	}}
	admin, err := dtoken.NewBuilder().AuthType("admin").SetAccessProvider(provider).IsPrintBanner(false).IsLog(false).AutoRenew(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	for id, instance := range map[string]*dtoken.Auth{"reader": user, "operator": admin} {
		if _, err := instance.Manager().LoginWithOptions(context.Background(), dtoken.ManagerLoginOptions{LoginID: id, Token: "same-token"}); err != nil {
			t.Fatal(err)
		}
	}
	fail := WithFailFunc(func(w http.ResponseWriter, r *http.Request, err error) {
		failures++
		if !errors.Is(err, derror.ErrPermissionDenied) {
			t.Errorf("unexpected failure %v", err)
		}
		if _, err := GetCurrentLoginIDByCtx(r.Context()); !errors.Is(err, derror.ErrNotLogin) {
			t.Error("failure handler received outer identity")
		}
		w.WriteHeader(http.StatusForbidden)
	})
	deny := PermissionMiddleware([]string{"delete"}, WithManager(admin.Manager()), fail)
	after := DynamicAccessMiddleware(func(*http.Request) (RouteRule, error) {
		t.Error("resolved rules after abort")
		return RouteRule{}, nil
	}, fail)
	unexpected := func(http.ResponseWriter, *http.Request) { t.Error("ran handler after denial") }
	check := AuthMiddleware(WithManager(user.Manager()))(func(w http.ResponseWriter, r *http.Request) {
		if id, err := GetCurrentLoginIDByCtx(r.Context()); id != "reader" || err != nil {
			t.Error(id, err)
		}
		deny(unexpected)(w, r)
		after(unexpected)(w, r)
	})
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer same-token")
	w := httptest.NewRecorder()
	check(w, req)
	if w.Code != http.StatusForbidden || lookups != 1 || failures != 1 {
		t.Fatalf("status=%d lookups=%d failures=%d", w.Code, lookups, failures)
	}
}
