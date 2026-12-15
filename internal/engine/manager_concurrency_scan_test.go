package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestDeviceLimitCountAndInsufficientSlots checks scoped counting and protected entries. TestDeviceLimitCountAndInsufficientSlots 校验设备级计数和受保护条目。
func TestDeviceLimitCountAndInsufficientSlots(t *testing.T) {
	m := newTestManager(t, func(c *config.Config) { c.ConcurrencyScope = config.ConcurrencyScopeDevice })
	sess := &Session{TerminalInfos: []TerminalInfo{
		{Device: "web", Token: "shared"}, {Token: "a"}, {Token: "b"}, {Token: "c"},
	}}
	if got := m.concurrencyTerminalCount(sess, "", 1); got != 2 {
		t.Fatalf("threshold count = %d, want 2", got)
	}
	if got := m.concurrencyTerminalCount(sess, "", -1); got != 3 {
		t.Fatalf("exact count = %d, want 3", got)
	}

	before := append([]TerminalInfo(nil), sess.TerminalInfos...)
	for _, tc := range []struct{ device, protected string }{{"web", "shared"}, {"mobile", ""}} {
		var result concurrencyResult
		err := m.retireOverflowTerminals(context.Background(), sess, tc.device, tc.protected, 1, config.LogoutModeKickout, &result)
		if !errors.Is(err, derror.ErrLoginLimitExceeded) || len(result.terminalEvents) != 0 || !reflect.DeepEqual(sess.TerminalInfos, before) {
			t.Fatalf("device=%q error=%v result=%+v terminals=%+v", tc.device, err, result, sess.TerminalInfos)
		}
	}
}

// TestExclusiveDeviceAdmissionScansInPlace checks exact filtering, reverse short circuit and read errors. TestExclusiveDeviceAdmissionScansInPlace 验证精确筛选、反向短路及读取错误。
func TestExclusiveDeviceAdmissionScansInPlace(t *testing.T) {
	ctx := context.Background()
	for _, device := range []string{"web", ""} {
		for _, state := range []string{"alive", "newest expired", "all expired", "read failure"} {
			t.Run(device+"/"+state, func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent = true
					cfg.IsShare = false
					cfg.MaxLoginCount = config.NoLimit
					cfg.ConcurrencyScope = config.ConcurrencyScopeDevice
				})
				var tokens []string
				for _, kind := range []string{device, "mobile", device, "mobile"} {
					token, err := m.Login(ctx, "admission-scan", kind)
					if err != nil {
						t.Fatal(err)
					}
					tokens = append(tokens, token)
				}
				sess, err := m.getSession(ctx, "admission-scan")
				if err != nil {
					t.Fatal(err)
				}
				before := append([]TerminalInfo(nil), sess.TerminalInfos...)
				if state == "newest expired" || state == "all expired" {
					if err := m.storage.Delete(ctx, m.getTokenKey(tokens[2])); err != nil {
						t.Fatal(err)
					}
				}
				if state == "all expired" {
					if err := m.storage.Delete(ctx, m.getTokenKey(tokens[0])); err != nil {
						t.Fatal(err)
					}
				}
				observed := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int), sessionKey: m.getSessionKey(sess.LoginID), failGetKey: m.getTokenKey(tokens[3])}
				if state == "read failure" {
					observed.failGetKey = m.getTokenKey(tokens[2])
				}
				m.storage = observed
				policy := loginPolicy{replacedLoginExitMode: config.ReplacedLoginExitModeNewDevice}
				unlock := m.lockLoginWrite(sess.LoginID)
				result, err := m.handleConcurrency(ctx, sess, device, policy)
				unlock()
				wantErr := derror.ErrLoginLimitExceeded
				if state == "all expired" {
					wantErr = nil
				} else if state == "read failure" {
					wantErr = derror.ErrStorageUnavailable
				}
				if !errors.Is(err, wantErr) || len(result.terminalEvents) != 0 || result.destroyedSession || !reflect.DeepEqual(sess.TerminalInfos, before) {
					t.Fatalf("admission changed behavior: result=%+v error=%v", result, err)
				}
				wantOlderReads := 0
				if state == "newest expired" || state == "all expired" {
					wantOlderReads = 1
				}
				if observed.gets[m.getTokenKey(tokens[0])] != wantOlderReads || observed.gets[m.getTokenKey(tokens[2])] != 1 || observed.gets[m.getTokenKey(tokens[1])] != 0 || observed.gets[m.getTokenKey(tokens[3])] != 0 {
					t.Fatalf("unexpected candidate reads: %+v", observed.gets)
				}
				if observed.sessionWrites != 0 || len(observed.deletes) != 0 {
					t.Fatal("admission check performed cleanup")
				}
			})
		}
	}
}

