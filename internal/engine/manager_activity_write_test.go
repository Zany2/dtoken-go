package engine

import (
	"context"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
)

// TestActivityMaintenanceSkipsCoveredRequests checks queued and inline maintenance against persisted request times. TestActivityMaintenanceSkipsCoveredRequests 验证排队及同步维护按已存储请求时间跳过重复写入。
func TestActivityMaintenanceSkipsCoveredRequests(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"queued", "rejected", "no pool"} {
		for _, policy := range []string{"global", "dynamic"} {
			for _, state := range []string{"same", "ahead", "behind"} {
				t.Run(mode+"/"+policy+"/"+state, func(t *testing.T) {
					m := newTestManager(t, func(cfg *config.Config) {
						cfg.ActiveTimeout = 60
						cfg.DynamicActiveTimeout = policy == "dynamic"
					})
					override := int64(0)
					if policy == "dynamic" {
						override = 45
					}
					token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "activity-cost", ActiveTimeout: time.Duration(override) * time.Second})
					if err != nil {
						t.Fatal(err)
					}
					record, err := m.getTokenRecord(ctx, token)
					if err != nil {
						t.Fatal(err)
					}
					queued := &managerQueuedMaintenancePool{}
					t.Cleanup(queued.runAll)
					switch mode {
					case "queued":
						m.pool = queued
					case "rejected":
						m.pool = managerSubmitErrorPool{}
					}
					submit := m.prepareLoginMaintenance(token, record.loginIdentity(), 60)
					if submit == nil {
						t.Fatal("maintenance not reserved")
					}
					pending := m.pendingLoginActiveAt(token, record.loginIdentity())
					stored := pending
					if state == "ahead" {
						stored++
					} else if state == "behind" {
						stored--
					}
					base, key := m.storage, m.getActiveKey(token)
					if err := base.Set(ctx, key, encodeActiveValue(stored, override), time.Minute); err != nil {
						t.Fatal(err)
					}
					observed := &activityWriteStorage{Storage: base, key: key}
					m.storage = observed
					submit()
					queued.runAll()
					wantWrites := 0
					if state == "behind" {
						wantWrites = 1
					}
					if observed.writes != wantWrites || observed.ttlReads != wantWrites {
						t.Fatalf("Set/TTL = %d/%d, want %d/%d", observed.writes, observed.ttlReads, wantWrites, wantWrites)
					}
					at, gotOverride, err := m.getLoginActivity(ctx, token)
					if err != nil || at != max(stored, pending) || gotOverride != override {
						t.Fatalf("activity = %d/%d, %v", at, gotOverride, err)
					}
					if ttl, err := base.TTL(ctx, key); err != nil || ttl <= 0 || ttl > time.Minute {
						t.Fatalf("activity lifetime changed: %v, %v", ttl, err)
					}
					if m.pendingLoginActiveAt(token, record.loginIdentity()) != 0 {
						t.Fatal("completed task retained pending activity")
					}

					// A later request must still reserve and persist newer activity after the skipped write. 跳过写入后，后续请求仍须能预留任务并持久化更新的活跃时间。
					generation, ok := m.beginLoginMaintenance(token, record.loginIdentity(), at+1, false)
					if !ok {
						t.Fatal("next request could not reserve maintenance")
					}
					m.runLoginMaintenance(token, record.loginIdentity(), generation, renewalNone, true)
					m.finishLoginMaintenance(token, generation)
					latest, _, err := m.getLoginActivity(ctx, token)
					if err != nil || latest != at+1 || observed.writes != wantWrites+1 {
						t.Fatalf("next request lost: activity=%d writes=%d error=%v", latest, observed.writes, err)
					}
				})
			}
		}
	}
}

// TestActivityMaintenanceDrainsNewerRequests preserves activity merged while a storage write is in progress. TestActivityMaintenanceDrainsNewerRequests 保留存储写入期间合并的新请求活跃时间。
func TestActivityMaintenanceDrainsNewerRequests(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
	token, err := m.Login(ctx, "merged-activity-write")
	if err != nil {
		t.Fatal(err)
	}
	record, err := m.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	key := m.getActiveKey(token)
	if err := m.storage.Set(ctx, key, now-10, time.Minute); err != nil {
		t.Fatal(err)
	}
	generation, ok := m.beginLoginMaintenance(token, record.loginIdentity(), now-1, false)
	if !ok {
		t.Fatal("maintenance not reserved")
	}
	observed := &activityWriteStorage{Storage: m.storage, key: key}
	observed.afterWrite = func() {
		if _, reserved := m.beginLoginMaintenance(token, record.loginIdentity(), now, false); reserved {
			t.Fatal("merged request created a second task")
		}
	}
	m.storage = observed
	m.runLoginMaintenance(token, record.loginIdentity(), generation, renewalNone, true)
	at, _, err := m.getLoginActivity(ctx, token)
	if err != nil || at != now || observed.writes != 2 || m.isLoginMaintenanceCurrent(token, generation) {
		t.Fatalf("merged activity=%d writes=%d error=%v", at, observed.writes, err)
	}
}

