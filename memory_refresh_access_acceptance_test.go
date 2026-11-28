package dtoken

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/httpauth"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryRefreshAccessLifecycle checks rotation, stored policy, authorization and queued old work together. TestMemoryRefreshAccessLifecycle 联合验证轮换、持久化策略、授权与旧排队任务。
func TestMemoryRefreshAccessLifecycle(t *testing.T) {
	for _, expired := range []bool{false, true} {
		for _, active := range []time.Duration{-1, 30 * time.Second} {
			name := "live/" + active.String()
			if expired {
				name = "expired/" + active.String()
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				storage := memory.NewStorage()
				pool := &memoryAcceptancePool{}
				auth, err := NewBuilder().Storage(storage).SetPool(pool).IsPrintBanner(false).IsLog(false).
					IsShare(false).MaxLoginCount(2).Timeout(300).RefreshTokenTimeout(900).
					ActiveTimeout(60).DynamicActiveTimeout(true).AutoRenew(true).RenewMaxRefresh(60).RenewInterval(30).BuildInstance()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { pool.runAll(); auth.Close() })
				pair, err := auth.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
					LoginID: "account", Token: "old-access", Device: "phone", DeviceID: "one", Timeout: 2 * time.Minute, ActiveTimeout: active,
					Extra: map[string]any{"source": "phone"}, TerminalExtra: map[string]any{"label": "personal"},
				}, RefreshTimeout: 15 * time.Minute})
				if err != nil {
					t.Fatal(err)
				}
				cfg := auth.Config()
				ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
				original := captureMemoryNamespace(t, storage, ns)
				other, err := auth.Login(ctx, LoginOptions{LoginID: "account", Token: "desktop", Device: "desktop", DeviceID: "two"})
				if err != nil {
					t.Fatal(err)
				}
				if err := auth.AddPermissions(ctx, PermissionOptions{LoginID: "account", Permissions: []string{"read", "write"}}); err != nil {
					t.Fatal(err)
				}
				if err := auth.AddRoles(ctx, RoleOptions{LoginID: "account", Roles: []string{"member"}}); err != nil {
					t.Fatal(err)
				}
				if err := auth.SetSessionValue(ctx, "account", "profile", "keep"); err != nil {
					t.Fatal(err)
				}
				if err := storage.Expire(ctx, ns+"token:"+pair.AccessToken, 30*time.Second); err != nil {
					t.Fatal(err)
				}
				if err := storage.Delete(ctx, ns+"renew:"+pair.AccessToken); err != nil {
					t.Fatal(err)
				}
				if err := auth.CheckLogin(ctx, pair.AccessToken); err != nil {
					t.Fatal(err)
				}
				if pending, _, _ := pool.Stats(); pending != 1 {
					t.Fatalf("old maintenance tasks = %d, want one", pending)
				}
				if expired {
					// Keep the longer-lived refresh pair discoverable after access records expire. 访问记录过期后仍保留有效期更长的刷新凭据及反向索引。
					for key := range original.values {
						if key != ns+"session:account" && !strings.HasPrefix(key, ns+"refresh:") && storage.Exists(ctx, key) {
							if err := storage.Expire(ctx, key, 0); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				beforeRotation := captureMemoryNamespace(t, storage, ns)
				renewals := 0
				auth.EventManager().RegisterFunc(listener.EventRenew, func(*listener.EventData) { renewals++ })
				rotated, err := auth.RefreshToken(ctx, pair.RefreshToken)
				if err != nil || rotated == nil {
					t.Fatalf("RefreshToken = %+v, %v", rotated, err)
				}
				if rotated.AccessToken == pair.AccessToken || rotated.RefreshToken == pair.RefreshToken {
					t.Fatal("rotation reused credentials")
				}
				afterRotation := captureMemoryNamespace(t, storage, ns)
				for key, value := range beforeRotation.values {
					if _, oldCredential := original.values[key]; !oldCredential && key != ns+"session:account" {
						if !reflect.DeepEqual(afterRotation.values[key], value) {
							t.Fatalf("rotation changed unrelated desktop key %s", key)
						}
						assertMemoryLifetime(t, storage, key, beforeRotation.ttls[key], beforeRotation.at)
					}
				}
				pool.runAll()
				assertMemoryNamespaceUnchanged(t, storage, ns, afterRotation)
				if renewals != 0 {
					t.Fatal("old maintenance renewed the replacement login")
				}
				for key := range original.values {
					if key != ns+"session:account" && storage.Exists(ctx, key) {
						t.Fatalf("rotation retained old credential %s", key)
					}
				}
				var newKeys []string
				for key := range afterRotation.values {
					if _, exists := beforeRotation.values[key]; !exists {
						newKeys = append(newKeys, key)
						want := 2 * time.Minute
						if strings.HasPrefix(key, ns+"refresh:") {
							want = 15 * time.Minute
						} else if strings.HasPrefix(key, ns+"renew:") {
							want = 30 * time.Second
						}
						assertMemoryLifetime(t, storage, key, want, beforeRotation.at)
					}
				}
				if len(newKeys) != 7 {
					t.Fatalf("new pair records = %v, want seven", newKeys)
				}
				if _, err := auth.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
					t.Fatalf("replay = %v", err)
				}
				if err := auth.AddPermissionsByToken(ctx, pair.AccessToken, []string{"forbidden"}); !errors.Is(err, derror.ErrInvalidToken) {
					t.Fatalf("old credential mutation = %v", err)
				}
				assertMemoryNamespaceUnchanged(t, storage, ns, afterRotation)
				info, err := auth.GetTokenInfo(ctx, rotated.AccessToken)
				wantActive := int64(active / time.Second)
				if active < 0 {
					wantActive = -1
				}
				if err != nil || info == nil || info.Timeout != 120 || info.ActiveTimeout != wantActive || info.Extra["source"] != "phone" {
					t.Fatalf("rotated policy = %+v, %v", info, err)
				}
				value, err := storage.Get(ctx, ns+"session:account")
				if err != nil {
					t.Fatal(err)
				}
				var session contract.Session
				decodeMemoryJSON(t, value, &session)
				if len(session.TerminalInfos) != 2 || session.Data["profile"] != "keep" || !slices.Equal(session.Roles, []string{"member"}) || !slices.Equal(session.Permissions, []string{"read", "write"}) {
					t.Fatalf("rotated Session = %+v", session)
				}
				found := false
				for _, terminal := range session.TerminalInfos {
					if terminal.Token == rotated.AccessToken {
						found = terminal.Device == "phone" && terminal.DeviceID == "one" && terminal.Extra["label"] == "personal"
					}
				}
				if !found {
					t.Fatal("rotation lost terminal metadata")
				}
				assertMemoryLifetime(t, storage, ns+"session:account", beforeRotation.ttls[ns+"session:account"], beforeRotation.at)
				if err := auth.CheckPermissionByToken(ctx, rotated.AccessToken, "write"); err != nil {
					t.Fatal(err)
				}
				if err := auth.RemovePermissionsByToken(ctx, rotated.AccessToken, []string{"write"}); err != nil {
					t.Fatal(err)
				}
				if err := auth.RemoveRolesByToken(ctx, other, []string{"member"}); err != nil {
					t.Fatal(err)
				}
				for _, token := range []string{other, rotated.AccessToken} {
					if !errors.Is(auth.CheckPermissionByToken(ctx, token, "write"), derror.ErrPermissionDenied) || !errors.Is(auth.CheckRoleByToken(ctx, token, "member"), derror.ErrRoleDenied) || auth.CheckPermissionByToken(ctx, token, "read") != nil {
						t.Fatal("permission or role mutation did not propagate across terminals")
					}
				}
				pool.runAll()
				value, err = storage.Get(ctx, ns+"session:account")
				if err != nil {
					t.Fatal(err)
				}
				var updated contract.Session
				decodeMemoryJSON(t, value, &updated)
				if !slices.Equal(updated.Permissions, []string{"read"}) || len(updated.Roles) != 0 {
					t.Fatalf("grant removals were not persisted: %+v", updated)
				}
				if err := auth.RevokeRefreshToken(ctx, rotated.RefreshToken); err != nil {
					t.Fatal(err)
				}
				for _, key := range newKeys {
					if storage.Exists(ctx, key) {
						t.Fatalf("revoke retained %s", key)
					}
				}
				if auth.IsLogin(ctx, rotated.AccessToken) || auth.CheckPermissionByToken(ctx, other, "read") != nil {
					t.Fatal("revoke did not isolate the target terminal")
				}
			})
		}
	}
}