// TestExclusiveDeviceAvoidsListAllocation isolates candidate-list allocation using entries rejected before storage reads. TestExclusiveDeviceAvoidsListAllocation 使用读取存储前即被拒绝的条目隔离候选列表分配。
func TestExclusiveDeviceAvoidsListAllocation(t *testing.T) {
	m := newTestManager(t, func(cfg *config.Config) { cfg.ConcurrencyScope = config.ConcurrencyScopeDevice })
	sess := &Session{LoginID: "empty-token-admission", TerminalInfos: make([]TerminalInfo, 256)}
	for i := range sess.TerminalInfos {
		sess.TerminalInfos[i].Device = "web"
	}
	policy := loginPolicy{replacedLoginExitMode: config.ReplacedLoginExitModeNewDevice}
	ctx := context.Background()
	if allocations := testing.AllocsPerRun(100, func() {
		if _, err := m.handleConcurrency(ctx, sess, "web", policy); err != nil {
			t.Fatal(err)
		}
	}); allocations != 0 {
		t.Fatalf("admission allocations = %v, want 0", allocations)
	}
}

// TestDeviceOverflowMaintainsCountAfterEachRetirement keeps oldest-first eviction and partial failure persistence. TestDeviceOverflowMaintainsCountAfterEachRetirement 保留先旧后新的淘汰顺序及部分失败后的保存行为。
func TestDeviceOverflowMaintainsCountAfterEachRetirement(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []config.LogoutMode{config.LogoutModeLogout, config.LogoutModeKickout, config.LogoutModeReplaced} {
		for _, failSecond := range []bool{false, true} {
			t.Run(string(mode)+"/failure="+testBoolName(failSecond), func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent = true
					cfg.IsShare = false
					cfg.MaxLoginCount = config.NoLimit
					cfg.ConcurrencyScope = config.ConcurrencyScopeDevice
					cfg.OverflowLogoutMode = mode
				})
				var tokens []string
				for _, device := range []string{"web", "mobile", "web", "mobile", "web"} {
					token, err := m.Login(ctx, "overflow-scan", device)
					if err != nil {
						t.Fatal(err)
					}
					tokens = append(tokens, token)
				}
				m.config.MaxLoginCount = 2
				observed := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int), sessionKey: m.getSessionKey("overflow-scan")}
				if failSecond {
					if mode == config.LogoutModeLogout {
						observed.failDeleteKey = m.getTokenKey(tokens[2])
					} else {
						observed.failSetKey = m.getTokenKey(tokens[2])
					}
				}
				m.storage = observed
				events := registerTerminalLifecycleEvents(m)
				newToken, err := m.Login(ctx, "overflow-scan", "web")
				if failSecond {
					if newToken != "" || !errors.Is(err, derror.ErrStorageUnavailable) {
						t.Fatalf("failed login = %q, %v", newToken, err)
					}
				} else if err != nil || newToken == "" {
					t.Fatalf("login = %q, %v", newToken, err)
				}
				sess, err := m.getSession(ctx, "overflow-scan")
				if err != nil {
					t.Fatal(err)
				}
				want := []string{tokens[1], tokens[3], tokens[4], newToken}
				wantHistory, wantEvents := int64(6), 3
				if failSecond {
					want = []string{tokens[1], tokens[2], tokens[3], tokens[4]}
					wantHistory, wantEvents = 5, 1
				}
				var got []string
				for _, terminal := range sess.TerminalInfos {
					got = append(got, terminal.Token)
				}
				if !reflect.DeepEqual(got, want) || sess.HistoryTerminalCount != wantHistory || observed.sessionWrites != 1 {
					t.Fatalf("stored terminals=%v history=%d writes=%d", got, sess.HistoryTerminalCount, observed.sessionWrites)
				}
				gotEvents := events()
				if len(gotEvents) != wantEvents || gotEvents[0].Token != tokens[0] {
					t.Fatalf("eviction events=%+v", gotEvents)
				}
				if !failSecond && (gotEvents[1].Token != tokens[2] || gotEvents[2].Event != listener.EventLogin || gotEvents[2].Token != newToken) {
					t.Fatalf("eviction/login order changed: %+v", gotEvents)
				}
				if observed.gets[m.getTokenKey(tokens[1])] != 0 || observed.gets[m.getTokenKey(tokens[3])] != 0 {
					t.Fatal("device overflow read unrelated mobile tokens")
				}
			})
		}
	}
}

