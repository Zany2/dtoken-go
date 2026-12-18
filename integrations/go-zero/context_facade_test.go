package gozero

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestContextFacade checks request helpers against persisted manager data. TestContextFacade 对照管理器持久化数据检查请求门面。
func TestContextFacade(t *testing.T) {
	a, _, _ := newInstance(t, "user")
	mgr := a.Manager()
	bind, err := Context(a)
	if err != nil {
		t.Fatal(err)
	}
	var token string
	bind(func(w http.ResponseWriter, r *http.Request) {
		var err error
		token, err = LoginByCtx(r.Context(), "reader", "web", "browser")
		if err != nil {
			t.Fatal(err)
		}
	})(httptest.NewRecorder(), httptest.NewRequest("POST", "/login", nil))
	if token == "" {
		t.Fatal("no token issued")
	}

	req := httptest.NewRequest("GET", "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	bind(RequireLogin()(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if got, err := GetManagerByCtx(ctx); got != mgr || err != nil {
			t.Fatal("wrong manager", err)
		}
		if got, err := GetTokenValueByCtx(ctx); got != token || err != nil {
			t.Fatal("wrong token", err)
		}
		if !IsLoginByCtx(ctx) || CheckLoginByCtx(ctx) != nil {
			t.Fatal("live login check failed")
		}
		if info, err := GetTokenInfoByCtx(ctx); err != nil || info == nil || info.LoginID != "reader" {
			t.Fatal("token details", err)
		}
		if info, err := IntrospectTokenByCtx(ctx); err != nil || info == nil || !info.Active || info.LoginID != "reader" {
			t.Fatal("introspection", err)
		}
		if ttl, err := GetTokenTTLByCtx(ctx); err != nil || ttl <= 0 {
			t.Fatal("TTL", ttl, err)
		}
		if device, err := GetDeviceByCtx(ctx); err != nil || device != "web" {
			t.Fatal("device", device, err)
		}
		if id, err := GetDeviceIDByCtx(ctx); err != nil || id != "browser" {
			t.Fatal("device ID", id, err)
		}
		if n, err := GetOnlineTerminalCountByCtx(ctx); err != nil || n != 1 {
			t.Fatal("terminals", n, err)
		}

		if err := SetSessionValueByCtx(ctx, "lang", "zh"); err != nil {
			t.Fatal(err)
		}
		if v, found, err := mgr.GetSessionValue(ctx, "reader", "lang"); err != nil || !found || v != "zh" {
			t.Fatal("session not persisted", v, found, err)
		}
		if err := DeleteSessionValueByCtx(ctx, "lang"); err != nil {
			t.Fatal(err)
		}
		if _, found, err := GetSessionValueByCtx(ctx, "lang"); err != nil || found {
			t.Fatal("session key survived deletion", err)
		}

		if err := AddRolesByCtx(ctx, []string{"reader"}); err != nil {
			t.Fatal(err)
		}
		if err := AddPermissionsByCtx(ctx, []string{"post:read"}); err != nil {
			t.Fatal(err)
		}
		roles, perms := []string{"admin", "reader"}, []string{"post:read", "post:delete"}
		if !HasRolesOrByCtx(ctx, roles) || HasRolesAndByCtx(ctx, roles) || !HasPermissionsOrByCtx(ctx, perms) || HasPermissionsAndByCtx(ctx, perms) {
			t.Fatal("unexpected grant logic")
		}
		if err := RemoveRolesByCtx(ctx, []string{"reader"}); err != nil {
			t.Fatal(err)
		}
		if err := RemovePermissionsByCtx(ctx, []string{"post:read"}); err != nil {
			t.Fatal(err)
		}
		if HasRoleByCtx(ctx, "reader") || HasPermissionByCtx(ctx, "post:read") {
			t.Fatal("removed grants still active")
		}
		w.WriteHeader(204)
	}))(w, req)
	if w.Code != 204 {
		t.Fatalf("protected handler: %d", w.Code)
	}
}
