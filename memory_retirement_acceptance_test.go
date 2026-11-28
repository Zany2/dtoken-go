package dtoken

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryScopedRetirement checks credential removal, surviving sessions and stale tasks for each exit scope. TestMemoryScopedRetirement 验证各下线范围的凭据清理、存续会话及旧任务。
func TestMemoryScopedRetirement(t *testing.T) {
	for _, action := range []string{"logout", "kickout", "replace"} {
		for _, scope := range []string{"token", "terminal", "device", "account"} {
			t.Run(action+"/"+scope, func(t *testing.T) {
				ctx := context.Background()
				storage := memory.NewStorage()
				pool := &memoryAcceptancePool{}
				auth, err := NewBuilder().Storage(storage).SetPool(pool).IsPrintBanner(false).IsLog(false).
					IsShare(false).Timeout(300).RefreshTokenTimeout(900).ActiveTimeout(60).
					AutoRenew(true).RenewMaxRefresh(60).RenewInterval(30).BuildInstance()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { pool.runAll(); auth.Close() })
				cfg := auth.Config()
				ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
				keysByToken := make(map[string][]string)
				refreshes := make(map[string]string)
				targets := make(map[string]bool)
				for _, seed := range []struct{ token, account, device string }{
					{"phone-a", "account", "phone"}, {"phone-b", "account", "phone"},
					{"desktop", "account", "desktop"}, {"other", "other-account", "phone"},
				} {
					before := captureMemoryNamespace(t, storage, ns)
					pair, err := auth.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
						LoginID: seed.account, Token: seed.token, Device: seed.device, DeviceID: seed.token,
						Extra: map[string]any{"owner": seed.token},
					}})
					if err != nil {
						t.Fatal(err)
					}
					refreshes[seed.token] = pair.RefreshToken
					after := captureMemoryNamespace(t, storage, ns)
					for key := range after.values {
						if _, exists := before.values[key]; !exists && key != ns+"session:"+seed.account {
							keysByToken[seed.token] = append(keysByToken[seed.token], key)
						}
					}
					if len(keysByToken[seed.token]) != 7 {
						t.Fatalf("pair records = %v, want seven", keysByToken[seed.token])
					}
					targets[seed.token] = seed.account == "account" && (scope == "account" || scope == "device" && seed.device == "phone" || seed.token == "phone-a")
				}
				if err := auth.SetSessionValue(ctx, "account", "profile", "keep"); err != nil {
					t.Fatal(err)
				}
				if err := auth.AddPermissions(ctx, PermissionOptions{LoginID: "account", Permissions: []string{"read"}}); err != nil {
					t.Fatal(err)
				}
				var renewals int
				auth.EventManager().RegisterFunc(listener.EventRenew, func(*listener.EventData) { renewals++ })
				for token, target := range targets {
					if !target {
						continue
					}
					if err := storage.Expire(ctx, ns+"token:"+token, 30*time.Second); err != nil {
						t.Fatal(err)
					}
					if err := storage.Delete(ctx, ns+"renew:"+token); err != nil {
						t.Fatal(err)
					}
					if err := auth.CheckLogin(ctx, token); err != nil {
						t.Fatal(err)
					}
				}
				beforeExit := captureMemoryNamespace(t, storage, ns)
				opts := LogoutOptions{LoginID: "account"}
				switch scope {
				case "token":
					opts = LogoutOptions{Token: "phone-a"}
				case "terminal":
					opts.Device, opts.DeviceID = "phone", "phone-a"
				case "device":
					opts.Device = "phone"
				}
				operation, wantErr, marker := auth.Logout, derror.ErrInvalidToken, ""
				if action == "kickout" {
					operation, wantErr, marker = auth.Kickout, derror.ErrTokenKickout, string(TokenStateKickOut)
				} else if action == "replace" {
					operation, wantErr, marker = auth.Replace, derror.ErrTokenReplaced, string(TokenStateReplaced)
				}
				if err := operation(ctx, opts); err != nil {
					t.Fatal(err)
				}
				afterExit := captureMemoryNamespace(t, storage, ns)
				pool.runAll()
				assertMemoryNamespaceUnchanged(t, storage, ns, afterExit)
				if renewals != 0 {
					t.Fatal("retired tasks emitted renewal success")
				}
				var surviving []string
				for token, target := range targets {
					for _, key := range keysByToken[token] {
						value, err := storage.Get(ctx, key)
						if err != nil {
							t.Fatal(err)
						}
						if target {
							if key == ns+"token:"+token && marker != "" {
								if value != marker {
									t.Fatalf("retired marker = %v, want %s", value, marker)
								}
								assertMemoryLifetime(t, storage, key, beforeExit.ttls[key], beforeExit.at)
							} else if value != nil {
								t.Fatalf("retirement retained %s", key)
							}
						} else {
							if !reflect.DeepEqual(value, beforeExit.values[key]) {
								t.Fatalf("retirement changed unrelated credential %s", key)
							}
							assertMemoryLifetime(t, storage, key, beforeExit.ttls[key], beforeExit.at)
						}
					}
					if target {
						if err := auth.CheckLogin(ctx, token); !errors.Is(err, wantErr) {
							t.Fatalf("retired CheckLogin = %v, want %v", err, wantErr)
						}
						if _, err := auth.RefreshToken(ctx, refreshes[token]); !errors.Is(err, derror.ErrInvalidRefreshToken) {
							t.Fatalf("retired refresh = %v", err)
						}
					} else if token != "other" {
						surviving = append(surviving, token)
					}
				}
				otherSession := ns + "session:other-account"
				if value, err := storage.Get(ctx, otherSession); err != nil || !reflect.DeepEqual(value, beforeExit.values[otherSession]) {
					t.Fatalf("unrelated account Session changed: %v", err)
				}
				value, err := storage.Get(ctx, ns+"session:account")
				if err != nil {
					t.Fatal(err)
				}
				if len(surviving) == 0 {
					if value != nil {
						t.Fatal("account-wide retirement retained Session")
					}
				} else {
					var session contract.Session
					decodeMemoryJSON(t, value, &session)
					var actual []string
					for _, terminal := range session.TerminalInfos {
						actual = append(actual, terminal.Token)
					}
					slices.Sort(actual)
					slices.Sort(surviving)
					if !slices.Equal(actual, surviving) || session.Data["profile"] != "keep" || !slices.Equal(session.Permissions, []string{"read"}) {
						t.Fatalf("surviving Session = %+v", session)
					}
					assertMemoryLifetime(t, storage, ns+"session:account", beforeExit.ttls[ns+"session:account"], beforeExit.at)
				}
			})
		}
	}
}
