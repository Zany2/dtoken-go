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
)

// TestManagerAccountCleanupPreservesReusedToken verifies stale account terminals cannot retire another account's current token lifecycle. TestManagerAccountCleanupPreservesReusedToken 验证陈旧账号终端不能清理其他账号当前的 Token 生命周期。
func TestManagerAccountCleanupPreservesReusedToken(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []struct {
		name string
		run  func(*Manager, string) error
	}{
		{"logout by login id", func(m *Manager, loginID string) error { return m.LogoutByLoginID(ctx, loginID) }},
		{"logout by device", func(m *Manager, loginID string) error { return m.LogoutByDevice(ctx, loginID, "web") }},
		{"kickout by login id", func(m *Manager, loginID string) error { return m.KickoutByLoginID(ctx, loginID) }},
		{"replace by login id", func(m *Manager, loginID string) error { return m.ReplaceByLoginID(ctx, loginID) }},
	} {
		t.Run(operation.name, func(t *testing.T) {
			mgr := newTerminalLifecycleTestManager(t, nil)
			const oldLoginID, currentLoginID, token = "stale-terminal-owner", "current-token-owner", "reused-terminal-token"

			oldPair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
				LoginID: oldLoginID, Token: token, Device: "web", DeviceID: "browser",
			}})
			if err != nil {
				t.Fatalf("old login error = %v", err)
			}
			oldSession, err := mgr.getSession(ctx, oldLoginID)
			if err != nil || len(oldSession.TerminalInfos) != 1 {
				t.Fatalf("old session = %+v, %v, want one terminal", oldSession, err)
			}

			// Expire the old canonical lifecycle but deliberately retain its lazily deleted Session entry. 使旧主生命周期过期，但故意保留其待懒删除 Session 条目。
			if err = mgr.storage.Delete(ctx,
				mgr.getTokenKey(token), mgr.getRenewKey(token), mgr.getActiveKey(token),
				mgr.getTokenRefreshKey(token), mgr.getRefreshTokenKey(oldPair.RefreshToken),
			); err != nil {
				t.Fatalf("expire old lifecycle error = %v", err)
			}

			currentPair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
				LoginID: currentLoginID, Token: token, Device: "web", DeviceID: "browser",
			}})
			if err != nil {
				t.Fatalf("current login error = %v", err)
			}
			currentRecord, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatalf("get current record error = %v", err)
			}

			// Equalize all non-account fields so account ownership is the only distinguishing value. 对齐账号之外的所有字段，使账号归属成为唯一差异。
			oldSession.TerminalInfos[0].Device = currentRecord.Device
			oldSession.TerminalInfos[0].DeviceID = currentRecord.DeviceID
			oldSession.TerminalInfos[0].CreateTime = currentRecord.CreateTime
			oldSession.TerminalInfos[0].Index = currentRecord.TerminalIndex
			if err = mgr.saveToStorage(ctx, mgr.getSessionKey(oldLoginID), *oldSession); err != nil {
				t.Fatalf("save stale session error = %v", err)
			}

			keys := terminalLifecycleKeys(mgr, token, currentPair.RefreshToken, mgr.getSessionKey(currentLoginID))
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			events := registerTerminalLifecycleEvents(mgr)

			if err = operation.run(mgr, oldLoginID); err != nil {
				t.Fatalf("%s error = %v", operation.name, err)
			}
			assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
			if _, err = mgr.getSession(ctx, oldLoginID); !errors.Is(err, derror.ErrSessionNotFound) {
				t.Fatalf("stale session error = %v, want ErrSessionNotFound", err)
			}
			if err = mgr.CheckLogin(ctx, token); err != nil {
				t.Fatalf("current token was retired: %v", err)
			}
			assertNoTerminalRetirementEvent(t, events(), token)
		})
	}
}

