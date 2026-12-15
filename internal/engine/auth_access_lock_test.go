package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// accessWritePanicCodec interrupts a Session write after maintenance has been reserved. accessWritePanicCodec 在预留维护任务后中断 Session 写入。
type accessWritePanicCodec struct{ adapter.Codec }

func (c accessWritePanicCodec) Encode(value any) ([]byte, error) {
	if _, ok := value.(Session); ok {
		panic("interrupted Session write")
	}
	return c.Codec.Encode(value)
}

// TestAccessWritePanicReleasesAccountAndMaintenance checks a failed write cannot strand a maintenance reservation. TestAccessWritePanicReleasesAccountAndMaintenance 检查异常写入不会遗留账号锁或维护任务占位。
func TestAccessWritePanicReleasesAccountAndMaintenance(t *testing.T) {
	ctx := context.Background()
	const id = "access-interrupted"
	for _, op := range []struct {
		name string
		add  func(*Manager, context.Context, string, []string) error
	}{
		{"permissions", (*Manager).AddPermissionsByToken},
		{"roles", (*Manager).AddRolesByToken},
	} {
		t.Run(op.name, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
			mgr.storage = memory.NewStorage()
			token, err := mgr.Login(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			pool := &managerAccessInlinePool{mgr: mgr, loginID: id}
			mgr.pool = pool
			events := registerTerminalLifecycleEvents(mgr)
			codec := mgr.serializer
			mgr.serializer = accessWritePanicCodec{Codec: codec}
			func() {
				defer func() {
					if got := recover(); got != "interrupted Session write" {
						t.Fatalf("unexpected panic = %v", got)
					}
				}()
				_ = op.add(mgr, ctx, token, []string{"value"})
			}()
			mgr.serializer = codec

			mgr.loginLocksMu.Lock()
			locks := len(mgr.loginLocks)
			mgr.loginLocksMu.Unlock()
			mgr.maintenanceMu.Lock()
			pending := len(mgr.maintenance)
			mgr.maintenanceMu.Unlock()
			if locks != 0 || pending != 0 || pool.locked || pool.executed != 1 || len(events()) != 0 {
				t.Fatalf("locks=%d pending=%d inline=%+v events=%d", locks, pending, pool, len(events()))
			}
			sess, err := mgr.GetSession(ctx, id)
			if err != nil || len(sess.Permissions) != 0 || len(sess.Roles) != 0 {
				t.Fatalf("interrupted write changed Session = %+v, %v", sess, err)
			}
			if err = op.add(mgr, ctx, token, []string{"value"}); err != nil || pool.executed != 2 || len(events()) != 1 {
				t.Fatalf("retry error=%v tasks=%d events=%d", err, pool.executed, len(events()))
			}
		})
	}
}

// TestAccountLockSerializesMixedSessionWrites verifies queued account and token writes preserve one another. TestAccountLockSerializesMixedSessionWrites 验证按账号和按 Token 排队的写入互不覆盖。
func TestAccountLockSerializesMixedSessionWrites(t *testing.T) {
	ctx := context.Background()
	const id = "mixed-writes"
	mgr := newTestManager(t, nil)
	mgr.storage = memory.NewStorage()
	token, err := mgr.Login(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	writes := []func() error{
		func() error { return mgr.SetSessionValue(ctx, id, "theme", "dark") },
		func() error { return mgr.SetSessionValueByToken(ctx, token, "locale", "zh") },
		func() error { return mgr.AddPermissionsByToken(ctx, token, []string{"read"}) },
		func() error { return mgr.AddRoles(ctx, id, []string{"member"}) },
	}
	results := make(chan error, len(writes))
	func() {
		unlock := mgr.lockLoginWrite(id)
		defer unlock()
		for _, write := range writes {
			go func() { results <- write() }()
		}
		waitForManagerTest(t, time.Second, func() bool {
			mgr.loginLocksMu.Lock()
			defer mgr.loginLocksMu.Unlock()
			entry := mgr.loginLocks[id]
			return entry != nil && entry.refs == len(writes)+1
		})
	}()
	for range writes {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("queued account write did not complete")
		}
	}
	mgr.loginLocksMu.Lock()
	remaining := len(mgr.loginLocks)
	mgr.loginLocksMu.Unlock()
	sess, err := mgr.GetSession(ctx, id)
	if err != nil || remaining != 0 || sess.Data["theme"] != "dark" || sess.Data["locale"] != "zh" ||
		!reflect.DeepEqual(sess.Permissions, []string{"read"}) || !reflect.DeepEqual(sess.Roles, []string{"member"}) ||
		len(sess.TerminalInfos) != 1 || sess.TerminalInfos[0].Token != token {
		t.Fatalf("locks=%d Session=%+v error=%v", remaining, sess, err)
	}
}

