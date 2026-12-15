package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineRefreshLockedReadFailurePreservesPair checks errors in the account lookup and locked snapshot. TestEngineRefreshLockedReadFailurePreservesPair 检查定位账号及锁内快照读取错误不会消费令牌对。
func TestEngineRefreshLockedReadFailurePreservesPair(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"rotate", "revoke"} {
		for _, mode := range []string{"basic", "atomic"} {
			for _, failedRead := range []int{1, 2} {
				// Atomic revocation consumes the checked record without a second ordinary read. 原子撤销直接消费核对后的记录，不执行第二次普通读取。
				if operation == "revoke" && mode == "atomic" && failedRead == 2 {
					continue
				}
				name := operation + "/" + mode + "/initial"
				if failedRead == 2 {
					name = operation + "/" + mode + "/locked"
				}
				t.Run(name, func(t *testing.T) {
					mgr := newTestManager(t, nil)
					base := memory.NewStorage()
					mgr.storage = base
					pair, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0")
					if err != nil {
						t.Fatal(err)
					}
					keys, err := base.Keys(ctx, "*")
					if err != nil {
						t.Fatal(err)
					}
					at := time.Now()
					before := captureTerminalLifecycle(t, mgr, ctx, keys)
					storage, _ := instrumentRefreshOperation(mgr, pair, mode)
					storage.afterRefreshRead = func(count int) error {
						if count == failedRead {
							return errors.New("injected refresh snapshot failure")
						}
						return nil
					}
					events := registerTerminalLifecycleEvents(mgr)
					if operation == "rotate" {
						var result *RefreshTokenPair
						result, err = mgr.RefreshToken(ctx, pair.RefreshToken)
						if result != nil {
							t.Fatal("failed rotation returned a pair")
						}
					} else {
						err = mgr.RevokeRefreshToken(ctx, pair.RefreshToken)
					}
					if !errors.Is(err, derror.ErrStorageUnavailable) || storage.consumes != 0 || storage.refreshGets != failedRead || len(events()) != 0 {
						t.Fatalf("refresh operation = %v; consumes=%d, reads=%d, events=%d", err, storage.consumes, storage.refreshGets, len(events()))
					}
					storage.afterRefreshRead = nil
					assertSessionAuditUnchanged(t, mgr, before, at)
					gotKeys, err := base.Keys(ctx, "*")
					if err != nil || len(gotKeys) != len(keys) {
						t.Fatalf("keys=%v, error=%v", gotKeys, err)
					}
				})
			}
		}
	}
}

// TestEngineRefreshLockedSnapshotRejectsChangedOwner checks identity after an external storage replacement. TestEngineRefreshLockedSnapshotRejectsChangedOwner 检查外部替换存储后锁内复核拒绝变化的账号身份。
func TestEngineRefreshLockedSnapshotRejectsChangedOwner(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"rotate", "revoke"} {
		for _, mode := range []string{"basic", "atomic"} {
			if operation == "revoke" && mode == "atomic" {
				continue
			}
			t.Run(operation+"/"+mode, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				base := memory.NewStorage()
				mgr.storage = base
				pair, err := mgr.LoginWithRefreshToken(ctx, "account")
				if err != nil {
					t.Fatal(err)
				}
				record, err := mgr.getRefreshTokenInfo(ctx, pair.RefreshToken)
				if err != nil {
					t.Fatal(err)
				}
				record.LoginID = "different-account"
				encoded, err := mgr.serializer.Encode(record)
				if err != nil {
					t.Fatal(err)
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				before.values[mgr.getRefreshTokenKey(pair.RefreshToken)] = encoded
				storage, _ := instrumentRefreshOperation(mgr, pair, mode)
				storage.afterRefreshRead = func(count int) error {
					if count == 1 {
						ttl, err := base.TTL(ctx, storage.refreshKey)
						if err != nil {
							return err
						}
						if ttl == adapter.TTLNoExpire {
							ttl = 0
						}
						return base.Set(ctx, storage.refreshKey, encoded, ttl)
					}
					return nil
				}
				events := registerTerminalLifecycleEvents(mgr)
				if operation == "rotate" {
					var result *RefreshTokenPair
					result, err = mgr.RefreshToken(ctx, pair.RefreshToken)
					if result != nil {
						t.Fatal("changed owner returned new credentials")
					}
				} else {
					err = mgr.RevokeRefreshToken(ctx, pair.RefreshToken)
				}
				if !errors.Is(err, derror.ErrInvalidRefreshToken) || storage.refreshGets != 2 || storage.consumes != 0 || len(events()) != 0 {
					t.Fatalf("changed owner = %v; reads=%d, consumes=%d, events=%d", err, storage.refreshGets, storage.consumes, len(events()))
				}
				storage.afterRefreshRead = nil
				assertSessionAuditUnchanged(t, mgr, before, at)
			})
		}
	}
}