// TestManagerTerminalIndexProtectsSameMetadataReuse verifies terminal sequence disambiguates same-account, same-device, same-second reuse. TestManagerTerminalIndexProtectsSameMetadataReuse 验证终端序号可区分同账号、同设备、同秒的 Token 复用。
func TestManagerTerminalIndexProtectsSameMetadataReuse(t *testing.T) {
	ctx := context.Background()

	t.Run("expired terminal cleanup", func(t *testing.T) {
		mgr := newTerminalLifecycleTestManager(t, nil)
		pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
			LoginID: "same-metadata-clean", Token: "same-metadata-clean-token", Device: "web", DeviceID: "browser",
		}})
		if err != nil {
			t.Fatalf("login error = %v", err)
		}
		record, err := mgr.getTokenRecord(ctx, pair.AccessToken)
		if err != nil || record.TerminalIndex <= 0 {
			t.Fatalf("token record = %+v, %v, want terminal index", record, err)
		}
		sess, err := mgr.getSession(ctx, pair.LoginID)
		if err != nil || len(sess.TerminalInfos) != 1 {
			t.Fatalf("session = %+v, %v, want one terminal", sess, err)
		}
		current := sess.TerminalInfos[0]
		stale := current
		stale.Index++
		sess.TerminalInfos = []TerminalInfo{stale, current}
		sess.HistoryTerminalCount = stale.Index
		if err = mgr.saveToStorage(ctx, mgr.getSessionKey(pair.LoginID), *sess); err != nil {
			t.Fatalf("save duplicate terminal fixture error = %v", err)
		}

		before := captureTerminalLifecycle(t, mgr, ctx, terminalLifecycleKeys(mgr, pair.AccessToken, pair.RefreshToken, mgr.getSessionKey(pair.LoginID)))
		destroyed, timedOut, err := mgr.pruneExpiredTerminals(ctx, sess, nil)
		if err != nil || destroyed || len(timedOut) != 0 {
			t.Fatalf("pruneExpiredTerminals() = %v, %+v, %v", destroyed, timedOut, err)
		}
		assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
		if len(sess.TerminalInfos) != 1 || !reflect.DeepEqual(sess.TerminalInfos[0], current) {
			t.Fatalf("pruned terminals = %+v, want only current terminal %+v", sess.TerminalInfos, current)
		}

		shared, err := mgr.getTokenAndShare(ctx, &Session{LoginID: pair.LoginID, TerminalInfos: []TerminalInfo{stale}}, current.Device, current.DeviceID, nil)
		if err != nil || shared.Token != "" {
			t.Fatalf("getTokenAndShare(stale) = %q, %v, want empty", shared.Token, err)
		}
	})

	for _, policy := range []struct {
		name      string
		configure func(*config.Config)
		blocked   listener.Event
	}{
		{
			name: "non-concurrent replacement",
			configure: func(cfg *config.Config) {
				cfg.IsConcurrent = false
				cfg.ReplacedLoginExitMode = config.ReplacedLoginExitModeOldDevice
			},
			blocked: listener.EventReplace,
		},
		{
			name: "max-login overflow",
			configure: func(cfg *config.Config) {
				cfg.IsConcurrent = true
				cfg.MaxLoginCount = 1
				cfg.OverflowLogoutMode = config.LogoutModeKickout
			},
			blocked: listener.EventKickout,
		},
	} {
		t.Run(policy.name, func(t *testing.T) {
			mgr := newTerminalLifecycleTestManager(t, policy.configure)
			pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
				LoginID: "same-metadata-policy", Token: "same-metadata-policy-token", Device: "web", DeviceID: "browser",
			}})
			if err != nil {
				t.Fatalf("current login error = %v", err)
			}
			sess, err := mgr.getSession(ctx, pair.LoginID)
			if err != nil || len(sess.TerminalInfos) != 1 {
				t.Fatalf("current session = %+v, %v", sess, err)
			}
			stale := sess.TerminalInfos[0]
			stale.Index++
			sess.TerminalInfos = []TerminalInfo{stale}
			sess.HistoryTerminalCount = stale.Index
			if err = mgr.saveToStorage(ctx, mgr.getSessionKey(pair.LoginID), *sess); err != nil {
				t.Fatalf("save stale policy session error = %v", err)
			}

			before := captureTerminalLifecycle(t, mgr, ctx, terminalLifecycleKeys(mgr, pair.AccessToken, pair.RefreshToken))
			events := registerTerminalLifecycleEvents(mgr)
			if _, err = mgr.Login(ctx, pair.LoginID, "mobile", "phone"); err != nil {
				t.Fatalf("replacement login error = %v", err)
			}
			assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
			for _, event := range events() {
				if event.Event == policy.blocked && event.Token == pair.AccessToken {
					t.Fatalf("stale terminal emitted %s for current lifecycle", policy.blocked)
				}
			}
		})
	}
}

