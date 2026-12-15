package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestManagerAutoRenewUsesExactTTL checks fractional-second threshold boundaries without sleeping. TestManagerAutoRenewUsesExactTTL 无需等待即可验证不足一秒及续期阈值边界。
func TestManagerAutoRenewUsesExactTTL(t *testing.T) {
	ctx := context.Background()
	for _, input := range []struct {
		name string
		ttl  time.Duration
		want bool
	}{
		{"subsecond", 500 * time.Millisecond, true},
		{"threshold", 5 * time.Second, true},
		{"above threshold", 5*time.Second + time.Nanosecond, false},
		{"missing", adapter.TTLNotFound, false},
		{"unlimited", adapter.TTLNoExpire, false},
		{"zero", 0, false},
	} {
		t.Run(input.name, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) {
				cfg.Timeout = 60
				cfg.AutoRenew = true
				cfg.RenewMaxRefresh = 5
			})
			token, err := mgr.Login(ctx, "precise-renewal", "web")
			if err != nil {
				t.Fatal(err)
			}
			mgr.storage = &managerFixedRenewTTLStorage{Storage: mgr.storage, key: mgr.getTokenKey(token), ttl: input.ttl}
			pool := &managerQueuedMaintenancePool{}
			mgr.pool = pool
			t.Cleanup(pool.runAll)
			if err := mgr.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			if pool.taskCount() != 1 {
				t.Fatalf("queued eligibility checks = %d, want 1", pool.taskCount())
			}
			wantRenews := 0
			if input.want {
				wantRenews = 1
			}
			var renews int
			mgr.GetEventManager().RegisterFuncWithConfig(listener.EventRenew, func(*listener.EventData) { renews++ }, listener.ListenerConfig{Async: false})
			pool.runAll()
			if renews != wantRenews {
				t.Fatalf("renewal events = %d, want %d", renews, wantRenews)
			}
		})
	}
}

// managerFixedRenewTTLStorage exposes deterministic renewal boundaries. managerFixedRenewTTLStorage 提供确定的续期时长边界。
type managerFixedRenewTTLStorage struct {
	adapter.Storage
	key string
	ttl time.Duration
}

func (s *managerFixedRenewTTLStorage) TTL(ctx context.Context, key string) (time.Duration, error) {
	if key == s.key {
		return s.ttl, nil
	}
	return s.Storage.TTL(ctx, key)
}

// TestManagerSharedLoginInvalidatesOlderActivityWrite prevents a queued validation from moving activity backwards. TestManagerSharedLoginInvalidatesOlderActivityWrite 防止排队校验任务使共享登录后的活跃时间倒退。
func TestManagerSharedLoginInvalidatesOlderActivityWrite(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.ActiveTimeout = 30
		cfg.IsShare = true
	})
	token, err := mgr.Login(ctx, "shared-activity", "web", "browser")
	if err != nil {
		t.Fatal(err)
	}
	pool := &managerQueuedMaintenancePool{}
	mgr.pool = pool
	t.Cleanup(pool.runAll)
	if err := mgr.CheckLogin(ctx, token); err != nil {
		t.Fatal(err)
	}
	if pool.taskCount() != 1 {
		t.Fatal("expected a queued activity update")
	}

	// Simulate an earlier checked request without a wall-clock delay. 不等待真实时间，模拟较早请求捕获的活跃时间。
	mgr.maintenanceMu.Lock()
	state := mgr.maintenance[token]
	state.activeAt = time.Now().Add(-10 * time.Second).Unix()
	mgr.maintenance[token] = state
	mgr.maintenanceMu.Unlock()
	shared, err := mgr.Login(ctx, "shared-activity", "web", "browser")
	if err != nil || shared != token {
		t.Fatalf("shared login = %q, %v", shared, err)
	}
	before := captureTerminalLifecycle(t, mgr, ctx, []string{mgr.getTokenKey(token), mgr.getActiveKey(token), mgr.getSessionKey("shared-activity")})
	pool.runAll()
	assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
}

// TestManagerRenewalDoesNotReportExpiredToken checks expiry between token validation and renewal. TestManagerRenewalDoesNotReportExpiredToken 验证校验后续期前过期不会上报成功或延长 Session。
func TestManagerRenewalDoesNotReportExpiredToken(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	token, err := mgr.Login(ctx, "renewal-expiry", "web")
	if err != nil {
		t.Fatal(err)
	}
	base := mgr.storage
	sessionKey := mgr.getSessionKey("renewal-expiry")
	before := captureTerminalLifecycle(t, mgr, ctx, []string{sessionKey})
	mgr.storage = &managerExpireBeforeRenewStorage{Storage: base, tokenKey: mgr.getTokenKey(token), sessionKey: sessionKey}
	events := registerTerminalLifecycleEvents(mgr)
	mgr.renewFunc(ctx, token, "renewal-expiry", false)
	assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
	if len(events()) != 0 {
		t.Fatalf("expired token emitted renewal success: %+v", events())
	}
	value, err := base.Get(ctx, mgr.getTokenKey(token))
	if err != nil || value != nil {
		t.Fatalf("expired token restored: %v, %v", value, err)
	}
}