// TestQueuedRenewalRechecksActivity keeps a later timestamp and skips renewal for a missing record. TestQueuedRenewalRechecksActivity 保留较新的活跃时间，记录缺失时跳过续期。
func TestQueuedRenewalRechecksActivity(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"newer", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			m := newTestManager(t, func(c *config.Config) {
				c.AutoRenew, c.Timeout, c.RenewMaxRefresh, c.ActiveTimeout = true, 600, 600, 60
			})
			token, err := m.Login(ctx, "queued-renew")
			if err != nil {
				t.Fatal(err)
			}
			queue := &managerQueuedMaintenancePool{}
			m.pool = queue
			t.Cleanup(queue.runAll)
			primary, active := m.getTokenKey(token), m.getActiveKey(token)
			if err := m.storage.Expire(ctx, primary, time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := m.CheckLogin(ctx, token); err != nil || queue.taskCount() != 1 {
				t.Fatalf("check=%v tasks=%d", err, queue.taskCount())
			}

			// Model a second writer between foreground validation and the queued task. 模拟前台校验结束到后台执行之间的另一次写入。
			later := time.Now().Unix() + 10
			if scenario == "missing" {
				err = m.storage.Delete(ctx, active)
			} else {
				err = m.storage.Set(ctx, active, later, time.Minute)
			}
			if err != nil {
				t.Fatal(err)
			}
			queue.runAll()
			if len(m.maintenance) != 0 {
				t.Fatal("completed task retained its reservation")
			}

			if scenario == "missing" {
				ttl, err := m.storage.TTL(ctx, primary)
				if err != nil || ttl <= 0 || ttl > time.Minute || m.storage.Exists(ctx, active) {
					t.Fatalf("unexpected renewal: ttl=%v error=%v", ttl, err)
				}
				return
			}
			if at, _, err := m.getLoginActivity(ctx, token); err != nil || at != later {
				t.Fatalf("activity=%d error=%v, want %d", at, err, later)
			}
			for _, key := range []string{primary, active} {
				if ttl, err := m.storage.TTL(ctx, key); err != nil || ttl < 9*time.Minute {
					t.Fatalf("renewed TTL=%v error=%v", ttl, err)
				}
			}
		})
	}
}

// TestUnchangedActivityStillRenewsLifetime keeps automatic renewal independent of timestamp deduplication. TestUnchangedActivityStillRenewsLifetime 保证自动续期不受时间戳去重影响。
func TestUnchangedActivityStillRenewsLifetime(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) {
		cfg.ActiveTimeout = 60
		cfg.AutoRenew = true
		cfg.Timeout = 600
		cfg.RenewMaxRefresh = 600
	})
	token, err := m.Login(ctx, "same-time-renewal")
	if err != nil {
		t.Fatal(err)
	}
	record, err := m.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	queued := &managerQueuedMaintenancePool{}
	m.pool = queued
	t.Cleanup(queued.runAll)
	submit := m.prepareLoginMaintenance(token, record.loginIdentity(), 60)
	if submit == nil {
		t.Fatal("maintenance not reserved")
	}
	pending := m.pendingLoginActiveAt(token, record.loginIdentity())
	base, key := m.storage, m.getActiveKey(token)
	if err := base.Set(ctx, key, encodeActiveValue(pending, record.ActiveTimeout), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := base.Expire(ctx, m.getTokenKey(token), time.Minute); err != nil {
		t.Fatal(err)
	}
	observed := &activityWriteStorage{Storage: base, key: key}
	m.storage = observed
	submit()
	queued.runAll()
	at, _, err := m.getLoginActivity(ctx, token)
	if err != nil || at != pending || observed.writes != 1 {
		t.Fatalf("renewal activity=%d writes=%d error=%v", at, observed.writes, err)
	}
	for _, renewedKey := range []string{key, m.getTokenKey(token)} {
		if ttl, err := base.TTL(ctx, renewedKey); err != nil || ttl <= 9*time.Minute || ttl > 10*time.Minute {
			t.Fatalf("renewed lifetime = %v, %v", ttl, err)
		}
	}
}

// TestUnchangedActivitySkipsNativeUpdate avoids calling the optional update capability for covered requests. TestUnchangedActivitySkipsNativeUpdate 验证已覆盖请求不调用可选原生更新能力。
func TestUnchangedActivitySkipsNativeUpdate(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
	token, err := m.Login(ctx, "native-activity-write")
	if err != nil {
		t.Fatal(err)
	}
	record, err := m.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	at, _, err := m.getLoginActivity(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	observed := &managerNativeUpdateStorage{
		managerSaveTTLStorage: &managerSaveTTLStorage{Storage: m.storage, key: m.getActiveKey(token)},
	}
	m.storage = observed
	generation, ok := m.beginLoginMaintenance(token, record.loginIdentity(), at, false)
	if !ok {
		t.Fatal("maintenance not reserved")
	}
	m.runLoginMaintenance(token, record.loginIdentity(), generation, renewalNone, true)
	if observed.updates != 0 || observed.writes != 0 || observed.ttlReads != 0 || m.isLoginMaintenanceCurrent(token, generation) {
		t.Fatalf("covered activity Update/Set/TTL = %d/%d/%d", observed.updates, observed.writes, observed.ttlReads)
	}
}

// activityWriteStorage observes real fallback writes and injects one merged request after persistence. activityWriteStorage 记录实际回退写入，并可在持久化后注入一次合并请求。
type activityWriteStorage struct {
	adapter.Storage
	key        string
	writes     int
	ttlReads   int
	afterWrite func()
}

// Set records activity writes before notifying the optional request hook. Set 记录活跃写入并通知可选请求钩子。
func (s *activityWriteStorage) Set(ctx context.Context, key string, value any, expiration time.Duration) error {
	err := s.Storage.Set(ctx, key, value, expiration)
	if key == s.key {
		s.writes++
		if err == nil && s.afterWrite != nil {
			hook := s.afterWrite
			s.afterWrite = nil
			hook()
		}
	}
	return err
}

// TTL counts activity lifetime reads without replacing the backend's expiration behavior. TTL 统计活跃有效期读取，不替换后端的过期行为。
func (s *activityWriteStorage) TTL(ctx context.Context, key string) (time.Duration, error) {
	if key == s.key {
		s.ttlReads++
	}
	return s.Storage.TTL(ctx, key)
}
