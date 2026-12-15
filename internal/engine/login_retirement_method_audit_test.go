package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineLoginPreflightPreservesExistingLogin checks failures before exclusive replacement or overflow eviction. TestEngineLoginPreflightPreservesExistingLogin 检查独占顶替或超限淘汰前的失败不会破坏已有登录。
func TestEngineLoginPreflightPreservesExistingLogin(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"replacement", "overflow"} {
		for _, failure := range []string{"session read", "corrupt session", "nil generator", "blank generator", "empty account"} {
			t.Run(mode+"/"+failure, func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent, cfg.IsShare = mode == "overflow", false
					cfg.MaxLoginCount, cfg.Timeout = 1, 600
					cfg.ConcurrencyScope = config.ConcurrencyScopeAccount
					cfg.ReplacedLoginExitMode = config.ReplacedLoginExitModeOldDevice
					cfg.ActiveTimeout, cfg.RenewInterval = 60, 30
				})
				base := memory.NewStorage()
				mgr.storage = base
				if _, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0"); err != nil {
					t.Fatal(err)
				}
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				opts := LoginOptions{LoginID: "account", Device: "web", DeviceID: "1"}
				wantErr := derror.ErrInvalidParam
				switch failure {
				case "session read":
					wantErr = derror.ErrStorageUnavailable
				case "corrupt session":
					if err := base.Set(ctx, mgr.getSessionKey("account"), []byte("{broken"), 10*time.Minute); err != nil {
						t.Fatal(err)
					}
					wantErr = derror.ErrSerializeFailed
				case "nil generator":
					mgr.generator = nil
				case "blank generator":
					mgr.generator = auditBlankGenerator{}
					wantErr = derror.ErrInvalidToken
				case "empty account":
					opts.LoginID = ""
					wantErr = derror.ErrIDIsEmpty
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				if failure == "session read" {
					storage.failGetKey = mgr.getSessionKey("account")
				}
				events := registerTerminalLifecycleEvents(mgr)
				token, err := mgr.LoginWithOptions(ctx, opts)
				storage.failGetKey = ""
				if token != "" || !errors.Is(err, wantErr) || len(events()) != 0 {
					t.Fatalf("login = %q, %v; want %v; events=%d", token, err, wantErr, len(events()))
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
				afterKeys, err := base.Keys(ctx, "*")
				if err != nil || len(afterKeys) != len(keys) {
					t.Fatalf("key count = %d, want %d: %v", len(afterKeys), len(keys), err)
				}
			})
		}
	}
}

// auditBlankGenerator simulates an invalid successful generator response. auditBlankGenerator 模拟生成器无错误但返回空白凭据。
type auditBlankGenerator struct{}

func (auditBlankGenerator) Generate(string, string, string) (string, error) { return " \t", nil }

// TestEngineLoginMetadataFailureCleansCandidate checks actual Memory records after publication failure. TestEngineLoginMetadataFailureCleansCandidate 检查发布失败后 Memory 中的候选凭据及原账号数据。
func TestEngineLoginMetadataFailureCleansCandidate(t *testing.T) {
	ctx := context.Background()
	for _, existing := range []bool{false, true} {
		for _, failure := range []string{"reverse index", "renew marker", "active marker"} {
			name := "fresh/"
			if existing {
				name = "existing/"
			}
			t.Run(name+failure, func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent, cfg.IsShare = true, false
					cfg.MaxLoginCount, cfg.Timeout = config.NoLimit, 600
					cfg.ActiveTimeout, cfg.RenewInterval = 60, 30
				})
				base := memory.NewStorage()
				mgr.storage = base
				// Include another account to detect cleanup outside the candidate lifecycle. 加入另一账号以检测越界清理。
				for _, id := range []string{"unrelated", "account"} {
					if id == "account" && !existing {
						continue
					}
					if _, err := mgr.LoginWithRefreshToken(ctx, id, "web", "0"); err != nil {
						t.Fatal(err)
					}
					if err := mgr.SetSessionValue(ctx, id, "owner", id); err != nil {
						t.Fatal(err)
					}
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				var original *Session
				if existing {
					original, err = mgr.getSession(ctx, "account")
					if err != nil {
						t.Fatal(err)
					}
					// A failed issuance may consume a historical index; retained account state must still match. 签发失败允许消耗历史序号，但必须保留已有账号状态。
					delete(before.values, mgr.getSessionKey("account"))
				}
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				switch failure {
				case "reverse index":
					storage.failDeleteKey = mgr.getTokenRefreshKey("candidate")
				case "renew marker":
					storage.failSetKey = mgr.getRenewKey("candidate")
				case "active marker":
					storage.failSetKey = mgr.getActiveKey("candidate")
				}
				events := registerTerminalLifecycleEvents(mgr)
				token, err := mgr.LoginWithOptions(ctx, LoginOptions{
					LoginID: "account", Token: "candidate", Device: "mobile", Extra: map[string]any{"purpose": "audit"},
				})
				if token != "" || !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
					t.Fatalf("login = %q, %v; events=%d", token, err, len(events()))
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
				if existing {
					after, err := mgr.getSession(ctx, "account")
					if err != nil {
						t.Fatal(err)
					}
					after.HistoryTerminalCount = original.HistoryTerminalCount
					if !reflect.DeepEqual(after, original) {
						t.Fatalf("account state changed: got %+v, want %+v", after, original)
					}
				}
				afterKeys, err := base.Keys(ctx, "*")
				if err != nil || len(afterKeys) != len(keys) {
					t.Fatalf("candidate left keys: %v, original=%v, error=%v", afterKeys, keys, err)
				}
				for _, key := range afterKeys {
					if _, ok := before.ttls[key]; !ok {
						t.Errorf("unexpected candidate key %s", key)
					}
				}
			})
		}
	}
}

