package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineAccessQueryFailuresPreserveState checks every public access query against provider and fallback read failures. TestEngineAccessQueryFailuresPreserveState 检查各公开授权查询遇到提供器及回退读取故障时保留原状态。
func TestEngineAccessQueryFailuresPreserveState(t *testing.T) {
	ctx := context.Background()
	providerErr := errors.New("audit provider unavailable")
	for _, source := range []string{"provider", "session"} {
		mgr := newTestManager(t, nil)
		base := memory.NewStorage()
		mgr.storage = base
		token, err := mgr.Login(ctx, "account", "web", "0")
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.AddPermissions(ctx, "account", []string{"allowed"}); err != nil {
			t.Fatal(err)
		}
		if err := mgr.AddRoles(ctx, "account", []string{"allowed"}); err != nil {
			t.Fatal(err)
		}
		keys, err := base.Keys(ctx, "*")
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		before := captureTerminalLifecycle(t, mgr, ctx, keys)
		events := registerTerminalLifecycleEvents(mgr)
		var permissionCalls, roleCalls int
		var subjects []AccessSubject
		resolve := func(subject AccessSubject) ([]string, error) {
			subjects = append(subjects, subject)
			if source == "provider" {
				return []string{"allowed"}, providerErr
			}
			return nil, nil
		}
		mgr.accessProvider = AccessProviderFunc{
			PermissionFunc: func(_ context.Context, subject AccessSubject) ([]string, error) {
				permissionCalls++
				return resolve(subject)
			},
			RoleFunc: func(_ context.Context, subject AccessSubject) ([]string, error) { roleCalls++; return resolve(subject) },
		}
		for _, api := range []struct {
			name, subject      string
			get                func(context.Context, string) ([]string, error)
			has                func(context.Context, string, string) bool
			all, any           func(context.Context, string, []string) bool
			check              func(context.Context, string, string) error
			checkAll, checkAny func(context.Context, string, []string) error
			role, byToken      bool
		}{
			{"permissions/account", "account", mgr.GetPermissions, mgr.HasPermission, mgr.HasPermissionsAnd, mgr.HasPermissionsOr, mgr.CheckPermission, mgr.CheckPermissionAnd, mgr.CheckPermissionOr, false, false},
			{"permissions/token", token, mgr.GetPermissionsByToken, mgr.HasPermissionByToken, mgr.HasPermissionsAndByToken, mgr.HasPermissionsOrByToken, mgr.CheckPermissionByToken, mgr.CheckPermissionAndByToken, mgr.CheckPermissionOrByToken, false, true},
			{"roles/account", "account", mgr.GetRoles, mgr.HasRole, mgr.HasRolesAnd, mgr.HasRolesOr, mgr.CheckRole, mgr.CheckRoleAnd, mgr.CheckRoleOr, true, false},
			{"roles/token", token, mgr.GetRolesByToken, mgr.HasRoleByToken, mgr.HasRolesAndByToken, mgr.HasRolesOrByToken, mgr.CheckRoleByToken, mgr.CheckRoleAndByToken, mgr.CheckRoleOrByToken, true, true},
		} {
			for _, operation := range []string{"get", "has", "all", "any", "check", "check all", "check any"} {
				t.Run(source+"/"+api.name+"/"+operation, func(t *testing.T) {
					storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
					mgr.storage = storage
					wantErr := providerErr
					if source == "session" {
						storage.failGetKey = mgr.getSessionKey("account")
						wantErr = derror.ErrStorageUnavailable
					}
					permissionCalls, roleCalls, subjects = 0, 0, nil
					var gotErr error
					var allowed bool
					switch operation {
					case "get":
						var values []string
						values, gotErr = api.get(ctx, api.subject)
						if values != nil {
							t.Errorf("failed query returned values: %v", values)
						}
					case "has":
						allowed = api.has(ctx, api.subject, "allowed")
					case "all":
						allowed = api.all(ctx, api.subject, []string{"allowed"})
					case "any":
						allowed = api.any(ctx, api.subject, []string{"allowed"})
					case "check":
						gotErr = api.check(ctx, api.subject, "allowed")
					case "check all":
						gotErr = api.checkAll(ctx, api.subject, []string{"allowed"})
					case "check any":
						gotErr = api.checkAny(ctx, api.subject, []string{"allowed"})
					}
					boolean := operation == "has" || operation == "all" || operation == "any"
					if allowed || !boolean && !errors.Is(gotErr, wantErr) {
						t.Fatalf("allowed=%v, error=%v, want %v", allowed, gotErr, wantErr)
					}
					wantPermissions, wantRoles := 1, 0
					if api.role {
						wantPermissions, wantRoles = 0, 1
					}
					wantSubject := AccessSubject{AuthType: mgr.config.AuthType, LoginID: "account"}
					if api.byToken {
						wantSubject.Token, wantSubject.Device, wantSubject.DeviceID = token, "web", "0"
					}
					if permissionCalls != wantPermissions || roleCalls != wantRoles || len(subjects) != 1 || subjects[0] != wantSubject {
						t.Fatalf("provider calls=%d/%d, subjects=%+v", permissionCalls, roleCalls, subjects)
					}
					wantReads := 0
					if source == "session" {
						wantReads = 1
					}
					if storage.gets[mgr.getSessionKey("account")] != wantReads || len(events()) != 0 {
						t.Fatalf("fallback reads=%d, events=%d", storage.gets[mgr.getSessionKey("account")], len(events()))
					}
					storage.failGetKey = ""
					assertSessionAuditUnchanged(t, mgr, before, at)
				})
			}
		}
	}
}

