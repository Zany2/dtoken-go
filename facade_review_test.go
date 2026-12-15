package dtoken

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"
)

// TestFacadeRejectsClosedManager verifies external closure invalidates existing facades. TestFacadeRejectsClosedManager 验证外部关闭后已有门面不再使用旧管理器。
func TestFacadeRejectsClosedManager(t *testing.T) {
	for _, scenario := range []string{"direct", "replace", "delete", "shared-auth"} {
		t.Run(scenario, func(t *testing.T) {
			DeleteAllManager()
			t.Cleanup(DeleteAllManager)
			mgr := newRegistryTestManager("closed-facade", &registryTestPool{})
			if err := SetManager(mgr); err != nil {
				t.Fatalf("register authentication: %v", err)
			}
			auth := New(mgr)
			t.Cleanup(auth.Close)
			if got, err := requireTestManager(auth); err != nil || got != mgr {
				t.Fatalf("open requireManager() = %v, %v", got, err)
			}

			var replacement *manager.Manager
			switch scenario {
			case "direct":
				mgr.CloseManager()
			case "replace":
				replacement = newRegistryTestManager("closed-facade", &registryTestPool{})
				if err := SetManager(replacement); err != nil {
					t.Fatalf("register authentication: %v", err)
				}
			case "delete":
				if err := DeleteManager("closed-facade"); err != nil {
					t.Fatal(err)
				}
			case "shared-auth":
				New(mgr).Close()
			}

			ctx := context.Background()
			if !auth.IsClosed() || auth.Manager() != nil {
				t.Fatal("fixed facade exposed an engine closed through another entry point")
			}
			if got, err := requireTestManager(auth); got != nil || !errors.Is(err, derror.ErrManagerNotFound) {
				t.Fatalf("closed requireManager() = %v, %v", got, err)
			}
			if token, err := auth.LoginID(ctx, "user"); token != "" || !errors.Is(err, derror.ErrManagerNotFound) {
				t.Fatalf("closed LoginID() = %q, %v", token, err)
			}
			if auth.IsLogin(ctx, "token") {
				t.Fatal("closed IsLogin() = true")
			}
			if auth.EventManager() != nil {
				t.Fatal("closed EventManager() must be nil")
			}

			if replacement != nil {
				auth.Close()
				if got, err := GetManager("closed-facade"); err != nil || got != replacement || got.IsClosed() {
					t.Fatalf("replacement GetManager() = %v, %v", got, err)
				}
				return
			}
			if got, err := GetManager("closed-facade"); got != nil || !errors.Is(err, derror.ErrManagerNotFound) {
				t.Fatalf("closed GetManager() = %v, %v", got, err)
			}
			if !AuthType("closed-facade").IsClosed() {
				t.Fatal("selector reports a removed or closed engine as available")
			}
			if got, err := GetEventManager("closed-facade"); got != nil || !errors.Is(err, derror.ErrManagerNotFound) {
				t.Fatalf("closed GetEventManager() = %v, %v", got, err)
			}
			if err := AuthType("closed-facade").CheckLogin(ctx, "token"); !errors.Is(err, derror.ErrManagerNotFound) {
				t.Fatalf("closed CheckLogin() error = %v", err)
			}
		})
	}
}