// TestEngineRetirementReadFailurePreservesLifecycle checks read failures before the first selected mutation. TestEngineRetirementReadFailurePreservesLifecycle 检查首个目标变更前读取失败会保留完整生命周期。
func TestEngineRetirementReadFailurePreservesLifecycle(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"logout", "kickout", "replace"} {
		for _, scope := range []string{"account", "device", "deviceID", "token"} {
			for _, failure := range []string{"credential", "detail", "activity"} {
				// Scoped logout deletes credentials directly and intentionally does not read activity. 范围注销直接删除凭据，有意不读取活跃时间。
				if operation == "logout" && scope != "token" && failure == "activity" {
					continue
				}
				t.Run(operation+"/"+scope+"/"+failure, func(t *testing.T) {
					mgr := newTestManager(t, func(cfg *config.Config) {
						cfg.IsConcurrent, cfg.IsShare = true, false
						cfg.MaxLoginCount, cfg.Timeout = config.NoLimit, 600
						cfg.ActiveTimeout, cfg.RenewInterval = 60, 30
					})
					base := memory.NewStorage()
					mgr.storage = base
					var target string
					for _, opts := range []LoginOptions{
						{LoginID: "account", Device: "web", DeviceID: "0"},
						{LoginID: "account", Device: "mobile", DeviceID: "1"},
						{LoginID: "unrelated", Device: "web", DeviceID: "0"},
					} {
						pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: opts})
						if err != nil {
							t.Fatal(err)
						}
						if target == "" {
							target = pair.AccessToken
						}
					}
					record, err := mgr.getTokenRecord(ctx, target)
					if err != nil {
						t.Fatal(err)
					}
					keys, err := base.Keys(ctx, "*")
					if err != nil {
						t.Fatal(err)
					}
					at := time.Now()
					before := captureTerminalLifecycle(t, mgr, ctx, keys)
					storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
					storage.failGetKey = map[string]string{
						"credential": mgr.getTokenKey(target), "detail": mgr.getTokenDetailKey(record.AccessID), "activity": mgr.getActiveKey(target),
					}[failure]
					mgr.storage = storage
					events := registerTerminalLifecycleEvents(mgr)
					err = retirementOperation(mgr, ctx, operation, scope, "account", target)()
					if !errors.Is(err, derror.ErrStorageUnavailable) || storage.gets[storage.failGetKey] == 0 || len(events()) != 0 {
						t.Fatalf("retirement = %v, fault reads=%d, events=%d", err, storage.gets[storage.failGetKey], len(events()))
					}
					storage.failGetKey = ""
					assertSessionAuditUnchanged(t, mgr, before, at)
					afterKeys, err := base.Keys(ctx, "*")
					if err != nil || len(afterKeys) != len(keys) {
						t.Fatalf("key count = %d, want %d: %v", len(afterKeys), len(keys), err)
					}
				})
			}
		}
	}
}