// TestManagerDirectRetirementRejectsLifecycleSwap verifies direct operations recheck AccessID after validation. TestManagerDirectRetirementRejectsLifecycleSwap 验证直接下线操作会在校验后复核 AccessID。
func TestManagerDirectRetirementRejectsLifecycleSwap(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []struct {
		name string
		run  func(*Manager, string) error
	}{
		{"logout", func(m *Manager, token string) error { return m.Logout(ctx, token) }},
		{"kickout", func(m *Manager, token string) error { return m.Kickout(ctx, token) }},
		{"replace", func(m *Manager, token string) error { return m.Replace(ctx, token) }},
	} {
		t.Run(operation.name, func(t *testing.T) {
			mgr := newTerminalLifecycleTestManager(t, nil)
			const loginID, token = "direct-lifecycle-swap", "direct-lifecycle-token"
			if _, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: loginID, Token: token, Device: "web", DeviceID: "browser"}); err != nil {
				t.Fatalf("original login error = %v", err)
			}
			expected, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatalf("get original record error = %v", err)
			}

			var before terminalLifecycleSnapshot
			var events func() []*listener.EventData
			swapped := false
			// Interleave at the final preliminary activity read, before the account lock is acquired. 在获取账号锁前的最后一次活跃校验读取处插入交错。
			storage := &managerTerminalLifecycleSwapStorage{Storage: mgr.storage, key: mgr.getActiveKey(token)}
			storage.afterRead = func() error {
				if err := mgr.Logout(ctx, token); err != nil {
					return err
				}
				pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
					LoginID: loginID, Token: token, Device: "web", DeviceID: "browser",
				}})
				if err != nil {
					return err
				}
				current, err := mgr.getTokenRecord(ctx, token)
				if err != nil {
					return err
				}
				current.CreateTime = expected.CreateTime
				if err = updateTestTokenRecord(ctx, mgr, token, current); err != nil {
					return err
				}
				sess, err := mgr.getSession(ctx, loginID)
				if err != nil {
					return err
				}
				sess.TerminalInfos[0].CreateTime = expected.CreateTime
				if err = mgr.saveToStorage(ctx, mgr.getSessionKey(loginID), *sess); err != nil {
					return err
				}
				before = captureTerminalLifecycle(t, mgr, ctx, terminalLifecycleKeys(mgr, token, pair.RefreshToken, mgr.getSessionKey(loginID)))
				events = registerTerminalLifecycleEvents(mgr)
				swapped = true
				return nil
			}
			mgr.storage = storage

			if err = operation.run(mgr, token); err != nil {
				t.Fatalf("%s error = %v", operation.name, err)
			}
			if !swapped {
				t.Fatal("replacement lifecycle was not installed")
			}
			assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
			if err = mgr.CheckLogin(ctx, token); err != nil {
				t.Fatalf("replacement lifecycle was retired: %v", err)
			}
			assertNoTerminalRetirementEvent(t, events(), token)
		})
	}
}

// TestManagerDirectRetirementRejectsSwapBeforeValidation verifies validation cannot clean up a replacement lifecycle. TestManagerDirectRetirementRejectsSwapBeforeValidation 验证前置校验不能清理替代生命周期。
func TestManagerDirectRetirementRejectsSwapBeforeValidation(t *testing.T) {
	ctx := context.Background()
	const originalLoginID, token = "direct-original", "direct-reused-token"
	for _, operation := range []struct {
		name string
		run  func(*Manager, context.Context, string) error
	}{
		{"logout", (*Manager).Logout},
		{"kickout", (*Manager).Kickout},
		{"replace", (*Manager).Replace},
	} {
		for _, replacementLoginID := range []string{originalLoginID, "direct-replacement"} {
			for _, state := range []string{"active", "active timeout", "corrupt active marker"} {
				t.Run(operation.name+"/"+replacementLoginID+"/"+state, func(t *testing.T) {
					mgr := newTerminalLifecycleTestManager(t, nil)
					if _, err := mgr.LoginWithOptions(ctx, LoginOptions{
						LoginID: originalLoginID, Token: token, Device: "web", DeviceID: "browser",
					}); err != nil {
						t.Fatalf("original login error = %v", err)
					}

					// Return the original mapping snapshot after installing a new lifecycle, before validation begins. 在开始校验前安装新生命周期，再返回原映射快照。
					var before terminalLifecycleSnapshot
					var events func() []*listener.EventData
					swapped := false
					storage := &managerTerminalLifecycleSwapStorage{Storage: mgr.storage, key: mgr.getTokenKey(token)}
					storage.afterRead = func() error {
						if err := mgr.Logout(ctx, token); err != nil {
							return err
						}
						pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
							LoginID: replacementLoginID, Token: token, Device: "web", DeviceID: "browser",
						}})
						if err != nil {
							return err
						}

						// Exercise validation branches that would mutate the replacement without lifecycle binding. 覆盖未绑定生命周期时会修改替代记录的校验分支。
						var activeValue any = time.Now().Unix()
						switch state {
						case "active timeout":
							activeValue = time.Now().Add(-2 * time.Minute).Unix()
						case "corrupt active marker":
							activeValue = "invalid-timestamp"
						}
						if err = mgr.storage.Set(ctx, mgr.getActiveKey(token), activeValue, 10*time.Minute); err != nil {
							return err
						}
						before = captureTerminalLifecycle(t, mgr, ctx, terminalLifecycleKeys(mgr, token, pair.RefreshToken,
							mgr.getSessionKey(originalLoginID), mgr.getSessionKey(replacementLoginID)))
						events = registerTerminalLifecycleEvents(mgr)
						swapped = true
						return nil
					}
					mgr.storage = storage

					if err := operation.run(mgr, ctx, token); err != nil {
						t.Fatalf("%s error = %v, want idempotent success", operation.name, err)
					}
					if !swapped {
						t.Fatal("replacement lifecycle was not installed")
					}
					assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
					if got := events(); len(got) != 0 {
						t.Fatalf("stale request emitted %d unexpected events: %+v", len(got), got)
					}
				})
			}
		}
	}
}