// TestManagerAccessWritesHandleActiveTimeout verifies all token-based access writes release locks and publish timeout events. TestManagerAccessWritesHandleActiveTimeout 验证所有按 Token 的权限角色写入都会释放锁并发布超时事件。
func TestManagerAccessWritesHandleActiveTimeout(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []struct {
		name string
		call func(*Manager, context.Context, string, []string) error
	}{
		{"add permissions", (*Manager).AddPermissionsByToken},
		{"remove permissions", (*Manager).RemovePermissionsByToken},
		{"add roles", (*Manager).AddRolesByToken},
		{"remove roles", (*Manager).RemoveRolesByToken},
		{"set session data", func(m *Manager, ctx context.Context, token string, _ []string) error {
			return m.SetSessionValueByToken(ctx, token, "key", "changed")
		}},
		{"delete session data", func(m *Manager, ctx context.Context, token string, _ []string) error {
			return m.DeleteSessionValueByToken(ctx, token, "key")
		}},
	} {
		for _, sessionMode := range []string{"last terminal", "other terminal remains", "detached terminal"} {
			keepSession := sessionMode != "last terminal"
			name := operation.name + "/" + sessionMode
			t.Run(name, func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) {
					cfg.Timeout = 60
					cfg.ActiveTimeout = 1
				})
				pair, err := mgr.LoginWithRefreshToken(ctx, "access-lock", "web")
				if err != nil {
					t.Fatalf("login error = %v", err)
				}
				if err = mgr.SetSessionValue(ctx, pair.LoginID, "key", "original"); err != nil {
					t.Fatal(err)
				}
				for _, setup := range []func(context.Context, string, []string) error{mgr.AddPermissions, mgr.AddRoles} {
					if err = setup(ctx, pair.LoginID, []string{"existing"}); err != nil {
						t.Fatalf("prepare access values error = %v", err)
					}
				}
				if sessionMode == "other terminal remains" {
					if _, err = mgr.Login(ctx, pair.LoginID, "app"); err != nil {
						t.Fatalf("other terminal login error = %v", err)
					}
				}
				if sessionMode == "detached terminal" {
					sess, getErr := mgr.getSession(ctx, pair.LoginID)
					if getErr != nil {
						t.Fatalf("get detached session error = %v", getErr)
					}
					sessionRemoveTerminalByToken(sess, pair.AccessToken)
					if err = mgr.saveToStorage(ctx, mgr.getSessionKey(pair.LoginID), *sess); err != nil {
						t.Fatalf("save detached session error = %v", err)
					}
				}
				// Expire activity after identity capture, before validation under the account lock. 身份捕获后、账号锁内校验前使活跃状态过期。
				storage := mgr.storage
				mgr.storage = &managerAccountSwapStorage{
					Storage: storage, key: mgr.getTokenKey(pair.AccessToken),
					afterRead: func() error {
						return storage.Set(ctx, mgr.getActiveKey(pair.AccessToken), time.Now().Add(-3*time.Second).Unix(), time.Minute)
					},
				}
				var events []listener.Event
				mgr.GetEventManager().RegisterFuncWithConfig(listener.EventAll, func(data *listener.EventData) {
					// A synchronous listener may acquire the same account lock. 同步监听器可以获取同一账号锁。
					unlock := mgr.lockLoginWrite(pair.LoginID)
					unlock()
					events = append(events, data.Event)
				}, listener.ListenerConfig{Async: false})
				done := make(chan error, 1)
				go func() { done <- operation.call(mgr, ctx, pair.AccessToken, []string{"existing"}) }()
				select {
				case err = <-done:
					if !errors.Is(err, derror.ErrActiveTimeout) {
						t.Fatalf("access write error = %v, want ErrActiveTimeout", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("access write or timeout listener reentered the account lock")
				}
				want := []listener.Event{listener.EventActiveTimeout}
				if !keepSession {
					want = append([]listener.Event{listener.EventDestroySession}, want...)
				}
				if !reflect.DeepEqual(events, want) {
					t.Fatalf("events = %v, want %v", events, want)
				}
				if _, err = mgr.getTokenInfo(ctx, pair.AccessToken); !errors.Is(err, derror.ErrActiveTimeout) {
					t.Fatalf("persisted token state error = %v, want ErrActiveTimeout", err)
				}
				for _, key := range []string{mgr.getActiveKey(pair.AccessToken), mgr.getTokenRefreshKey(pair.AccessToken), mgr.getRefreshTokenKey(pair.RefreshToken)} {
					if mgr.storage.Exists(ctx, key) {
						t.Fatalf("inactive token metadata remains: %s", key)
					}
				}
				if keepSession {
					wantTerminals := 1
					if sessionMode == "detached terminal" {
						wantTerminals = 0
					}
					sess, getErr := mgr.getSession(ctx, pair.LoginID)
					if getErr != nil || len(sess.TerminalInfos) != wantTerminals || sess.Data["key"] != "original" || !reflect.DeepEqual(sess.Permissions, []string{"existing"}) || !reflect.DeepEqual(sess.Roles, []string{"existing"}) {
						t.Fatalf("remaining session = %+v, %v, want unchanged access values and %d terminals", sess, getErr, wantTerminals)
					}
				}
			})
		}
	}
}