// TestEngineExclusiveLoginOverrideIsPerCall checks effective policy, scope and subsequent default behavior. TestEngineExclusiveLoginOverrideIsPerCall 检查单次覆盖的生效策略、作用域及后续默认行为。
func TestEngineExclusiveLoginOverrideIsPerCall(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []config.ConcurrencyScope{config.ConcurrencyScopeAccount, config.ConcurrencyScopeDevice} {
		for _, mode := range []config.ReplacedLoginExitMode{config.ReplacedLoginExitModeOldDevice, config.ReplacedLoginExitModeNewDevice} {
			t.Run(string(scope)+"/"+string(mode), func(t *testing.T) {
				mgr := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent, cfg.IsShare = true, false
					cfg.MaxLoginCount, cfg.Timeout = config.NoLimit, 600
					cfg.ConcurrencyScope = scope
					// Make the override differ from the configured mode in both cases. 两个场景均让单次覆盖与配置策略相反。
					cfg.ReplacedLoginExitMode = config.ReplacedLoginExitModeOldDevice
					if mode == config.ReplacedLoginExitModeOldDevice {
						cfg.ReplacedLoginExitMode = config.ReplacedLoginExitModeNewDevice
					}
				})
				base := memory.NewStorage()
				mgr.storage = base
				for _, opts := range []LoginOptions{
					{LoginID: "account", Device: "web", Token: "web-old"},
					{LoginID: "account", Device: "mobile", Token: "mobile-old"},
					{LoginID: "unrelated", Device: "web", Token: "unrelated"},
				} {
					if _, err := mgr.LoginWithOptions(ctx, opts); err != nil {
						t.Fatal(err)
					}
				}
				cfgBefore := mgr.GetConfig()
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				events := registerTerminalLifecycleEvents(mgr)
				concurrent := false
				token, err := mgr.LoginWithOptions(ctx, LoginOptions{
					LoginID: "account", Device: "web", Token: "candidate", IsConcurrent: &concurrent, ReplacedLoginExitMode: &mode,
				})
				if mode == config.ReplacedLoginExitModeNewDevice {
					if token != "" || !errors.Is(err, derror.ErrLoginLimitExceeded) || len(events()) != 0 {
						t.Fatalf("reject-new login = %q, %v; events=%d", token, err, len(events()))
					}
					assertSessionAuditUnchanged(t, mgr, before, at)
					if base.Exists(ctx, mgr.getTokenKey("candidate")) {
						t.Fatal("rejected candidate was persisted")
					}
				} else {
					if token != "candidate" || err != nil {
						t.Fatalf("replace-old login = %q, %v", token, err)
					}
					wantRetired := map[string]bool{"web-old": true, "mobile-old": scope == config.ConcurrencyScopeAccount, "unrelated": false}
					for old, retired := range wantRetired {
						_, err := mgr.getTokenRecord(ctx, old)
						if retired && !errors.Is(err, derror.ErrTokenReplaced) || !retired && err != nil {
							t.Errorf("old token %s: retired=%v, error=%v", old, retired, err)
						}
					}
					gotReplaced, loginEvents := make(map[string]bool), 0
					for _, event := range events() {
						if event.Event == listener.EventReplace {
							if !wantRetired[event.Token] || gotReplaced[event.Token] {
								t.Errorf("unexpected replacement event: %+v", event)
							}
							gotReplaced[event.Token] = true
						} else if event.Event == listener.EventLogin && event.Token == token {
							loginEvents++
						} else {
							t.Errorf("unexpected lifecycle event: %+v", event)
						}
					}
					wantCount := 1
					if scope == config.ConcurrencyScopeAccount {
						wantCount = 2
					}
					if len(gotReplaced) != wantCount || loginEvents != 1 {
						t.Fatalf("replacement/login event counts = %d/%d", len(gotReplaced), loginEvents)
					}
					sess, err := mgr.getSession(ctx, "account")
					if err != nil || len(sess.TerminalInfos) != 3-wantCount || !sessionHasTerminalToken(sess, token) {
						t.Fatalf("replacement session = %+v, %v", sess, err)
					}
				}
				if !reflect.DeepEqual(cfgBefore, mgr.GetConfig()) {
					t.Fatal("per-call override mutated manager config")
				}
				// Follow-up login must again allow concurrency without replacing the retained credential. 后续登录必须恢复默认并发策略，不顶替保留的凭据。
				retained := "web-old"
				if token != "" {
					retained = token
				}
				if _, err := mgr.Login(ctx, "account", "web"); err != nil {
					t.Fatal(err)
				}
				if _, err := mgr.getTokenRecord(ctx, retained); err != nil {
					t.Fatalf("default login retired %s: %v", retained, err)
				}
			})
		}
	}
}