// TestSharedOverflowPreservesMiddleTerminal checks stable compaction and completed eviction persistence through public login. TestSharedOverflowPreservesMiddleTerminal 通过公开登录验证稳定压缩、保留中间共享终端及保存已完成淘汰。
func TestSharedOverflowPreservesMiddleTerminal(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []config.ConcurrencyScope{config.ConcurrencyScopeAccount, config.ConcurrencyScopeDevice} {
		for _, mode := range []config.LogoutMode{config.LogoutModeLogout, config.LogoutModeKickout, config.LogoutModeReplaced} {
			for _, failure := range []string{"none", "first", "last"} {
				t.Run(fmt.Sprintf("%s/%s/%s", scope, mode, failure), func(t *testing.T) {
					m := newTestManager(t, func(cfg *config.Config) {
						cfg.IsConcurrent = true
						cfg.IsShare = false
						cfg.MaxLoginCount = config.NoLimit
						cfg.ConcurrencyScope = scope
						cfg.OverflowLogoutMode = mode
					})
					const loginID = "shared-overflow-order"
					var tokens []string
					for i, device := range []string{"web", "mobile", "web", "mobile", "web"} {
						token, err := m.Login(ctx, loginID, device, fmt.Sprint(i))
						if err != nil {
							t.Fatal(err)
						}
						tokens = append(tokens, token)
					}
					before, err := m.getSession(ctx, loginID)
					if err != nil {
						t.Fatal(err)
					}
					m.config.IsShare = true
					m.config.MaxLoginCount = 2
					candidates := []int{0, 1, 3}
					if scope == config.ConcurrencyScopeDevice {
						m.config.MaxLoginCount = 1
						candidates = []int{0, 4}
					}
					completed := len(candidates)
					if failure == "first" {
						completed = 0
					} else if failure == "last" {
						completed--
					}
					observed := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int), sessionKey: m.getSessionKey(loginID)}
					if failure != "none" {
						key := m.getTokenKey(tokens[candidates[completed]])
						if mode == config.LogoutModeLogout {
							observed.failDeleteKey = key
						} else {
							observed.failSetKey = key
						}
					}
					m.storage = observed
					events := registerTerminalLifecycleEvents(m)
					token, err := m.Login(ctx, loginID, "web", "2")
					if failure == "none" {
						if err != nil || token != tokens[2] {
							t.Fatalf("shared login = %q, %v", token, err)
						}
					} else if token != "" || !errors.Is(err, derror.ErrStorageUnavailable) {
						t.Fatalf("failed shared login = %q, %v", token, err)
					}

					removed := make(map[string]bool)
					for _, index := range candidates[:completed] {
						removed[tokens[index]] = true
					}
					var want []TerminalInfo
					for _, terminal := range before.TerminalInfos {
						if !removed[terminal.Token] {
							want = append(want, terminal)
						}
					}
					sess, err := m.getSession(ctx, loginID)
					if err != nil {
						t.Fatal(err)
					}
					wantWrites := 0
					if completed > 0 {
						wantWrites = 1
					}
					if !reflect.DeepEqual(sess.TerminalInfos, want) || sess.HistoryTerminalCount != before.HistoryTerminalCount || observed.sessionWrites != wantWrites {
						t.Fatalf("retained terminals=%+v history=%d writes=%d", sess.TerminalInfos, sess.HistoryTerminalCount, observed.sessionWrites)
					}
					gotEvents := events()
					wantEvents := completed
					if failure == "none" {
						wantEvents++
					}
					if len(gotEvents) != wantEvents {
						t.Fatalf("events = %+v, want %d", gotEvents, wantEvents)
					}
					wantEvent := listener.EventLogout
					if mode == config.LogoutModeKickout {
						wantEvent = listener.EventKickout
					} else if mode == config.LogoutModeReplaced {
						wantEvent = listener.EventReplace
					}
					for i := 0; i < completed; i++ {
						if gotEvents[i].Token != tokens[candidates[i]] || gotEvents[i].Event != wantEvent {
							t.Fatalf("eviction order or mode changed: %+v", gotEvents)
						}
					}
					if failure == "none" {
						last := gotEvents[completed]
						if last.Event != listener.EventLogin || last.Token != tokens[2] || last.LoginID != loginID ||
							last.Device != "web" || last.DeviceID != "2" || last.Extra[listener.ExtraKeyShared] != true {
							t.Fatalf("shared login event = %+v", last)
						}
					}
					if scope == config.ConcurrencyScopeDevice && (observed.gets[m.getTokenKey(tokens[1])] != 0 || observed.gets[m.getTokenKey(tokens[3])] != 0) {
						t.Fatal("device overflow read unrelated mobile tokens")
					}
				})
			}
		}
	}
}

