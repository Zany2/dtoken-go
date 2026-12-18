package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineIntrospectionFailurePreservesState checks complete introspection never renews or hides dependency failures. TestEngineIntrospectionFailurePreservesState 检查完整自省不续期且不掩盖依赖故障。
func TestEngineIntrospectionFailurePreservesState(t *testing.T) {
	ctx := context.Background()
	for _, failure := range []string{"none", "mapping", "detail", "session", "extra", "account ban", "device ban", "device ID ban", "activity", "TTL", "permissions", "roles"} {
		t.Run(failure, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) {
				cfg.Timeout, cfg.ActiveTimeout, cfg.RenewMaxRefresh = 120, 60, 120
				cfg.AutoRenew = true
			})
			base := memory.NewStorage()
			mgr.storage = base
			token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "account", Device: "web", DeviceID: "0", Extra: map[string]any{"tenant": "original"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := mgr.AddPermissions(ctx, "account", []string{"read"}); err != nil {
				t.Fatal(err)
			}
			if err := mgr.AddRoles(ctx, "account", []string{"reader"}); err != nil {
				t.Fatal(err)
			}
			record, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			if err := base.Set(ctx, mgr.getActiveKey(token), time.Now().Add(-10*time.Second).Unix(), 120*time.Second); err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			pool := &managerQueuedMaintenancePool{}
			mgr.pool = pool
			t.Cleanup(pool.runAll)
			events := registerTerminalLifecycleEvents(mgr)
			var calls []string
			providerErr := errors.New("audit introspection provider failure")
			resolve := func(kind string, subject AccessSubject) ([]string, error) {
				calls = append(calls, kind)
				if subject != (AccessSubject{AuthType: mgr.config.AuthType, LoginID: "account", Device: "web", DeviceID: "0", Token: token}) {
					t.Errorf("provider subject = %+v", subject)
				}
				if failure == kind {
					return []string{"allowed"}, providerErr
				}
				return nil, nil
			}
			mgr.accessProvider = AccessProviderFunc{
				PermissionFunc: func(_ context.Context, subject AccessSubject) ([]string, error) {
					return resolve("permissions", subject)
				},
				RoleFunc: func(_ context.Context, subject AccessSubject) ([]string, error) { return resolve("roles", subject) },
			}
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int), sessionKey: mgr.getSessionKey("account")}
			storage.failGetKey = map[string]string{
				"mapping": mgr.getTokenKey(token), "detail": mgr.getTokenDetailKey(record.AccessID),
				"session": mgr.getSessionKey("account"), "extra": mgr.getTokenExtraKey(record.AccessID),
				"account ban": mgr.getDisableKey("account"), "device ban": mgr.getDisableDeviceKey("account", "web"),
				"device ID ban": mgr.getDisableDeviceAndDeviceIDKey("account", "web", "0"), "activity": mgr.getActiveKey(token),
			}[failure]
			storage.failTTL = failure == "TTL"
			mgr.storage = storage
			result, err := mgr.IntrospectToken(ctx, token)
			var wantCalls []string
			switch failure {
			case "none":
				wantCalls = []string{"permissions", "roles"}
				if err != nil || result == nil || !result.Active || result.LoginID != "account" || result.Timeout != 120 || result.ActiveTimeout != 60 || result.ExpiresIn < 118 || result.ExpiresIn > 120 || result.Extra["tenant"] != "original" || !reflect.DeepEqual(result.Permissions, []string{"read"}) || !reflect.DeepEqual(result.Roles, []string{"reader"}) {
					t.Fatalf("introspection = %+v, %v", result, err)
				}
			case "permissions", "roles":
				wantCalls = []string{"permissions"}
				if failure == "roles" {
					wantCalls = append(wantCalls, "roles")
				}
				if result != nil || !errors.Is(err, providerErr) {
					t.Fatalf("provider failure = %+v, %v", result, err)
				}
			default:
				if result != nil || !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("storage failure = %+v, %v", result, err)
				}
			}
			if !reflect.DeepEqual(calls, wantCalls) || pool.taskCount() != 0 || len(events()) != 0 || len(storage.deletes) != 0 || storage.sessionWrites != 0 {
				t.Fatalf("calls=%v, tasks=%d, events=%d, deletes=%v, writes=%d", calls, pool.taskCount(), len(events()), storage.deletes, storage.sessionWrites)
			}
			if len(calls) > 0 && storage.gets[mgr.getSessionKey("account")] != 1 {
				t.Fatal("provider fallback reloaded an already available Session")
			}
			wantPrimary := 1
			if failure == "none" {
				wantPrimary++
			}
			if storage.gets[mgr.getTokenKey(token)] != wantPrimary || storage.gets[mgr.getTokenDetailKey(record.AccessID)] > 1 ||
				storage.gets[mgr.getTokenExtraKey(record.AccessID)] > 1 || storage.gets[mgr.getActiveKey(token)] > 1 {
				t.Fatalf("unexpected introspection reads: %v", storage.gets)
			}
			storage.failGetKey, storage.failTTL = "", false
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}