// TestEngineRetirementRejectedSelectorsNoIO prevents invalid filters from widening destructive operations. TestEngineRetirementRejectedSelectorsNoIO 防止非法筛选条件扩大破坏性操作范围。
func TestEngineRetirementRejectedSelectorsNoIO(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	base := memory.NewStorage()
	mgr.storage = base
	if _, err := mgr.LoginWithRefreshToken(ctx, "account", "web", "0"); err != nil {
		t.Fatal(err)
	}
	keys, err := base.Keys(ctx, "*")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, keys)
	events := registerTerminalLifecycleEvents(mgr)
	for _, operation := range []string{"logout", "kickout", "replace"} {
		for _, scope := range []string{"account", "device", "deviceID", "token", "missing device type", "blank device"} {
			t.Run(operation+"/"+scope, func(t *testing.T) {
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				wantErr := derror.ErrIDIsEmpty
				var err error
				if scope == "missing device type" {
					err = mgr.Terminate(ctx, TerminateOptions{LoginID: "account", DeviceID: "0", Action: TerminateAction(operation)})
					wantErr = derror.ErrInvalidParam
				} else if scope == "blank device" {
					calls := map[string]func(context.Context, string, string) error{
						"logout": mgr.LogoutByDevice, "kickout": mgr.KickoutByDevice, "replace": mgr.ReplaceByDevice,
					}
					err = calls[operation](ctx, "account", " \t")
					wantErr = derror.ErrInvalidParam
				} else {
					err = retirementOperation(mgr, ctx, operation, scope, "", "")()
					if scope == "token" {
						wantErr = derror.ErrInvalidToken
					}
				}
				if !errors.Is(err, wantErr) || len(storage.gets) != 0 || len(storage.deletes) != 0 || len(events()) != 0 {
					t.Fatalf("rejected retirement = %v; reads=%v, deletes=%v, events=%d", err, storage.gets, storage.deletes, len(events()))
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
				afterKeys, err := base.Keys(ctx, "*")
				if err != nil || len(afterKeys) != len(keys) {
					t.Fatalf("key count = %d, want %d: %v", len(afterKeys), len(keys), err)
				}
			})
		}
	}
}

// TestEngineSharedLoginFailureDoesNotPublishSuccess checks read and metadata failures on the sharing path. TestEngineSharedLoginFailureDoesNotPublishSuccess 检查共享路径读取及元数据失败不会发布登录成功。
func TestEngineSharedLoginFailureDoesNotPublishSuccess(t *testing.T) {
	ctx := context.Background()
	for _, failure := range []string{"credential read", "activity read", "renew write", "activity write"} {
		t.Run(failure, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) {
				cfg.IsConcurrent, cfg.IsShare = true, true
				cfg.Timeout, cfg.ActiveTimeout, cfg.RenewInterval = 600, 60, 30
			})
			base := memory.NewStorage()
			mgr.storage = base
			token, err := mgr.Login(ctx, "account", "web", "0")
			if err != nil {
				t.Fatal(err)
			}
			sess, err := mgr.getSession(ctx, "account")
			if err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
			mgr.storage = storage
			switch failure {
			case "credential read":
				storage.failGetKey = mgr.getTokenKey(token)
			case "activity read":
				storage.failGetKey = mgr.getActiveKey(token)
			case "renew write":
				storage.failSetKey = mgr.getRenewKey(token)
			case "activity write":
				storage.failSetKey = mgr.getActiveKey(token)
			}
			events := registerTerminalLifecycleEvents(mgr)
			shared, err := mgr.Login(ctx, "account", "web", "0")
			if shared != "" || !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
				t.Fatalf("shared login = %q, %v; events=%d", shared, err, len(events()))
			}
			if storage.failGetKey != "" {
				if storage.gets[storage.failGetKey] == 0 {
					t.Fatal("read failure was not reached")
				}
				storage.failGetKey = ""
				assertSessionAuditUnchanged(t, mgr, before, at)
			}
			// Metadata failure can follow completed TTL updates; it must not remove the shared credential or append a terminal. 元数据失败前可能已完成 TTL 更新，但不能删除共享凭据或新增终端。
			after, err := mgr.getSession(ctx, "account")
			if err != nil || !reflect.DeepEqual(after, sess) {
				t.Fatalf("shared session changed: %+v, %v", after, err)
			}
			if _, err := mgr.getTokenRecord(ctx, token); err != nil {
				t.Fatalf("shared credential was removed: %v", err)
			}
			afterKeys, err := base.Keys(ctx, "*")
			if err != nil || len(afterKeys) != len(keys) {
				t.Fatalf("key count = %d, want %d: %v", len(afterKeys), len(keys), err)
			}
		})
	}
}
