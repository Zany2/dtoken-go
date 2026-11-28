package engine

import (
	"context"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
)

// TestLoginCheckSeparatesValidationAndMaintenance covers all automatic renewal and activity combinations. TestLoginCheckSeparatesValidationAndMaintenance 覆盖自动续期和活跃更新的全部开关组合。
func TestLoginCheckSeparatesValidationAndMaintenance(t *testing.T) {
	for _, renew := range []bool{false, true} {
		for _, active := range []bool{false, true} {
			t.Run("renew="+testBoolName(renew)+"/activity="+testBoolName(active), func(t *testing.T) {
				ctx := context.Background()
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.AutoRenew = renew
					cfg.Timeout = 600
					cfg.RenewInterval = config.NoLimit
					cfg.RenewMaxRefresh = 600
					cfg.ActiveTimeout = config.NoLimit
					if active {
						cfg.ActiveTimeout = 60
					}
				})
				token, err := m.Login(ctx, "maintenance-switches")
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				base := m.storage
				if err := base.Expire(ctx, m.getTokenKey(token), time.Minute); err != nil {
					t.Fatal(err)
				}
				old := time.Now().Add(-10 * time.Second).Unix()
				if active {
					if err := base.Set(ctx, m.getActiveKey(token), old, time.Minute); err != nil {
						t.Fatal(err)
					}
				}
				pool := &managerQueuedMaintenancePool{}
				m.pool = pool
				t.Cleanup(pool.runAll)
				counted := &managerGetCountingStorage{Storage: base}
				m.storage = counted

				for i := 0; i < 2; i++ {
					if err := m.CheckLogin(ctx, token); err != nil {
						t.Fatal(err)
					}
				}
				wantTasks, wantActivityReads := 0, 0
				if renew || active {
					wantTasks = 1
				}
				if active {
					wantActivityReads = 2
				}
				if pool.taskCount() != wantTasks || counted.getCount(m.getTokenKey(token)) != 2 || counted.getCount(m.getActiveKey(token)) != wantActivityReads {
					t.Fatal("validation changed its read count or failed to coalesce maintenance")
				}
				if counted.getCount(m.getTokenDetailKey(record.AccessID)) != 0 || counted.getCount(m.getSessionKey(record.LoginID)) != 0 {
					t.Fatal("validation loaded token details or session")
				}
				if ttl, err := base.TTL(ctx, m.getTokenKey(token)); err != nil || ttl <= 0 || ttl > time.Minute {
					t.Fatalf("validation renewed token: %v, %v", ttl, err)
				}
				if active {
					value, err := base.Get(ctx, m.getActiveKey(token))
					at, _, decodeErr := decodeActiveValue(value)
					if err != nil || decodeErr != nil || at != old {
						t.Fatalf("validation wrote activity: %v, %v, %v", value, err, decodeErr)
					}
				}

				pool.runAll()
				ttl, err := base.TTL(ctx, m.getTokenKey(token))
				if err != nil || ttl <= 0 || (ttl > time.Minute) != renew {
					t.Fatalf("maintenance token TTL = %v, %v", ttl, err)
				}
				if active {
					value, err := base.Get(ctx, m.getActiveKey(token))
					at, _, decodeErr := decodeActiveValue(value)
					if err != nil || decodeErr != nil || at <= old {
						t.Fatalf("maintenance lost activity: %v, %v, %v", value, err, decodeErr)
					}
					activeTTL, err := base.TTL(ctx, m.getActiveKey(token))
					if err != nil || activeTTL <= 0 || (activeTTL > time.Minute) != renew {
						t.Fatalf("maintenance activity TTL = %v, %v", activeTTL, err)
					}
				}
				if !renew && counted.getCount(m.getTokenDetailKey(record.AccessID)) != 0 {
					t.Fatal("activity-only maintenance loaded token details")
				}
				if m.pendingLoginActiveAt(token, record.loginIdentity()) != 0 {
					t.Fatal("completed maintenance retained pending activity")
				}
			})
		}
	}
}

// TestLoginMaintenanceCapturesIdentity checks that queued work does not retain a caller's mutable record. TestLoginMaintenanceCapturesIdentity 验证排队任务不依赖调用方可变的凭据记录。
func TestLoginMaintenanceCapturesIdentity(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) {
		cfg.AutoRenew = false
		cfg.ActiveTimeout = 60
	})
	token, err := m.Login(ctx, "captured-identity")
	if err != nil {
		t.Fatal(err)
	}
	record, err := m.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-10 * time.Second).Unix()
	if err := m.storage.Set(ctx, m.getActiveKey(token), old, time.Minute); err != nil {
		t.Fatal(err)
	}
	pool := &managerQueuedMaintenancePool{}
	m.pool = pool
	t.Cleanup(pool.runAll)
	submit := m.prepareLoginMaintenance(token, record.loginIdentity(), 60)
	if submit == nil {
		t.Fatal("maintenance was not reserved")
	}
	record.LoginID = "changed-owner"
	record.AccessID = "changed-generation"
	record.Revoked = true
	submit()
	pool.runAll()
	value, err := m.storage.Get(ctx, m.getActiveKey(token))
	at, _, decodeErr := decodeActiveValue(value)
	if err != nil || decodeErr != nil || at <= old {
		t.Fatalf("captured activity was lost: %v, %v, %v", value, err, decodeErr)
	}
}
