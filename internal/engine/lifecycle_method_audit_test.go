package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// lifecycleAuditStorage observes close attempts while retaining Memory for post-close assertions. lifecycleAuditStorage 记录关闭尝试并保留 Memory 以核对关闭后的存储。
type lifecycleAuditStorage struct {
	*memory.Storage
	trace *[]string
	err   error
}

// Close records resource release and its injected result. Close 记录资源释放及注入的结果。
func (s *lifecycleAuditStorage) Close() error {
	*s.trace = append(*s.trace, "storage")
	return s.err
}

// lifecycleAuditPool records pool shutdown order. lifecycleAuditPool 记录协程池关闭顺序。
type lifecycleAuditPool struct {
	managerQueuedMaintenancePool
	trace *[]string
}

// Stop records resource release. Stop 记录资源释放。
func (p *lifecycleAuditPool) Stop() { *p.trace = append(*p.trace, "pool") }

// lifecycleAuditLogger records error reporting and final logger release. lifecycleAuditLogger 记录错误报告及最终日志器释放。
type lifecycleAuditLogger struct {
	managerLifecycleTestLogger
	trace *[]string
	errs  []string
}

// Errorf records shutdown errors before the logger closes. Errorf 记录日志器关闭前的关闭错误。
func (l *lifecycleAuditLogger) Errorf(format string, args ...any) {
	*l.trace = append(*l.trace, "error")
	l.errs = append(l.errs, fmt.Sprintf(format, args...))
}

// Flush records the final flush. Flush 记录最终刷新。
func (l *lifecycleAuditLogger) Flush() { *l.trace = append(*l.trace, "flush") }

// Close records logger release. Close 记录日志器释放。
func (l *lifecycleAuditLogger) Close() { *l.trace = append(*l.trace, "logger") }

// TestEngineOwnershipCloseOrder checks every ownership combination, including storage close failure. TestEngineOwnershipCloseOrder 检查所有组件所有权组合及存储关闭失败。
func TestEngineOwnershipCloseOrder(t *testing.T) {
	ctx := context.Background()
	for bits := 0; bits < 8; bits++ {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("ownership=%d/fail=%v", bits, fail), func(t *testing.T) {
				var trace []string
				base := memory.NewStorage()
				storage := &lifecycleAuditStorage{Storage: base, trace: &trace}
				if fail {
					storage.err = errors.New("audit close failure")
				}
				logger := &lifecycleAuditLogger{trace: &trace}
				pool := &lifecycleAuditPool{trace: &trace}
				ownership := ComponentOwnership{Storage: bits&1 != 0, Logger: bits&2 != 0, Pool: bits&4 != 0}
				cfg := config.DefaultConfig()
				cfg.AsyncEvent, cfg.AutoRenew = false, false
				cfg.ActiveTimeout = config.NoLimit
				mgr := NewManager(cfg, &managerTestGenerator{}, storage, managerTestCodec{}, logger, pool, nil, WithComponentOwnership(ownership))
				t.Cleanup(mgr.CloseManager)
				token, err := mgr.Login(ctx, "account")
				if err != nil {
					t.Fatal(err)
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				BeginClose(mgr)
				if len(trace) != 0 || !mgr.IsClosed() {
					t.Fatalf("BeginClose released resources: %v", trace)
				}
				mgr.CloseManager()
				mgr.CloseManager()
				var want []string
				if ownership.Pool {
					want = append(want, "pool")
				}
				if ownership.Storage {
					want = append(want, "storage")
					if fail {
						want = append(want, "error")
					}
				}
				if ownership.Logger {
					want = append(want, "flush", "logger")
				}
				if !reflect.DeepEqual(trace, want) || mgr.GetPool() != nil {
					t.Fatalf("release order=%v, want %v; pool=%v", trace, want, mgr.GetPool())
				}
				if ownership.Storage && fail && (len(logger.errs) != 1 || logger.errs[0] != "manager.CloseManager: failed to close storage, error=audit close failure") {
					t.Fatalf("close errors = %v", logger.errs)
				}
				if err := mgr.CheckLogin(ctx, token); !errors.Is(err, derror.ErrManagerNotFound) {
					t.Fatalf("closed manager check = %v", err)
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
			})
		}
	}
}

// panicClosePool checks that lookup no longer exposes the pool during Stop. panicClosePool 检查 Stop 执行期间查询不再返回该池。
type panicClosePool struct {
	lifecycleAuditPool
	manager  *Manager
	attached bool
}

