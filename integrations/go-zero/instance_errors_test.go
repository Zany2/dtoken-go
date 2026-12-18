package gozero

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestInstanceBindingReturnsErrors checks invalid instances before and after registration. TestInstanceBindingReturnsErrors 检查注册前及注册后实例失效的处理。
func TestInstanceBindingReturnsErrors(t *testing.T) {
	a, _, _ := newInstance(t, "user")
	option, err := WithAuth(a)
	if err != nil || option == nil {
		t.Fatalf("open instance: %v", err)
	}
	a.Close()
	for _, invalid := range []*dtoken.Auth{nil, a} {
		if opt, err := WithAuth(invalid); opt != nil || !errors.Is(err, derror.ErrManagerNotFound) {
			t.Fatalf("WithAuth: %v", err)
		}
		if mw, err := Context(invalid); mw != nil || !errors.Is(err, derror.ErrManagerNotFound) {
			t.Fatalf("Context: %v", err)
		}
	}

	fallback, _, _ := newInstance(t, "other")
	resolver := WithManagerResolver(func(...string) (*dtoken.Manager, error) {
		t.Error("closed instance fell back to resolver")
		return fallback.Manager(), nil
	})
	check := AuthMiddleware(option, resolver)(func(http.ResponseWriter, *http.Request) { t.Error("closed manager reached handler") })
	w := httptest.NewRecorder()
	check(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("closed manager: %d", w.Code)
	}
}

// TestMissingScope verifies facade defaults without an active request. TestMissingScope 验证缺少请求作用域时门面方法的返回值。
func TestMissingScope(t *testing.T) {
	if _, ok := GetDTokenContext(nil); ok {
		t.Fatal("unexpected nil request binding")
	}
	if _, err := GetManagerByCtx(nil); !errors.Is(err, derror.ErrNotLogin) {
		t.Fatal(err)
	}
	if _, err := GetTokenValueByCtx(nil); !errors.Is(err, derror.ErrNotLogin) {
		t.Fatal(err)
	}
	if _, err := GetCurrentAuthTypeByCtx(nil); !errors.Is(err, derror.ErrNotLogin) {
		t.Fatal(err)
	}
	if IsLoginByCtx(nil) || HasRoleByCtx(nil, "admin") {
		t.Fatal("unbound request authenticated")
	}
	if err := CheckLoginByCtx(nil); !errors.Is(err, derror.ErrNotLogin) {
		t.Fatal(err)
	}
}
