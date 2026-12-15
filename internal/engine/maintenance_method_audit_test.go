package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// maintenanceAuditStorage adds a targeted expiration failure to the existing basic-storage fault adapter. maintenanceAuditStorage 在已有基础存储故障适配器上增加指定键的过期操作失败。
type maintenanceAuditStorage struct {
	*retirementCostStorage
	failExpireKey  string
	expireFailures int
}

func (s *maintenanceAuditStorage) Expire(ctx context.Context, key string, ttl time.Duration) error {
	if key == s.failExpireKey {
		s.expireFailures++
		return errors.New("injected expiration failure")
	}
	return s.Storage.Expire(ctx, key, ttl)
}

// TestEngineRenewalWorkerFailureAllowsRetry checks failure isolation, accepted activity and a later successful worker. TestEngineRenewalWorkerFailureAllowsRetry 检查任务失败隔离、已接受活跃时间及后续任务成功执行。
func TestEngineRenewalWorkerFailureAllowsRetry(t *testing.T) {
	ctx := context.Background()
	for _, entry := range []string{"automatic", "forced"} {
		for _, failure := range []string{"detail read", "primary expiry", "detail expiry", "extra expiry", "session expiry", "renew marker"} {
			t.Run(entry+"/"+failure, func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) {
					cfg.Timeout, cfg.ActiveTimeout, cfg.RenewInterval = 600, 60, 30
					cfg.AutoRenew, cfg.RenewMaxRefresh, cfg.IsShare = true, 600, false
				})
				base := memory.NewStorage()
				mgr.storage = base
				token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "account", Extra: map[string]any{"tenant": "kept"}})
				if err != nil {
					t.Fatal(err)
				}
				record, err := mgr.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				keys := []string{mgr.getTokenKey(token), mgr.getTokenDetailKey(record.AccessID), mgr.getTokenExtraKey(record.AccessID), mgr.getSessionKey("account")}
				for _, key := range keys {
					if err := base.Expire(ctx, key, time.Minute); err != nil {
						t.Fatal(err)
					}
				}
				old := time.Now().Add(-10 * time.Second).Unix()
				if err := base.Set(ctx, mgr.getActiveKey(token), old, time.Minute); err != nil {
					t.Fatal(err)
				}
				if err := base.Delete(ctx, mgr.getRenewKey(token)); err != nil {
					t.Fatal(err)
				}
				pool := &managerQueuedMaintenancePool{}
				mgr.pool = pool
				t.Cleanup(pool.runAll)
				storage := &maintenanceAuditStorage{retirementCostStorage: &retirementCostStorage{Storage: base, gets: make(map[string]int)}}
				mgr.storage = storage
				events := registerTerminalLifecycleEvents(mgr)
				submit := func() error {
					if entry == "forced" {
						return mgr.LoginByToken(ctx, token)
					}
					return mgr.CheckLogin(ctx, token)
				}
				requestedAt := time.Now().Unix()
				if err := submit(); err != nil || pool.taskCount() != 1 {
					t.Fatalf("submit = %v, tasks=%d", err, pool.taskCount())
				}
				// Inject only after admission so the worker, not the request, encounters the fault. 准入后再注入故障，确保失败发生在工作任务中。
				switch failure {
				case "detail read":
					storage.failGetKey = keys[1]
				case "primary expiry":
					storage.failExpireKey = keys[0]
				case "detail expiry":
					storage.failExpireKey = keys[1]
				case "extra expiry":
					storage.failExpireKey = keys[2]
				case "session expiry":
					storage.failExpireKey = keys[3]
				case "renew marker":
					storage.failSetKey = mgr.getRenewKey(token)
				}
				pool.runAll()
				if len(events()) != 0 || len(mgr.maintenance) != 0 {
					t.Fatalf("failed worker: events=%d, reservations=%d", len(events()), len(mgr.maintenance))
				}
				if storage.failExpireKey != "" && storage.expireFailures != 1 {
					t.Fatalf("expiration faults=%d", storage.expireFailures)
				}
				value, err := base.Get(ctx, mgr.getActiveKey(token))
				activeAt, _, decodeErr := decodeActiveValue(value)
				if err != nil || decodeErr != nil || activeAt < requestedAt {
					t.Fatalf("accepted activity lost: %v, %v, %v", value, err, decodeErr)
				}
				if ttl, err := base.TTL(ctx, mgr.getActiveKey(token)); err != nil || ttl <= 0 || ttl > time.Minute {
					t.Fatalf("failed renewal extended activity TTL: %v, %v", ttl, err)
				}
				storage.failGetKey, storage.failSetKey, storage.failExpireKey = "", "", ""
				if err := submit(); err != nil || pool.taskCount() != 1 {
					t.Fatalf("retry submit = %v, tasks=%d", err, pool.taskCount())
				}
				pool.runAll()
				if len(mgr.maintenance) != 0 || len(events()) != 1 || events()[0].Event != listener.EventRenew || events()[0].Token != token {
					t.Fatalf("retry events=%+v, reservations=%d", events(), len(mgr.maintenance))
				}
				for _, key := range append(keys, mgr.getActiveKey(token)) {
					if ttl, err := base.TTL(ctx, key); err != nil || ttl < 590*time.Second || ttl > 600*time.Second {
						t.Errorf("renewed TTL %s = %v, %v", key, ttl, err)
					}
				}
				if ttl, err := base.TTL(ctx, mgr.getRenewKey(token)); err != nil || ttl <= 0 || ttl > 30*time.Second {
					t.Fatalf("renew throttle TTL = %v, %v", ttl, err)
				}
				info, err := mgr.GetTokenInfo(ctx, token)
				if err != nil || info.Extra["tenant"] != "kept" {
					t.Fatalf("renewal lost Extra: %+v, %v", info, err)
				}
			})
		}
	}
}