// TestEngineSessionIdentityReadBoundary checks stored identity against the key without rewriting data. TestEngineSessionIdentityReadBoundary 检查会话身份与键一致且不回写数据。
func TestEngineSessionIdentityReadBoundary(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"missing namespace", "current namespace", "foreign namespace", "foreign account", "unsupported type"} {
		t.Run(state, func(t *testing.T) {
			mgr := newTestManager(t, nil)
			base := memory.NewStorage()
			mgr.storage = base
			if _, err := mgr.Login(ctx, "account"); err != nil {
				t.Fatal(err)
			}
			sess, err := mgr.getSession(ctx, "account")
			if err != nil {
				t.Fatal(err)
			}
			sess.Data = map[string]any{"theme": "dark"}
			var wantErr error
			switch state {
			case "missing namespace":
				sess.AuthType, wantErr = "", derror.ErrInvalidToken
			case "foreign namespace":
				sess.AuthType, wantErr = "foreign:", derror.ErrInvalidToken
			case "foreign account":
				sess.LoginID, wantErr = "payload-account", derror.ErrInvalidToken
			case "unsupported type":
				wantErr = derror.ErrTypeConvert
			}
			var value any
			value, err = mgr.serializer.Encode(sess)
			if err != nil {
				t.Fatal(err)
			}
			if state == "unsupported type" {
				value = true
			}
			key := mgr.getSessionKey("account")
			if err := base.Set(ctx, key, value, time.Hour); err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, []string{key})
			events := registerTerminalLifecycleEvents(mgr)
			got, err := mgr.GetSession(ctx, "account")
			if !errors.Is(err, wantErr) {
				t.Fatalf("GetSession error=%v, want %v", err, wantErr)
			}
			if wantErr != nil {
				if got != nil {
					t.Fatal("invalid stored session returned data")
				}
			} else if got == nil || got.LoginID != "account" || got.AuthType != mgr.config.AuthType || got.Data["theme"] != "dark" || !reflect.DeepEqual(got.TerminalInfos, sess.TerminalInfos) {
				t.Fatalf("resolved session=%+v", got)
			}
			if len(events()) != 0 {
				t.Fatal("session read emitted events")
			}
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}

// TestEngineInactiveCleanupChecksRefreshOwnership checks cleanup cannot consume unverified refresh state. TestEngineInactiveCleanupChecksRefreshOwnership 检查清理不能消费未核实归属的刷新状态。
func TestEngineInactiveCleanupChecksRefreshOwnership(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"retirement eligibility", "prune"} {
		for _, state := range []string{"reverse read failure", "refresh read failure", "reverse wrong type", "refresh corrupt", "refresh missing", "foreign account", "foreign token"} {
			t.Run(operation+"/"+state, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				base := memory.NewStorage()
				mgr.storage = base
				pair, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0")
				if err != nil {
					t.Fatal(err)
				}
				sess, err := mgr.getSession(ctx, "account")
				if err != nil {
					t.Fatal(err)
				}
				original := append([]TerminalInfo(nil), sess.TerminalInfos...)
				reverse, refresh := mgr.getTokenRefreshKey(pair.AccessToken), mgr.getRefreshTokenKey(pair.RefreshToken)
				if err := base.Set(ctx, mgr.getTokenKey(pair.AccessToken), string(TokenStateKickOut), time.Hour); err != nil {
					t.Fatal(err)
				}
				var wantErr error
				switch state {
				case "reverse read failure", "refresh read failure":
					wantErr = derror.ErrStorageUnavailable
				case "reverse wrong type":
					wantErr, err = derror.ErrTypeConvert, base.Set(ctx, reverse, true, time.Hour)
				case "refresh corrupt":
					wantErr, err = derror.ErrSerializeFailed, base.Set(ctx, refresh, "{", time.Hour)
				case "refresh missing":
					err = base.Delete(ctx, refresh)
				default:
					info, getErr := mgr.getRefreshTokenInfo(ctx, pair.RefreshToken)
					if getErr != nil {
						t.Fatal(getErr)
					}
					if state == "foreign account" {
						info.LoginID = "other"
					} else {
						info.AccessToken = "other"
					}
					err = mgr.saveToStorage(ctx, refresh, info)
				}
				if err != nil {
					t.Fatal(err)
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int), sessionKey: mgr.getSessionKey("account")}
				if state == "reverse read failure" {
					storage.failGetKey = reverse
				} else if state == "refresh read failure" {
					storage.failGetKey = refresh
				}
				mgr.storage = storage
				events := registerTerminalLifecycleEvents(mgr)
				unlock := mgr.lockLoginWrite("account")
				if operation == "retirement eligibility" {
					var record *tokenRecord
					var allowed bool
					record, allowed, err = mgr.loadTerminalCleanupRecord(ctx, "account", original[0])
					if record != nil || allowed {
						t.Error("unverified refresh owner allowed credential cleanup")
					}
				} else {
					var empty bool
					var timedOut []TerminalInfo
					empty, timedOut, err = mgr.pruneExpiredTerminals(ctx, sess, nil)
					if empty != (wantErr == nil) || len(timedOut) != 0 {
						t.Errorf("prune empty=%v, timedOut=%v", empty, timedOut)
					}
				}
				unlock()
				if !errors.Is(err, wantErr) {
					t.Fatalf("cleanup error=%v, want %v", err, wantErr)
				}
				if operation == "prune" && wantErr == nil {
					if len(sess.TerminalInfos) != 0 {
						t.Fatal("inactive terminal was not detached from local candidate")
					}
				} else if !reflect.DeepEqual(sess.TerminalInfos, original) {
					t.Fatal("failed or read-only cleanup changed terminal candidate")
				}
				if len(storage.deletes) != 0 || storage.sessionWrites != 0 || len(events()) != 0 {
					t.Fatal("unverified cleanup changed storage or published an event")
				}
				storage.failGetKey = ""
				assertSessionAuditUnchanged(t, mgr, before, at)
			})
		}
	}
}