func (p *panicClosePool) Stop() {
	p.lifecycleAuditPool.Stop()
	p.attached = p.manager.GetPool() != nil
	panic("pool stop failed")
}

// panicCloseStorage fails after recording the release attempt. panicCloseStorage 记录释放尝试后触发异常。
type panicCloseStorage struct{ lifecycleAuditStorage }

func (s *panicCloseStorage) Close() error {
	_ = s.lifecycleAuditStorage.Close()
	panic("storage close failed")
}

// panicCloseLogger interrupts diagnostics, flushing and final release. panicCloseLogger 模拟诊断、刷新和最终关闭均发生异常。
type panicCloseLogger struct{ lifecycleAuditLogger }

func (l *panicCloseLogger) Errorf(format string, args ...any) {
	l.lifecycleAuditLogger.Errorf(format, args...)
	panic("diagnostic failed")
}

func (l *panicCloseLogger) Flush() {
	l.lifecycleAuditLogger.Flush()
	panic("flush failed")
}

func (l *panicCloseLogger) Close() {
	l.lifecycleAuditLogger.Close()
	panic("logger close failed")
}

// TestManagerShutdownContinuesAfterComponentPanics checks each release is attempted once even if diagnostics also fail. TestManagerShutdownContinuesAfterComponentPanics 检查组件和诊断同时异常时各释放步骤仍执行一次。
func TestManagerShutdownContinuesAfterComponentPanics(t *testing.T) {
	for _, storagePanic := range []bool{false, true} {
		t.Run(fmt.Sprint(storagePanic), func(t *testing.T) {
			var trace []string
			pool := &panicClosePool{lifecycleAuditPool: lifecycleAuditPool{trace: &trace}}
			logger := &panicCloseLogger{lifecycleAuditLogger: lifecycleAuditLogger{trace: &trace}}
			base := lifecycleAuditStorage{Storage: memory.NewStorage(), trace: &trace, err: errors.New("storage close failed")}
			var storage adapter.Storage = &base
			if storagePanic {
				storage = &panicCloseStorage{lifecycleAuditStorage: base}
			}
			m := NewManager(nil, nil, storage, nil, logger, pool, nil)
			pool.manager = m
			m.CloseManager()
			m.CloseManager()
			want := []string{"pool", "error", "storage", "error", "flush", "error", "logger"}
			if !reflect.DeepEqual(trace, want) || pool.attached || m.GetPool() != nil || !m.IsClosed() {
				t.Fatalf("release order=%v, pool attached during Stop=%v", trace, pool.attached)
			}
		})
	}
}

// TestEngineConstructorSnapshotControlsStoredLogin checks caller mutations cannot change namespace or token lifetime. TestEngineConstructorSnapshotControlsStoredLogin 检查调用方修改配置不会改变命名空间及真实 Token 有效期。
func TestEngineConstructorSnapshotControlsStoredLogin(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.KeyPrefix, cfg.AuthType, cfg.Timeout = "audit:", "users:", 120
	cfg.AutoRenew, cfg.AsyncEvent = false, false
	cfg.ActiveTimeout = config.NoLimit
	cfg.CookieConfig.Path = "/original"
	base := memory.NewStorage()
	generator, codec := &managerTestGenerator{}, &managerTestCodec{}
	provider := &AccessProviderFunc{}
	mgr := NewManager(cfg, generator, base, codec, nil, nil, provider)
	t.Cleanup(mgr.CloseManager)
	if mgr.GetGenerator() != generator || mgr.GetStorage() != base || mgr.GetSerializer() != codec || mgr.GetAccessProvider() != provider || mgr.GetEventManager() == nil || mgr.GetLogger() == nil {
		t.Fatal("constructor lost supplied components or defaults")
	}
	snapshot := mgr.GetConfig()
	if snapshot == cfg || snapshot.CookieConfig == cfg.CookieConfig || RuntimeConfig(mgr) == cfg || RuntimeConfig(mgr) == snapshot {
		t.Fatal("caller configuration aliases engine configuration")
	}
	cfg.KeyPrefix, cfg.AuthType, cfg.Timeout, cfg.CookieConfig.Path = "changed:", "changed:", 1, "/changed"
	snapshot.KeyPrefix, snapshot.AuthType, snapshot.Timeout, snapshot.CookieConfig.Path = "snapshot:", "snapshot:", 2, "/snapshot"
	token, err := mgr.Login(ctx, "account")
	if err != nil {
		t.Fatal(err)
	}
	key := "audit:users:v1:token:" + token
	if !base.Exists(ctx, key) {
		t.Fatal("login did not persist in the construction namespace")
	}
	ttl, err := base.TTL(ctx, key)
	if err != nil || ttl < 118*time.Second || ttl > 120*time.Second {
		t.Fatalf("stored TTL = %v, %v", ttl, err)
	}
	info, err := mgr.GetTokenInfo(ctx, token)
	if err != nil || info.AuthType != "users:" || info.Timeout != 120 || mgr.GetConfig().CookieConfig.Path != "/original" {
		t.Fatalf("stored identity/policy = %+v, %v", info, err)
	}
	if RuntimeConfig(nil) != nil || (*Manager)(nil).GetConfig() != nil || (&Manager{}).GetConfig() != nil {
		t.Fatal("missing configuration must return nil")
	}
}

