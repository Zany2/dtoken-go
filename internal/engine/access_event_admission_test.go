package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestAccessChecksPreserveEventObservers verifies public decisions, payloads and queued snapshots for every observation mode. TestAccessChecksPreserveEventObservers 验证各种观察模式下公开校验的结果、载荷及排队快照。
func TestAccessChecksPreserveEventObservers(t *testing.T) {
	ctx := context.Background()
	for _, roles := range []bool{false, true} {
		for _, byToken := range []bool{false, true} {
			for _, observer := range []string{"none", "unrelated", "disabled", "specific", "wildcard", "filter", "statistics", "logger"} {
				t.Run("roles="+testBoolName(roles)+"/token="+testBoolName(byToken)+"/"+observer, func(t *testing.T) {
					values := []string{"read", "write"}
					m := newTestManagerWithAccessProvider(t, func(cfg *config.Config) { cfg.AsyncEvent = true }, AccessProviderFunc{
						PermissionFunc: func(context.Context, AccessSubject) ([]string, error) { return values, nil },
						RoleFunc:       func(context.Context, AccessSubject) ([]string, error) { return values, nil },
					})
					const loginID = "access-event-observer"
					token, err := m.Login(ctx, loginID, "web", "browser")
					if err != nil {
						t.Fatal(err)
					}
					pool := &managerQueuedMaintenancePool{}
					m.pool = pool
					t.Cleanup(pool.runAll)
					event, singleKey, listKey, denied := listener.EventPermissionCheck, listener.ExtraKeyPermission, listener.ExtraKeyPermissions, derror.ErrPermissionDenied
					singleHas, andHas, orHas := m.HasPermission, m.HasPermissionsAnd, m.HasPermissionsOr
					singleCheck, andCheck, orCheck := m.CheckPermission, m.CheckPermissionAnd, m.CheckPermissionOr
					id := loginID
					if roles {
						event, singleKey, listKey, denied = listener.EventRoleCheck, listener.ExtraKeyRole, listener.ExtraKeyRoles, derror.ErrRoleDenied
						singleHas, andHas, orHas = m.HasRole, m.HasRolesAnd, m.HasRolesOr
						singleCheck, andCheck, orCheck = m.CheckRole, m.CheckRoleAnd, m.CheckRoleOr
					}
					if byToken {
						id = token
						singleHas, andHas, orHas = m.HasPermissionByToken, m.HasPermissionsAndByToken, m.HasPermissionsOrByToken
						singleCheck, andCheck, orCheck = m.CheckPermissionByToken, m.CheckPermissionAndByToken, m.CheckPermissionOrByToken
						if roles {
							singleHas, andHas, orHas = m.HasRoleByToken, m.HasRolesAndByToken, m.HasRolesOrByToken
							singleCheck, andCheck, orCheck = m.CheckRoleByToken, m.CheckRoleAndByToken, m.CheckRoleOrByToken
						}
					}
					var observed []*listener.EventData
					capture := func(data *listener.EventData) { observed = append(observed, data) }
					switch observer {
					case "unrelated":
						m.eventManager.RegisterFuncWithConfig(listener.EventLogout, capture, listener.ListenerConfig{Async: false})
					case "disabled", "wildcard":
						m.eventManager.RegisterFuncWithConfig(listener.EventAll, capture, listener.ListenerConfig{Async: false})
						if observer == "disabled" {
							m.eventManager.DisableEvent(event)
						}
					case "specific":
						m.eventManager.RegisterFuncWithConfig(event, capture, listener.ListenerConfig{Async: false})
					case "filter":
						m.eventManager.AddFilter(func(data *listener.EventData) bool { capture(data); return false })
					case "statistics":
						m.eventManager.EnableStats(true)
					case "logger":
						m.eventManager = listener.NewManager(&managerLifecycleTestLogger{})
					}

					required := []string{"read", "write"}
					if !singleHas(ctx, id, "read") || !andHas(ctx, id, required) || !orHas(ctx, id, required) {
						t.Fatal("event admission changed successful Has checks")
					}
					if err := singleCheck(ctx, id, "read"); err != nil {
						t.Fatal(err)
					}
					if err := andCheck(ctx, id, required); err != nil {
						t.Fatal(err)
					}
					if err := orCheck(ctx, id, []string{"missing"}); !errors.Is(err, denied) {
						t.Fatalf("denial = %v, want %v", err, denied)
					}
					wantTasks := 6
					if observer == "none" || observer == "unrelated" || observer == "disabled" {
						wantTasks = 0
					}
					if pool.taskCount() != wantTasks {
						t.Fatalf("queued events = %d, want %d", pool.taskCount(), wantTasks)
					}
					required[0] = "mutated-after-check"
					pool.runAll()
					if observer == "statistics" && m.eventManager.GetStats().EventCounts[event] != 6 {
						t.Fatal("statistics-only events were dropped")
					}
					wantObserved := 0
					if observer == "specific" || observer == "wildcard" || observer == "filter" {
						wantObserved = 6
					}
					if len(observed) != wantObserved {
						t.Fatalf("observed = %d, want %d", len(observed), wantObserved)
					}
					for i, data := range observed {
						wantExtra := map[string]any{listener.ExtraKeyResult: i != 5}
						if i == 0 || i == 3 {
							wantExtra[singleKey] = "read"
						} else {
							wantExtra[listKey] = []string{"read", "write"}
							wantExtra[listener.ExtraKeyLogic] = listener.LogicAnd
							if i == 2 || i == 5 {
								wantExtra[listener.ExtraKeyLogic] = listener.LogicOr
							}
							if i == 5 {
								wantExtra[listKey] = []string{"missing"}
							}
						}
						wantToken, wantDevice, wantDeviceID := "", "", ""
						if byToken {
							wantToken, wantDevice, wantDeviceID = token, "web", "browser"
						}
						if data.Event != event || data.LoginID != loginID || data.AuthType != m.config.AuthType || data.Token != wantToken || data.Device != wantDevice || data.DeviceID != wantDeviceID || !reflect.DeepEqual(data.Extra, wantExtra) {
							t.Fatalf("event %d = %+v, want extra=%v", i, data, wantExtra)
						}
					}
				})
			}
		}
	}
}