// TestManagerMigratedTerminalLifecycleFallback verifies migrated records without terminal indexes support cleanup. TestManagerMigratedTerminalLifecycleFallback 验证迁移后无终端序号的记录支持终端清理。
func TestManagerMigratedTerminalLifecycleFallback(t *testing.T) {
	ctx := context.Background()
	mgr := newTerminalLifecycleTestManager(t, nil)
	token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "legacy-terminal", Token: "legacy-terminal-token", Device: "web", DeviceID: "browser"})
	if err != nil {
		t.Fatalf("login error = %v", err)
	}
	record, err := mgr.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatalf("get current token record error = %v", err)
	}
	record.TerminalIndex = 0
	if err = updateTestTokenRecord(ctx, mgr, token, record); err != nil {
		t.Fatalf("save legacy token record error = %v", err)
	}
	sess, err := mgr.getSession(ctx, record.LoginID)
	if err != nil {
		t.Fatalf("get session error = %v", err)
	}
	destroyed, timedOut, err := mgr.pruneExpiredTerminals(ctx, sess, nil)
	if err != nil || destroyed || len(timedOut) != 0 || len(sess.TerminalInfos) != 1 {
		t.Fatalf("legacy cleanup = %v, %+v, %+v, %v", destroyed, timedOut, sess.TerminalInfos, err)
	}
	if err = mgr.Logout(ctx, token); err != nil {
		t.Fatalf("legacy Logout() error = %v", err)
	}
	if mgr.storage.Exists(ctx, mgr.getTokenKey(token)) {
		t.Fatal("legacy token record remains after logout")
	}
}

type managerTerminalLifecycleSwapStorage struct {
	adapter.Storage
	key       string
	afterRead func() error
}

func (s *managerTerminalLifecycleSwapStorage) Get(ctx context.Context, key string) (any, error) {
	value, err := s.Storage.Get(ctx, key)
	if err != nil || key != s.key || s.afterRead == nil {
		return value, err
	}
	hook := s.afterRead
	s.afterRead = nil
	if err = hook(); err != nil {
		return nil, err
	}
	return value, nil
}

type terminalLifecycleSnapshot struct {
	values map[string]any
	ttls   map[string]time.Duration
}

func newTerminalLifecycleTestManager(t *testing.T, mutate func(*config.Config)) *Manager {
	t.Helper()
	return newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 600
		cfg.RefreshTokenTimeout = 1200
		cfg.ActiveTimeout = 60
		cfg.RenewInterval = 30
		cfg.IsConcurrent = true
		cfg.IsShare = false
		if mutate != nil {
			mutate(cfg)
		}
	})
}

func terminalLifecycleKeys(mgr *Manager, token, refreshToken string, extra ...string) []string {
	keys := []string{
		mgr.getTokenKey(token), mgr.getRenewKey(token), mgr.getActiveKey(token), mgr.getTokenRefreshKey(token),
	}
	if refreshToken != "" {
		keys = append(keys, mgr.getRefreshTokenKey(refreshToken))
	}
	return append(keys, extra...)
}