// managerExpireBeforeRenewStorage expires the token after its Session TTL is read. managerExpireBeforeRenewStorage 在读取 Session TTL 后使 Token 过期。
type managerExpireBeforeRenewStorage struct {
	adapter.Storage
	tokenKey   string
	sessionKey string
}

func (s *managerExpireBeforeRenewStorage) TTL(ctx context.Context, key string) (time.Duration, error) {
	value, err := s.Storage.TTL(ctx, key)
	if err == nil && key == s.sessionKey {
		err = s.Storage.Delete(ctx, s.tokenKey)
	}
	return value, err
}

// TestRenewalRecordReads verifies explicit renewal reads details once before dispatch and avoids unchanged value writes. TestRenewalRecordReads 验证显式续期在提交前只读取一次详情并避免重写未变值。
func TestRenewalRecordReads(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"forced", "same timeout", "changed timeout"} {
		t.Run(mode, func(t *testing.T) {
			m := newTestManager(t, func(cfg *config.Config) { cfg.Timeout = 600 })
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "renew-reads", Extra: map[string]any{"key": "value"}})
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			primary, detail := m.getTokenKey(token), m.getTokenDetailKey(record.AccessID)
			extra, session := m.getTokenExtraKey(record.AccessID), m.getSessionKey(record.LoginID)
			storage := newSharedLifetimeStorage(m.storage, session)
			queue := &managerQueuedMaintenancePool{}
			m.storage, m.pool = storage, queue
			t.Cleanup(queue.runAll)

			wantSeconds := int64(600)
			if mode == "forced" {
				err = m.LoginByToken(ctx, token)
			} else {
				if mode == "changed timeout" {
					wantSeconds = 120
				}
				err = m.RenewTimeout(ctx, token, time.Duration(wantSeconds)*time.Second)
			}
			if err != nil {
				t.Fatal(err)
			}
			if storage.gets[detail] != 1 || storage.gets[session] != 1 || storage.gets[extra] != 0 {
				t.Fatalf("foreground reads = %v", storage.gets)
			}
			if mode == "forced" {
				if queue.taskCount() != 1 || storage.gets[primary] != 2 {
					t.Fatalf("forced tasks=%d reads=%v", queue.taskCount(), storage.gets)
				}
				queue.runAll()
			} else if storage.gets[primary] != 3 {
				t.Fatalf("manual primary reads = %d", storage.gets[primary])
			}
			if storage.sets[primary] != 0 || storage.expires[primary] != 1 || storage.sets[extra] != 0 || storage.expires[extra] != 1 {
				t.Fatalf("writes=%v expirations=%v", storage.sets, storage.expires)
			}
			if storage.sets[detail]+storage.expires[detail] != 1 || (storage.sets[detail] == 1) != (mode == "changed timeout") {
				t.Fatalf("detail writes=%d expirations=%d", storage.sets[detail], storage.expires[detail])
			}
			info, err := m.GetTokenInfo(ctx, token)
			if err != nil || info.Timeout != wantSeconds || info.Extra["key"] != "value" {
				t.Fatalf("renewed metadata = %+v, %v", info, err)
			}
		})
	}
}

// TestManualRenewalRechecksMapping protects the interval between Session validation and renewal. TestManualRenewalRechecksMapping 覆盖校验 Session 后至续期写入前的主记录变化。
func TestManualRenewalRechecksMapping(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"missing", "revoked", "replaced", "new lifecycle"} {
		t.Run(state, func(t *testing.T) {
			m := newTestManager(t, nil)
			token, err := m.Login(ctx, "manual-recheck")
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			base, primary := m.storage, m.getTokenKey(token)
			storage := newSharedLifetimeStorage(base, m.getSessionKey(record.LoginID))
			m.storage = storage
			events := registerTerminalLifecycleEvents(m)
			want := derror.ErrInvalidToken
			storage.beforeSessionTTL = func() error {
				switch state {
				case "missing":
					return base.Delete(ctx, primary)
				case "revoked":
					record.Revoked = true
				case "replaced":
					want = derror.ErrTokenReplaced
					return base.Set(ctx, primary, string(TokenStateReplaced), time.Minute)
				case "new lifecycle":
					record.AccessID += "-next"
				}
				return base.Set(ctx, primary, encodeTokenMapping(record), time.Minute)
			}
			err = m.RenewTimeout(ctx, token, time.Minute)
			if storage.beforeSessionTTL != nil || !errors.Is(err, want) || len(events()) != 0 || len(storage.sets) != 0 || len(storage.expires) != 0 {
				t.Fatalf("renewal=%v events=%d writes=%v expirations=%v", err, len(events()), storage.sets, storage.expires)
			}
		})
	}
}