// TestRefreshLockedSnapshotChecksIssuance checks changes within the same account before consumption. TestRefreshLockedSnapshotChecksIssuance 校验消费前同一账号内的签发记录变化。
func TestRefreshLockedSnapshotChecksIssuance(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"rotate", "revoke"} {
		for _, field := range []string{"identity", "terminal data", "lifetime"} {
			t.Run(operation+"/"+field, func(t *testing.T) {
				m := newTestManager(t, nil)
				pair, err := m.LoginWithRefreshToken(ctx, "same-owner")
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getRefreshTokenInfo(ctx, pair.RefreshToken)
				if err != nil {
					t.Fatal(err)
				}
				switch field {
				case "identity":
					record.AccessID += "-new"
				case "terminal data":
					record.TerminalExtra = map[string]any{"client": "changed"}
				case "lifetime":
					record.ExpiresIn++
				}
				storage, codec := instrumentRefreshOperation(m, pair, "basic")
				storage.afterRefreshRead = func(count int) error {
					if count == 1 {
						return m.saveToStorage(ctx, storage.refreshKey, *record, time.Minute)
					}
					return nil
				}
				if operation == "rotate" {
					_, err = m.RefreshToken(ctx, pair.RefreshToken)
				} else {
					err = m.RevokeRefreshToken(ctx, pair.RefreshToken)
				}
				if !errors.Is(err, derror.ErrInvalidRefreshToken) || storage.consumes != 0 || codec.refreshDecodes != 1 || !m.storage.Exists(ctx, storage.refreshKey) {
					t.Fatalf("changed binding error=%v consumes=%d decodes=%d", err, storage.consumes, codec.refreshDecodes)
				}
			})
		}
	}
}

// TestEngineRefreshReverseFailureAfterConsumption records the sequential boundary without requiring rollback. TestEngineRefreshReverseFailureAfterConsumption 验证消费后的顺序操作边界，不要求回滚。
func TestEngineRefreshReverseFailureAfterConsumption(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"rotate", "revoke"} {
		for _, mode := range []string{"basic", "atomic"} {
			for _, failure := range []string{"read", "delete"} {
				t.Run(operation+"/"+mode+"/"+failure, func(t *testing.T) {
					mgr := newTestManager(t, func(cfg *config.Config) { cfg.Timeout, cfg.ActiveTimeout, cfg.RenewInterval = 600, 60, 30 })
					base := memory.NewStorage()
					mgr.storage = base
					pair, err := mgr.LoginWithRefreshToken(ctx, "account")
					if err != nil {
						t.Fatal(err)
					}
					if _, err := mgr.LoginWithRefreshToken(ctx, "unrelated"); err != nil {
						t.Fatal(err)
					}
					keys, err := base.Keys(ctx, "*")
					if err != nil {
						t.Fatal(err)
					}
					at := time.Now()
					before := captureTerminalLifecycle(t, mgr, ctx, keys)
					refreshKey := mgr.getRefreshTokenKey(pair.RefreshToken)
					delete(before.values, refreshKey)
					delete(before.ttls, refreshKey)
					storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
					if failure == "read" {
						storage.failGetKey = mgr.getTokenRefreshKey(pair.AccessToken)
					} else {
						storage.failDeleteKey = mgr.getTokenRefreshKey(pair.AccessToken)
					}
					mgr.storage = storage
					if mode == "atomic" {
						mgr.storage = struct {
							*retirementCostStorage
							adapter.AtomicStorage
						}{storage, base}
					}
					events := registerTerminalLifecycleEvents(mgr)
					if operation == "rotate" {
						var result *RefreshTokenPair
						result, err = mgr.RefreshToken(ctx, pair.RefreshToken)
						if result != nil {
							t.Fatal("failed rotation returned credentials")
						}
					} else {
						err = mgr.RevokeRefreshToken(ctx, pair.RefreshToken)
					}
					if !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 || base.Exists(ctx, refreshKey) {
						t.Fatalf("post-consumption error=%v, events=%d, refreshExists=%v", err, len(events()), base.Exists(ctx, refreshKey))
					}
					storage.failGetKey, storage.failDeleteKey = "", ""
					assertSessionAuditUnchanged(t, mgr, before, at)
					gotKeys, err := base.Keys(ctx, "*")
					if err != nil || len(gotKeys) != len(keys)-1 {
						t.Fatalf("key count=%d, want %d: %v", len(gotKeys), len(keys)-1, err)
					}
					// Consumed refresh credentials remain unusable; explicit access logout can finish cleanup. 已消费刷新凭据不能再使用；显式注销访问凭据可完成清理。
					if result, err := mgr.RefreshToken(ctx, pair.RefreshToken); result != nil || !errors.Is(err, derror.ErrInvalidRefreshToken) {
						t.Fatalf("consumed refresh reused: %+v, %v", result, err)
					}
					if err := mgr.Logout(ctx, pair.AccessToken); err != nil {
						t.Fatal(err)
					}
					if base.Exists(ctx, mgr.getTokenKey(pair.AccessToken)) || base.Exists(ctx, mgr.getTokenRefreshKey(pair.AccessToken)) || base.Exists(ctx, mgr.getSessionKey(pair.LoginID)) {
						t.Fatal("explicit logout retained target credentials")
					}
				})
			}
		}
	}
}

// TestEngineCredentialTTLReadFailurePreservesStorage checks raw TTL query errors without authentication side effects. TestEngineCredentialTTLReadFailurePreservesStorage 检查原始 TTL 查询失败不会引入鉴权副作用。
func TestEngineCredentialTTLReadFailurePreservesStorage(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"access", "refresh"} {
		t.Run(kind, func(t *testing.T) {
			mgr := newTestManager(t, nil)
			base := memory.NewStorage()
			mgr.storage = base
			pair, err := mgr.LoginWithRefreshToken(ctx, "account")
			if err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int), failTTL: true}
			mgr.storage = storage
			events := registerTerminalLifecycleEvents(mgr)
			var ttl int64
			if kind == "access" {
				ttl, err = mgr.GetTokenTTL(ctx, pair.AccessToken)
			} else {
				ttl, err = mgr.GetRefreshTokenTTL(ctx, pair.RefreshToken)
			}
			if ttl != 0 || !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 || len(storage.gets) != 0 {
				t.Fatalf("TTL=%d, error=%v, events=%d, gets=%v", ttl, err, len(events()), storage.gets)
			}
			storage.failTTL = false
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}