// managerAccessInlinePool detects locked submission without hanging the regression test. managerAccessInlinePool 检测持锁提交，避免回归测试自身挂起。
type managerAccessInlinePool struct {
	mgr      *Manager
	loginID  string
	locked   bool
	executed int
}

// Submit executes inline after checking the caller has released the account lock. Submit 确认调用方已释放账号锁后内联执行。
func (p *managerAccessInlinePool) Submit(task func()) error {
	p.mgr.loginLocksMu.Lock()
	entry := p.mgr.loginLocks[p.loginID]
	locked := entry != nil && !entry.mu.TryLock()
	if entry != nil && !locked {
		entry.mu.Unlock()
	}
	p.mgr.loginLocksMu.Unlock()
	if locked {
		p.locked = true
		return errors.New("maintenance submitted under account lock")
	}
	p.executed++
	task()
	return nil
}

// Stop has no resources to release in this inline fixture. Stop 在此内联用例中无需释放资源。
func (*managerAccessInlinePool) Stop() {}

// Stats reports the fixed capacity of the inline fixture. Stats 返回内联用例的固定容量。
func (*managerAccessInlinePool) Stats() (int, int, float64) { return 0, 1, 0 }

// TestManagerAccessWritesSubmitMaintenanceAfterUnlock verifies effective and no-op mutations support inline pools. TestManagerAccessWritesSubmitMaintenanceAfterUnlock 验证有效和无效变更均支持内联协程池。
func TestManagerAccessWritesSubmitMaintenanceAfterUnlock(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []struct {
		name  string
		call  func(*Manager, context.Context, string, []string) error
		setup func(*Manager, context.Context, string, []string) error
	}{
		{"add permissions", (*Manager).AddPermissionsByToken, nil},
		{"remove permissions", (*Manager).RemovePermissionsByToken, (*Manager).AddPermissions},
		{"add roles", (*Manager).AddRolesByToken, nil},
		{"remove roles", (*Manager).RemoveRolesByToken, (*Manager).AddRoles},
	} {
		t.Run(operation.name, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
			token, err := mgr.Login(ctx, "access-inline", "web")
			if err != nil {
				t.Fatalf("login error = %v", err)
			}

			// Seed removals so each operation first changes state and then becomes a no-op. 为删除操作准备初值，使每个操作均先有效变更、再成为无效变更。
			if operation.setup != nil {
				if err = operation.setup(mgr, ctx, "access-inline", []string{"value"}); err != nil {
					t.Fatalf("prepare access values error = %v", err)
				}
			}
			pool := &managerAccessInlinePool{mgr: mgr, loginID: "access-inline"}
			mgr.pool = pool
			for i := 0; i < 2; i++ {
				if err = operation.call(mgr, ctx, token, []string{"value"}); err != nil {
					t.Fatalf("access write error = %v", err)
				}
			}
			if pool.locked || pool.executed != 2 {
				t.Fatalf("inline maintenance: locked=%v executed=%d, want false and 2", pool.locked, pool.executed)
			}
		})
	}
}