func captureTerminalLifecycle(t *testing.T, mgr *Manager, ctx context.Context, keys []string) terminalLifecycleSnapshot {
	t.Helper()
	snapshot := terminalLifecycleSnapshot{values: make(map[string]any, len(keys)), ttls: make(map[string]time.Duration, len(keys))}
	for _, key := range keys {
		value, err := mgr.storage.Get(ctx, key)
		if err != nil {
			t.Fatalf("get lifecycle key %q error = %v", key, err)
		}
		ttl, err := mgr.storage.TTL(ctx, key)
		if err != nil {
			t.Fatalf("get lifecycle TTL %q error = %v", key, err)
		}
		snapshot.values[key] = value
		snapshot.ttls[key] = ttl
	}
	return snapshot
}

func assertTerminalLifecycleUnchanged(t *testing.T, mgr *Manager, ctx context.Context, before terminalLifecycleSnapshot) {
	t.Helper()
	for key, want := range before.values {
		got, err := mgr.storage.Get(ctx, key)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("lifecycle key %q changed: got=%v want=%v error=%v", key, got, want, err)
		}
		gotTTL, err := mgr.storage.TTL(ctx, key)
		wantTTL := before.ttls[key]
		if err != nil || (wantTTL <= 0 && gotTTL != wantTTL) || (wantTTL > 0 && (gotTTL <= 0 || gotTTL > wantTTL+time.Second)) {
			t.Errorf("lifecycle TTL %q changed: got=%v want no extension from %v error=%v", key, gotTTL, wantTTL, err)
		}
	}
}

func registerTerminalLifecycleEvents(mgr *Manager) func() []*listener.EventData {
	var events []*listener.EventData
	mgr.GetEventManager().RegisterFuncWithConfig(listener.EventAll, func(data *listener.EventData) {
		copyData := *data
		events = append(events, &copyData)
	}, listener.ListenerConfig{Async: false})
	return func() []*listener.EventData { return events }
}

func assertNoTerminalRetirementEvent(t *testing.T, events []*listener.EventData, token string) {
	t.Helper()
	for _, event := range events {
		if event.Token != token {
			continue
		}
		switch event.Event {
		case listener.EventLogout, listener.EventKickout, listener.EventReplace, listener.EventActiveTimeout:
			t.Fatalf("replacement lifecycle emitted unexpected %s event", event.Event)
		}
	}
}

// TestRetirementRechecksAccessIDAfterSessionRead keeps a new login with identical terminal metadata intact. TestRetirementRechecksAccessIDAfterSessionRead 保留读取 Session 期间复用相同终端信息的新登录。
func TestRetirementRechecksAccessIDAfterSessionRead(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"logout", "kickout", "replace", "refresh cleanup"} {
		for _, detached := range []bool{false, true} {
			t.Run(operation+"/detached="+testBoolName(detached), func(t *testing.T) {
				m := newTerminalLifecycleTestManager(t, nil)
				const id = "post-session-recheck"
				token, err := m.Login(ctx, id, "web", "0")
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				base, sessionKey := m.storage, m.getSessionKey(id)
				if detached {
					if err := base.Delete(ctx, sessionKey); err != nil {
						t.Fatal(err)
					}
				}
				replacement := *record
				replacement.AccessID += "-new"
				var before terminalLifecycleSnapshot
				storage := &managerTerminalLifecycleSwapStorage{Storage: base, key: sessionKey}
				storage.afterRead = func() error {
					if err := storeTestTokenRecord(ctx, m, token, &replacement, time.Minute); err != nil {
						return err
					}
					before = captureTerminalLifecycle(t, m, ctx, []string{sessionKey, m.getTokenKey(token), m.getTokenDetailKey(replacement.AccessID), m.getActiveKey(token), m.getRenewKey(token)})
					return nil
				}
				m.storage = storage
				events := registerTerminalLifecycleEvents(m)
				if operation == "refresh cleanup" {
					err = m.removeRefreshAccessToken(ctx, &refreshTokenRecord{RefreshTokenInfo: RefreshTokenInfo{AccessToken: token, LoginID: id}, AccessID: record.AccessID})
				} else {
					err = m.Terminate(ctx, TerminateOptions{Token: token, Action: TerminateAction(operation)})
				}
				if err != nil || storage.afterRead != nil || len(events()) != 0 {
					t.Fatalf("retirement = %v, events = %+v", err, events())
				}
				assertTerminalLifecycleUnchanged(t, m, ctx, before)
			})
		}
	}
}