// TestFacadeSingleAccessOptions rejects lists on single checks across all three entry points. TestFacadeSingleAccessOptions 验证三种入口的单项校验均拒绝列表参数。
func TestFacadeSingleAccessOptions(t *testing.T) {
	CloseAll()
	t.Cleanup(CloseAll)
	ctx := context.Background()
	auth, err := registryBuilder().Build()
	if err != nil {
		t.Fatal(err)
	}
	token, err := auth.LoginID(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.AddPermissions(ctx, PermissionOptions{LoginID: "user", Permission: "read"}); err != nil {
		t.Fatal(err)
	}
	if err := auth.AddRoles(ctx, RoleOptions{LoginID: "user", Role: "reader"}); err != nil {
		t.Fatal(err)
	}
	selector := AuthType(auth.Config().AuthType)
	for _, entry := range []struct {
		name       string
		permission func(context.Context, PermissionOptions) error
		role       func(context.Context, RoleOptions) error
	}{
		{"default", CheckPermission, CheckRole},
		{"instance", auth.CheckPermission, auth.CheckRole},
		{"selector", selector.CheckPermission, selector.CheckRole},
	} {
		t.Run(entry.name, func(t *testing.T) {
			for _, byToken := range []bool{false, true} {
				p := PermissionOptions{LoginID: "user", Permission: "read", Permissions: []string{"write"}}
				r := RoleOptions{LoginID: "user", Role: "reader", Roles: []string{"editor"}}
				if byToken {
					p.LoginID, p.Token = "", token
					r.LoginID, r.Token = "", token
				}
				if err := entry.permission(ctx, p); !errors.Is(err, derror.ErrInvalidParam) {
					t.Fatalf("mixed permission, byToken=%v: %v", byToken, err)
				}
				if err := entry.role(ctx, r); !errors.Is(err, derror.ErrInvalidParam) {
					t.Fatalf("mixed role, byToken=%v: %v", byToken, err)
				}
				p.Permissions, r.Roles = []string{}, []string{}
				if err := entry.permission(ctx, p); err != nil {
					t.Fatal(err)
				}
				if err := entry.role(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	auth.Close()
	if err := auth.CheckPermission(ctx, PermissionOptions{Permissions: []string{"read"}}); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("closed permission check = %v", err)
	}
	if err := selector.CheckRole(ctx, RoleOptions{Roles: []string{"reader"}}); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("closed role check = %v", err)
	}
}

// TestFacadeBatchAccessOptions checks ordering and mixed single/list requirements in memory. TestFacadeBatchAccessOptions 通过内存核对单值和列表混用时的顺序与批量校验。
func TestFacadeBatchAccessOptions(t *testing.T) {
	ctx := context.Background()
	auth, err := registryBuilder().BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	token, err := auth.LoginID(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}
	p := PermissionOptions{Token: token, Permission: "read", Permissions: []string{"write"}}
	r := RoleOptions{LoginID: "user", Role: "reader", Roles: []string{"editor"}}
	if err := auth.AddPermissions(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := auth.AddRoles(ctx, r); err != nil {
		t.Fatal(err)
	}
	sess, err := auth.GetSession(ctx, "user")
	if err != nil || sess == nil || !slices.Equal(sess.Permissions, []string{"read", "write"}) || !slices.Equal(sess.Roles, []string{"reader", "editor"}) {
		t.Fatalf("session = %+v, %v", sess, err)
	}
	p.Permission, r.Role = "missing", "missing"
	if err := auth.CheckPermissionsAnd(ctx, p); !errors.Is(err, derror.ErrPermissionDenied) {
		t.Fatalf("permission AND = %v", err)
	}
	if err := auth.CheckRolesAnd(ctx, r); !errors.Is(err, derror.ErrRoleDenied) {
		t.Fatalf("role AND = %v", err)
	}
	if err := auth.CheckPermissionsOr(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := auth.CheckRolesOr(ctx, r); err != nil {
		t.Fatal(err)
	}
	p.Permission, r.Role = "read", "reader"
	if err := auth.RemovePermissions(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := auth.RemoveRoles(ctx, r); err != nil {
		t.Fatal(err)
	}
	sess, err = auth.GetSession(ctx, "user")
	if err != nil || sess == nil || len(sess.Permissions) != 0 || len(sess.Roles) != 0 {
		t.Fatalf("session after removal = %+v, %v", sess, err)
	}
	if !slices.Equal(p.Permissions, []string{"write"}) || !slices.Equal(r.Roles, []string{"editor"}) {
		t.Fatal("batch operation modified caller lists")
	}
}

// TestDisableFacadePreservesValidation verifies wrappers never broaden invalid disable requests. TestDisableFacadePreservesValidation 验证门面不会扩大非法封禁请求的范围。
func TestDisableFacadePreservesValidation(t *testing.T) {
	DeleteAllManager()
	t.Cleanup(DeleteAllManager)
	mgr, err := buildTestManager(NewBuilder().IsPrintBanner(false).AutoRenew(false).AuthType("disable-validation"))
	if err != nil {
		t.Fatal(err)
	}
	if err := SetManager(mgr); err != nil {
		t.Fatalf("register authentication: %v", err)
	}
	auth := New(mgr)
	ctx := context.Background()

	serviceCalls := []struct {
		name string
		call func(int) error
	}{
		{"instance-options", func(level int) error {
			return auth.DisableService(ctx, ServiceDisableOptions{LoginID: "user", Service: "service", Level: level, Duration: time.Minute})
		}},
		{"root-options", func(level int) error {
			return AuthType("disable-validation").DisableService(ctx, ServiceDisableOptions{LoginID: "user", Service: "service", Level: level, Duration: time.Minute})
		}},
		{"instance-level", func(level int) error {
			return auth.DisableServiceLevel(ctx, "user", "service", level, time.Minute)
		}},
		{"instance-level-reason", func(level int) error {
			return auth.DisableServiceLevelWithReason(ctx, "user", "service", level, time.Minute, "reason")
		}},
	}
	for _, tc := range serviceCalls {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(-1); !errors.Is(err, derror.ErrInvalidParam) {
				t.Fatalf("negative level error = %v, want ErrInvalidParam", err)
			}
			if info, err := auth.GetDisableServiceInfo(ctx, "user", "service"); !errors.Is(err, derror.ErrServiceNotDisabled) || info != nil {
				t.Fatalf("invalid request created service disable: %v, %v", info, err)
			}
			for _, level := range []int{0, 2} {
				if err := tc.call(level); err != nil {
					t.Fatalf("level %d error = %v", level, err)
				}
				if info, err := auth.GetDisableServiceInfo(ctx, "user", "service"); err != nil || info == nil || info.Level != level {
					t.Fatalf("level %d info = %v, %v", level, info, err)
				}
			}
			if err := auth.UntieService(ctx, "user", "service"); err != nil {
				t.Fatal(err)
			}
		})
	}

	for _, withReason := range []bool{false, true} {
		for _, deviceID := range []string{"", "   "} {
			var err error
			if withReason {
				err = auth.DisableDeviceAndDeviceIDWithReason(ctx, "user", "web", deviceID, time.Minute, "reason")
			} else {
				err = auth.DisableDeviceAndDeviceID(ctx, "user", "web", deviceID, time.Minute)
			}
			if !errors.Is(err, derror.ErrInvalidParam) {
				t.Fatalf("deviceID %q, withReason %v: error = %v, want ErrInvalidParam", deviceID, withReason, err)
			}
			if info, err := auth.GetDisableDeviceInfo(ctx, "user", "web"); !errors.Is(err, derror.ErrDeviceNotDisabled) || info != nil {
				t.Fatalf("invalid request disabled device type: %v, %v", info, err)
			}
		}
	}
}