// TestMemoryRestrictionRefreshLifecycle verifies temporary device restrictions and permanent credential retirement on account disable. TestMemoryRestrictionRefreshLifecycle 验证临时设备限制及账号封禁后的凭据永久失效。
func TestMemoryRestrictionRefreshLifecycle(t *testing.T) {
	for _, scope := range []string{"account", "device", "terminal"} {
		t.Run(scope, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			auth, err := NewBuilder().Storage(storage).IsPrintBanner(false).IsLog(false).IsShare(false).
				AutoRenew(false).ActiveTimeout(-1).Timeout(300).RefreshTokenTimeout(900).BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(auth.Close)
			pair, err := auth.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{LoginID: "account", Device: "phone", DeviceID: "one"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := auth.AddPermissions(ctx, PermissionOptions{LoginID: "account", Permissions: []string{"read"}}); err != nil {
				t.Fatal(err)
			}
			if err := auth.AddRoles(ctx, RoleOptions{LoginID: "account", Roles: []string{"member"}}); err != nil {
				t.Fatal(err)
			}
			check := httpauth.Request{TokenValue: pair.AccessToken, CheckLogin: true, CheckDisable: true, Permissions: []string{"read"}, Roles: []string{"member"}}
			if _, err := httpauth.Check(ctx, auth.Manager(), check); err != nil {
				t.Fatal(err)
			}
			untie := func() error { return auth.Untie(ctx, "account") }
			wantLoginError := derror.ErrAccountDisabled
			switch scope {
			case "account":
				err = auth.Disable(ctx, DisableOptions{LoginID: "account", Duration: time.Minute})
			case "device":
				err = auth.DisableDevice(ctx, DeviceDisableOptions{LoginID: "account", Device: "phone", Duration: time.Minute})
				untie = func() error { return auth.UntieDevice(ctx, "account", "phone") }
				wantLoginError = derror.ErrDeviceDisabled
			case "terminal":
				err = auth.DisableDeviceAndDeviceID(ctx, "account", "phone", "one", time.Minute)
				untie = func() error { return auth.UntieDeviceAndDeviceID(ctx, "account", "phone", "one") }
				wantLoginError = derror.ErrDeviceDisabled
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg := auth.Config()
			ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			before := captureMemoryNamespace(t, storage, ns)
			if _, err := auth.Login(ctx, LoginOptions{LoginID: "account", Device: "phone", DeviceID: "one"}); !errors.Is(err, wantLoginError) {
				t.Fatalf("restricted login = %v", err)
			}
			wantRefreshError := wantLoginError
			if scope == "account" {
				wantRefreshError = derror.ErrInvalidRefreshToken
			}
			if _, err := auth.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, wantRefreshError) {
				t.Fatalf("restricted refresh = %v, want %v", err, wantRefreshError)
			}
			if _, err := httpauth.Check(ctx, auth.Manager(), check); err == nil || scope != "account" && !errors.Is(err, derror.ErrDeviceDisabled) {
				t.Fatalf("combined restricted access = %v", err)
			}
			assertMemoryNamespaceUnchanged(t, storage, ns, before)
			if scope != "account" && !auth.IsLogin(ctx, pair.AccessToken) {
				t.Fatal("temporary device restriction changed login-only validity")
			}
			if err := untie(); err != nil {
				t.Fatal(err)
			}
			if scope == "account" {
				if auth.IsLogin(ctx, pair.AccessToken) || storage.Exists(ctx, ns+"session:account") {
					t.Fatal("untie revived retired account state")
				}
				fresh, err := auth.LoginID(ctx, "account")
				if err != nil || auth.HasPermissionByToken(ctx, fresh, "read") || auth.HasRoleByToken(ctx, fresh, "member") {
					t.Fatalf("fresh account inherited retired grants: %v", err)
				}
			} else {
				rotated, err := auth.RefreshToken(ctx, pair.RefreshToken)
				if err != nil || rotated == nil {
					t.Fatalf("untied refresh = %+v, %v", rotated, err)
				}
				check.TokenValue = rotated.AccessToken
				if result, err := httpauth.Check(ctx, auth.Manager(), check); err != nil || result == nil || result.LoginID != "account" {
					t.Fatalf("restored access = %+v, %v", result, err)
				}
				value, err := storage.Get(ctx, ns+"session:account")
				if err != nil {
					t.Fatalf("lost restored Session: %v", err)
				}
				var session contract.Session
				decodeMemoryJSON(t, value, &session)
				if len(session.TerminalInfos) != 1 || session.TerminalInfos[0].Token != rotated.AccessToken || !slices.Equal(session.Permissions, []string{"read"}) || !slices.Equal(session.Roles, []string{"member"}) {
					t.Fatalf("restored Session = %+v", session)
				}
			}
		})
	}
}