// TestEngineTimeoutSessionPersistenceFailure checks the sequential boundary after credential retirement. TestEngineTimeoutSessionPersistenceFailure 检查凭据下线后的 Session 持久化故障边界。
func TestEngineTimeoutSessionPersistenceFailure(t *testing.T) {
	ctx := context.Background()
	for _, layout := range []string{"last terminal", "other terminal"} {
		t.Run(layout, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
			base := memory.NewStorage()
			mgr.storage = base
			pair, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0")
			if err != nil {
				t.Fatal(err)
			}
			if layout == "other terminal" {
				if _, err := mgr.Login(ctx, "account", "mobile", "1"); err != nil {
					t.Fatal(err)
				}
			}
			record, err := mgr.getTokenRecord(ctx, pair.AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			if err := base.Set(ctx, mgr.getActiveKey(pair.AccessToken), time.Now().Add(-2*time.Minute).Unix(), time.Hour); err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
			if layout == "last terminal" {
				storage.failDeleteKey = mgr.getSessionKey("account")
			} else {
				storage.failSetKey = mgr.getSessionKey("account")
			}
			mgr.storage = storage
			events := registerTerminalLifecycleEvents(mgr)
			result, err := mgr.IntrospectToken(ctx, pair.AccessToken)
			if result != nil || !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
				t.Fatalf("incomplete timeout = %+v, %v, events=%v", result, err, events())
			}
			value, err := base.Get(ctx, mgr.getTokenKey(pair.AccessToken))
			if err != nil || value != string(TokenStateActiveTimeout) {
				t.Fatalf("retired mapping=%v, %v", value, err)
			}
			delete(before.values, mgr.getTokenKey(pair.AccessToken))
			for _, key := range []string{mgr.getTokenDetailKey(record.AccessID), mgr.getActiveKey(pair.AccessToken), mgr.getRenewKey(pair.AccessToken), mgr.getTokenRefreshKey(pair.AccessToken), mgr.getRefreshTokenKey(pair.RefreshToken)} {
				if base.Exists(ctx, key) {
					t.Errorf("retired credential retained %s", key)
				}
				delete(before.values, key)
				delete(before.ttls, key)
			}
			storage.failDeleteKey, storage.failSetKey = "", ""
			assertSessionAuditUnchanged(t, mgr, before, at)
			result, err = mgr.IntrospectToken(ctx, pair.AccessToken)
			if err != nil || result == nil || result.Active || result.Error != derror.ErrActiveTimeout.Error() || len(events()) != 0 {
				t.Fatalf("retired introspection=%+v, %v", result, err)
			}
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}