// TestRenewalRequiresActivityMaintenance checks overdue tasks, disabled policies and failed writes before publishing success. TestRenewalRequiresActivityMaintenance 校验延迟超时、动态禁用策略与写入失败时的续期事件。
func TestRenewalRequiresActivityMaintenance(t *testing.T) {
	ctx := context.Background()
	for _, entry := range []string{"automatic", "forced"} {
		for _, scenario := range []string{"queue timeout", "activity write", "missing disabled policy", "disabled policy expiry"} {
			t.Run(entry+"/"+scenario, func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.AutoRenew, cfg.Timeout, cfg.RenewMaxRefresh = true, 600, 600
					cfg.ActiveTimeout, cfg.DynamicActiveTimeout = 60, true
				})
				opts := LoginOptions{LoginID: "activity-renewal"}
				if scenario == "missing disabled policy" || scenario == "disabled policy expiry" {
					opts.ActiveTimeout = -1
				}
				token, err := m.LoginWithOptions(ctx, opts)
				if err != nil {
					t.Fatal(err)
				}
				primary, active := m.getTokenKey(token), m.getActiveKey(token)
				base := m.storage
				if err := base.Expire(ctx, primary, time.Minute); err != nil {
					t.Fatal(err)
				}
				queue := &managerQueuedMaintenancePool{}
				m.pool = queue
				t.Cleanup(queue.runAll)
				events := registerTerminalLifecycleEvents(m)
				if entry == "forced" {
					err = m.LoginByToken(ctx, token)
				} else {
					err = m.CheckLogin(ctx, token)
				}
				if err != nil || queue.taskCount() != 1 {
					t.Fatalf("submit = %v, tasks=%d", err, queue.taskCount())
				}

				storage := &maintenanceAuditStorage{retirementCostStorage: &retirementCostStorage{Storage: base, gets: make(map[string]int)}}
				m.storage = storage
				switch scenario {
				case "queue timeout":
					// Simulate delayed execution without waiting for the wall clock. 不等待真实时钟，模拟任务延迟执行。
					old := time.Now().Add(-2 * time.Minute).Unix()
					state := m.maintenance[token]
					state.activeAt = old
					m.maintenance[token] = state
					err = base.Set(ctx, active, old, time.Minute)
				case "activity write":
					storage.failSetKey = active
				case "missing disabled policy":
					err = base.Delete(ctx, active)
				case "disabled policy expiry":
					storage.failExpireKey = active
				}
				if err != nil {
					t.Fatal(err)
				}
				queue.runAll()
				if len(events()) != 0 || len(m.maintenance) != 0 {
					t.Fatalf("renewal events=%v pending=%d", events(), len(m.maintenance))
				}
				if scenario == "queue timeout" || scenario == "missing disabled policy" {
					if ttl, err := base.TTL(ctx, primary); err != nil || ttl <= 0 || ttl > time.Minute {
						t.Fatalf("unexpected primary renewal = %v, %v", ttl, err)
					}
				} else if ttl, err := base.TTL(ctx, primary); err != nil || ttl < 9*time.Minute {
					t.Fatalf("worker did not reach the activity operation = %v, %v", ttl, err)
				}
			})
		}
	}
}