// TestOverflowRetirementPreservesReusedLifecycle removes only the stale index when a token now belongs to a different lifecycle. TestOverflowRetirementPreservesReusedLifecycle 在 Token 已属于另一生命周期时仅删除旧索引。
func TestOverflowRetirementPreservesReusedLifecycle(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []config.LogoutMode{config.LogoutModeLogout, config.LogoutModeKickout, config.LogoutModeReplaced} {
		t.Run(string(mode), func(t *testing.T) {
			m := newTestManager(t, func(cfg *config.Config) {
				cfg.ConcurrencyScope = config.ConcurrencyScopeDevice
			})
			token, err := m.Login(ctx, "overflow-reused", "web")
			if err != nil {
				t.Fatal(err)
			}
			sess, err := m.getSession(ctx, "overflow-reused")
			if err != nil {
				t.Fatal(err)
			}
			current := sess.TerminalInfos[0]
			stale := current
			stale.Index++
			unrelated := TerminalInfo{Token: "unrelated-mobile", Device: "mobile"}
			sess.TerminalInfos = []TerminalInfo{unrelated, stale, current}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			before := captureTerminalLifecycle(t, m, ctx, terminalLifecycleKeys(m, token, "", m.getSessionKey(sess.LoginID), m.getTokenDetailKey(record.AccessID)))
			observed := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int), sessionKey: m.getSessionKey(sess.LoginID)}
			m.storage = observed
			var result concurrencyResult
			unlock := m.lockLoginWrite(sess.LoginID)
			err = m.retireOverflowTerminals(ctx, sess, "web", "", 1, mode, &result)
			unlock()
			if err != nil || !reflect.DeepEqual(sess.TerminalInfos, []TerminalInfo{unrelated, current}) || len(result.terminalEvents) != 0 {
				t.Fatalf("stale retirement = %+v, %+v, %v", sess.TerminalInfos, result, err)
			}
			if observed.sessionWrites != 0 || len(observed.deletes) != 0 || observed.gets[m.getTokenKey(unrelated.Token)] != 0 {
				t.Fatal("stale index removal touched stored lifecycle or unrelated token")
			}
			assertTerminalLifecycleUnchanged(t, m, ctx, before)
		})
	}
}