// TestEngineEventFallbackPreservesPayload checks rejected async admission still delivers exactly once with isolated built-in values. TestEngineEventFallbackPreservesPayload 检查异步提交失败后仍恰好分发一次并隔离内置载荷。
func TestEngineEventFallbackPreservesPayload(t *testing.T) {
	for _, mode := range []string{"missing", "rejected", "queued"} {
		for _, listenerAsync := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/listenerAsync=%v", mode, listenerAsync), func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) { cfg.AsyncEvent = true })
				mgr.storage = memory.NewStorage()
				queued := &managerQueuedMaintenancePool{}
				t.Cleanup(queued.runAll)
				var pool adapter.Pool
				switch mode {
				case "rejected":
					pool = managerSubmitErrorPool{}
				case "queued":
					pool = queued
				}
				mgr.pool = pool
				observed := make(chan *listener.EventData, 2)
				mgr.eventManager.RegisterFuncWithConfig(listener.EventPermissionCheck, func(data *listener.EventData) { observed <- data }, listener.ListenerConfig{Async: listenerAsync})
				values := []string{"read"}
				extra := map[string]any{"values": values, "nil": []string(nil), "empty": []string{}, "scalar": "original"}
				at := time.Now().Unix()
				mgr.Emit(listener.EventPermissionCheck, "account", "web", "0", "token", extra)
				if mode == "queued" && (queued.taskCount() != 1 || len(observed) != 0) {
					t.Fatal("queued event dispatched before worker execution")
				}
				if mode != "queued" && len(observed) != 1 {
					t.Fatal("fallback did not deliver synchronously")
				}
				values[0], extra["scalar"] = "changed", "changed"
				queued.runAll()
				mgr.eventManager.Wait()
				if len(observed) != 1 {
					t.Fatalf("delivered events=%d", len(observed))
				}
				got := <-observed
				want := map[string]any{"values": []string{"read"}, "nil": []string(nil), "empty": []string{}, "scalar": "original"}
				if got.Event != listener.EventPermissionCheck || got.AuthType != mgr.config.AuthType || got.LoginID != "account" || got.Device != "web" || got.DeviceID != "0" || got.Token != "token" || got.Timestamp < at || got.Timestamp > time.Now().Unix() || !reflect.DeepEqual(got.Extra, want) {
					t.Fatalf("event payload=%+v", got)
				}
				BeginClose(mgr)
				mgr.Emit(listener.EventPermissionCheck, "account", "", "", "rejected", nil)
				if len(observed) != 0 || queued.taskCount() != 0 {
					t.Fatal("closing manager accepted a new event")
				}
			})
		}
	}
}

// TestEngineAccountLocksSeparateManagersAndAccounts checks independent scopes and registry reclamation. TestEngineAccountLocksSeparateManagersAndAccounts 检查不同账号和 Manager 的锁隔离及注册表回收。
func TestEngineAccountLocksSeparateManagersAndAccounts(t *testing.T) {
	first, second := newTestManager(t, nil), newTestManager(t, nil)
	unlock := first.lockLoginWrite("account")
	defer unlock()
	done := make(chan struct{})
	go func() {
		otherAccount := first.lockLoginWrite("other")
		otherAccount()
		otherManager := second.lockLoginWrite("account")
		otherManager()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("independent account or manager blocked by held account lock")
	}
	first.loginLocksMu.Lock()
	remaining, refs := len(first.loginLocks), first.loginLocks["account"].refs
	first.loginLocksMu.Unlock()
	second.loginLocksMu.Lock()
	secondRemaining := len(second.loginLocks)
	second.loginLocksMu.Unlock()
	if remaining != 1 || refs != 1 || secondRemaining != 0 {
		t.Fatalf("lock registries=%d/%d, held refs=%d", remaining, secondRemaining, refs)
	}
}