// TestEngineActivityWorkerFailureReleasesReservation verifies failed activity-only work can be submitted again. TestEngineActivityWorkerFailureReleasesReservation 验证仅活跃更新失败后能够再次提交任务。
func TestEngineActivityWorkerFailureReleasesReservation(t *testing.T) {
	ctx := context.Background()
	for _, failure := range []string{"read", "write"} {
		t.Run(failure, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) { cfg.Timeout, cfg.ActiveTimeout = 600, 60 })
			base := memory.NewStorage()
			mgr.storage = base
			token, err := mgr.Login(ctx, "account")
			if err != nil {
				t.Fatal(err)
			}
			key := mgr.getActiveKey(token)
			old := time.Now().Add(-10 * time.Second).Unix()
			if err := base.Set(ctx, key, old, time.Minute); err != nil {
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
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
			mgr.storage = storage
			events := registerTerminalLifecycleEvents(mgr)
			if err := mgr.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			if failure == "read" {
				storage.failGetKey = key
			} else {
				storage.failSetKey = key
			}
			pool.runAll()
			storage.failGetKey, storage.failSetKey = "", ""
			assertSessionAuditUnchanged(t, mgr, before, at)
			if len(mgr.maintenance) != 0 {
				t.Fatal("failed activity retained reservation")
			}
			if err := mgr.CheckLogin(ctx, token); err != nil || pool.taskCount() != 1 {
				t.Fatalf("retry = %v, tasks=%d", err, pool.taskCount())
			}
			pool.runAll()
			value, err := base.Get(ctx, key)
			activeAt, _, decodeErr := decodeActiveValue(value)
			if err != nil || decodeErr != nil || activeAt <= old {
				t.Fatalf("activity retry = %v, %v, %v", value, err, decodeErr)
			}
			delete(before.values, key)
			assertSessionAuditUnchanged(t, mgr, before, at)
			if len(mgr.maintenance) != 0 || len(events()) != 0 {
				t.Fatal("activity-only work retained reservation or emitted renewal")
			}
		})
	}
}

// TestEngineInactiveCleanupFailureAllowsRetry checks deferred retirement failure without changing the invalid admission result. TestEngineInactiveCleanupFailureAllowsRetry 检查延迟下线失败不会改变无效准入结果，且允许后续重试。
func TestEngineInactiveCleanupFailureAllowsRetry(t *testing.T) {
	ctx := context.Background()
	for _, entry := range []string{"IsLogin", "CheckLogin", "GetLoginID"} {
		for _, failure := range []string{"session read", "state write", "absent pool", "rejected pool"} {
			t.Run(entry+"/"+failure, func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) { cfg.Timeout, cfg.ActiveTimeout, cfg.RenewInterval = 600, 60, 30 })
				base := memory.NewStorage()
				mgr.storage = base
				pair, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0")
				if err != nil {
					t.Fatal(err)
				}
				record, err := mgr.getTokenRecord(ctx, pair.AccessToken)
				if err != nil {
					t.Fatal(err)
				}
				if err := base.Set(ctx, mgr.getActiveKey(pair.AccessToken), time.Now().Add(-2*time.Minute).Unix(), 10*time.Minute); err != nil {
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
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				events := registerTerminalLifecycleEvents(mgr)
				wantTasks := 1
				if failure == "absent pool" {
					mgr.pool, wantTasks = nil, 0
				} else if failure == "rejected pool" {
					mgr.pool, wantTasks = managerSubmitErrorPool{}, 0
				}
				check := func() {
					t.Helper()
					switch entry {
					case "IsLogin":
						if mgr.IsLogin(ctx, pair.AccessToken) {
							t.Fatal("expired token accepted")
						}
					case "CheckLogin":
						if err := mgr.CheckLogin(ctx, pair.AccessToken); !errors.Is(err, derror.ErrActiveTimeout) {
							t.Fatalf("check = %v", err)
						}
					case "GetLoginID":
						if id, err := mgr.GetLoginID(ctx, pair.AccessToken); id != "" || !errors.Is(err, derror.ErrActiveTimeout) {
							t.Fatalf("identity = %q, %v", id, err)
						}
					}
					if pool.taskCount() != wantTasks {
						t.Fatalf("cleanup tasks = %d, want %d", pool.taskCount(), wantTasks)
					}
				}
				check()
				assertSessionAuditUnchanged(t, mgr, before, at)
				if failure == "session read" {
					storage.failGetKey = mgr.getSessionKey(pair.LoginID)
				} else if failure == "state write" {
					storage.failSetKey = mgr.getTokenKey(pair.AccessToken)
				}
				pool.runAll()
				storage.failGetKey, storage.failSetKey = "", ""
				assertSessionAuditUnchanged(t, mgr, before, at)
				if len(mgr.maintenance) != 0 || len(events()) != 0 {
					t.Fatal("failed cleanup retained reservation or emitted events")
				}
				mgr.pool, wantTasks = pool, 1
				check()
				pool.runAll()
				if _, err := mgr.getTokenRecord(ctx, pair.AccessToken); !errors.Is(err, derror.ErrActiveTimeout) {
					t.Fatalf("retirement cause = %v", err)
				}
				for _, key := range []string{mgr.getSessionKey(pair.LoginID), mgr.getTokenDetailKey(record.AccessID), mgr.getActiveKey(pair.AccessToken), mgr.getRenewKey(pair.AccessToken), mgr.getRefreshTokenKey(pair.RefreshToken), mgr.getTokenRefreshKey(pair.AccessToken)} {
					if base.Exists(ctx, key) {
						t.Errorf("cleanup retained %s", key)
					}
				}
				got := events()
				if len(mgr.maintenance) != 0 || len(got) != 2 || got[0].Event != listener.EventDestroySession || got[1].Event != listener.EventActiveTimeout || got[1].Token != pair.AccessToken {
					t.Fatalf("retry events=%+v, reservations=%d", got, len(mgr.maintenance))
				}
			})
		}
	}
}