// TestEngineAccessListRequirements checks empty and mixed requirements through public authorization APIs. TestEngineAccessListRequirements 通过公开授权 API 核对空要求与混合要求。
func TestEngineAccessListRequirements(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	base := memory.NewStorage()
	mgr.storage = base
	token, err := mgr.Login(ctx, "account", "web", "0")
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddPermissions(ctx, "account", []string{"allowed"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.AddRoles(ctx, "account", []string{"allowed"}); err != nil {
		t.Fatal(err)
	}
	keys, err := base.Keys(ctx, "*")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, keys)
	events := registerTerminalLifecycleEvents(mgr)
	for _, api := range []struct {
		name, subject, key string
		all, any           func(context.Context, string, []string) bool
		checkAll, checkAny func(context.Context, string, []string) error
		event              listener.Event
		denied             error
	}{
		{"permissions/account", "account", listener.ExtraKeyPermissions, mgr.HasPermissionsAnd, mgr.HasPermissionsOr, mgr.CheckPermissionAnd, mgr.CheckPermissionOr, listener.EventPermissionCheck, derror.ErrPermissionDenied},
		{"permissions/token", token, listener.ExtraKeyPermissions, mgr.HasPermissionsAndByToken, mgr.HasPermissionsOrByToken, mgr.CheckPermissionAndByToken, mgr.CheckPermissionOrByToken, listener.EventPermissionCheck, derror.ErrPermissionDenied},
		{"roles/account", "account", listener.ExtraKeyRoles, mgr.HasRolesAnd, mgr.HasRolesOr, mgr.CheckRoleAnd, mgr.CheckRoleOr, listener.EventRoleCheck, derror.ErrRoleDenied},
		{"roles/token", token, listener.ExtraKeyRoles, mgr.HasRolesAndByToken, mgr.HasRolesOrByToken, mgr.CheckRoleAndByToken, mgr.CheckRoleOrByToken, listener.EventRoleCheck, derror.ErrRoleDenied},
	} {
		for _, tc := range []struct {
			name     string
			required []string
			all, any bool
		}{
			{"empty", nil, false, false},
			{"empty item", []string{""}, false, false},
			{"empty and allowed", []string{"", "allowed"}, false, true},
			{"allowed", []string{"allowed"}, true, true},
			{"missing", []string{"missing"}, false, false},
			{"allowed and missing", []string{"allowed", "missing"}, false, true},
		} {
			t.Run(api.name+"/"+tc.name, func(t *testing.T) {
				start := len(events())
				if got := api.all(ctx, api.subject, tc.required); got != tc.all {
					t.Errorf("AND = %v, want %v", got, tc.all)
				}
				if got := api.any(ctx, api.subject, tc.required); got != tc.any {
					t.Errorf("OR = %v, want %v", got, tc.any)
				}
				for _, check := range []struct {
					call func(context.Context, string, []string) error
					want bool
				}{{api.checkAll, tc.all}, {api.checkAny, tc.any}} {
					err := check.call(ctx, api.subject, tc.required)
					if check.want && err != nil || !check.want && !errors.Is(err, api.denied) {
						t.Errorf("Check error = %v, allowed=%v", err, check.want)
					}
				}
				got := events()[start:]
				if len(got) != 4 {
					t.Fatalf("check events = %d, want 4", len(got))
				}
				for i, e := range got {
					logic, result := listener.LogicAnd, tc.all
					if i%2 != 0 {
						logic, result = listener.LogicOr, tc.any
					}
					wantToken, wantDevice, wantDeviceID := "", "", ""
					if api.subject == token {
						wantToken, wantDevice, wantDeviceID = token, "web", "0"
					}
					if e.Event != api.event || e.LoginID != "account" || e.Token != wantToken || e.Device != wantDevice || e.DeviceID != wantDeviceID || e.Extra[listener.ExtraKeyLogic] != logic || e.Extra[listener.ExtraKeyResult] != result || !reflect.DeepEqual(e.Extra[api.key], tc.required) {
						t.Errorf("check event %d = %+v", i, e)
					}
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
			})
		}
	}
}

// TestEngineAccessMutationFailureAllowsRetry checks actual persisted access lists and change events after retry. TestEngineAccessMutationFailureAllowsRetry 检查变更失败及重试后的真实授权列表和变更事件。
func TestEngineAccessMutationFailureAllowsRetry(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"permission", "role"} {
		for _, scope := range []string{"account", "token"} {
			for _, action := range []string{"add", "remove"} {
				for _, failure := range []string{"read", "write"} {
					t.Run(kind+"/"+scope+"/"+action+"/"+failure, func(t *testing.T) {
						mgr := newTestManager(t, nil)
						base := memory.NewStorage()
						mgr.storage = base
						token, err := mgr.Login(ctx, "account")
						if err != nil {
							t.Fatal(err)
						}
						if _, err := mgr.Login(ctx, "unrelated"); err != nil {
							t.Fatal(err)
						}
						if err := mgr.AddPermissions(ctx, "account", []string{"existing", "kept"}); err != nil {
							t.Fatal(err)
						}
						if err := mgr.AddRoles(ctx, "account", []string{"existing", "kept"}); err != nil {
							t.Fatal(err)
						}
						keys, err := base.Keys(ctx, "*")
						if err != nil {
							t.Fatal(err)
						}
						at := time.Now()
						before := captureTerminalLifecycle(t, mgr, ctx, keys)
						storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
						mgr.storage = storage
						key := mgr.getSessionKey("account")
						if failure == "read" {
							storage.failGetKey = key
						} else {
							storage.failSetKey = key
						}
						calls := map[string]func(context.Context, string, []string) error{
							"permission/account/add": mgr.AddPermissions, "permission/account/remove": mgr.RemovePermissions,
							"permission/token/add": mgr.AddPermissionsByToken, "permission/token/remove": mgr.RemovePermissionsByToken,
							"role/account/add": mgr.AddRoles, "role/account/remove": mgr.RemoveRoles,
							"role/token/add": mgr.AddRolesByToken, "role/token/remove": mgr.RemoveRolesByToken,
						}
						call, subject := calls[kind+"/"+scope+"/"+action], "account"
						if scope == "token" {
							subject = token
						}
						value, expected := "new", []string{"existing", "kept", "new"}
						if action == "remove" {
							value, expected = "existing", []string{"kept"}
						}
						events := registerTerminalLifecycleEvents(mgr)
						if err := call(ctx, subject, []string{value}); !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
							t.Fatalf("failed mutation = %v, events=%d", err, len(events()))
						}
						storage.failGetKey, storage.failSetKey = "", ""
						assertSessionAuditUnchanged(t, mgr, before, at)
						if err := call(ctx, subject, []string{value}); err != nil {
							t.Fatal(err)
						}
						sess, err := mgr.getSession(ctx, "account")
						if err != nil {
							t.Fatal(err)
						}
						changed, kept := sess.Permissions, sess.Roles
						wantEvent, eventKey := listener.EventPermissionChange, listener.ExtraKeyPermissions
						if kind == "role" {
							changed, kept = sess.Roles, sess.Permissions
							wantEvent, eventKey = listener.EventRoleChange, listener.ExtraKeyRoles
						}
						if !reflect.DeepEqual(changed, expected) || !reflect.DeepEqual(kept, []string{"existing", "kept"}) {
							t.Fatalf("changed=%v, kept=%v", changed, kept)
						}
						got := events()
						if len(got) != 1 || got[0].Event != wantEvent || got[0].LoginID != "account" || got[0].Extra[listener.ExtraKeyAction] != action || !reflect.DeepEqual(got[0].Extra[eventKey], []string{value}) {
							t.Fatalf("retry events = %+v", got)
						}
						delete(before.values, key)
						assertSessionAuditUnchanged(t, mgr, before, at)
						if err := call(ctx, subject, []string{value}); err != nil || len(events()) != 1 {
							t.Fatalf("repeated mutation = %v, events=%d", err, len(events()))
						}
					})
				}
			}
		}
	}
}
