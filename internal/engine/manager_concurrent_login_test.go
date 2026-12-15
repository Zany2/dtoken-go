package engine

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestManagerConcurrentLoginPolicies checks persisted state and event totals without assuming goroutine order. TestManagerConcurrentLoginPolicies 校验持久化状态和事件总数，不依赖协程执行顺序。
func TestManagerConcurrentLoginPolicies(t *testing.T) {
	const attempts = 16
	const loginID = "parallel-login"
	ctx := context.Background()
	for _, tt := range []struct {
		name                           string
		configure                      func(*config.Config)
		successes, issued, web, mobile int
		kickouts, replacements         int
	}{
		{name: "shared", configure: func(c *config.Config) { c.IsShare = true }, successes: attempts, issued: 1, web: 1},
		{name: "unlimited", successes: attempts, issued: attempts, web: attempts},
		{name: "account limit", configure: func(c *config.Config) { c.MaxLoginCount = 3 }, successes: attempts, issued: attempts, web: 3, kickouts: attempts - 3},
		{name: "device limit", configure: func(c *config.Config) {
			c.ConcurrencyScope = config.ConcurrencyScopeDevice
			c.MaxLoginCount = 2
		}, successes: attempts, issued: attempts, web: 2, mobile: 2, kickouts: attempts - 4},
		{name: "replace", configure: func(c *config.Config) { c.IsConcurrent = false }, successes: attempts, issued: attempts, web: 1, replacements: attempts - 1},
		{name: "reject", configure: func(c *config.Config) {
			c.IsConcurrent = false
			c.ReplacedLoginExitMode = config.ReplacedLoginExitModeNewDevice
		}, successes: 1, issued: 1, web: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestManager(t, func(c *config.Config) {
				c.IsConcurrent, c.IsShare, c.MaxLoginCount = true, false, config.NoLimit
				if tt.configure != nil {
					tt.configure(c)
				}
			})
			// Listeners run after the account lock is released. 监听器在账号锁释放后执行。
			var mu sync.Mutex
			counts := make(map[listener.Event]int)
			shared := 0
			m.GetEventManager().RegisterFuncWithConfig(listener.EventAll, func(data *listener.EventData) {
				mu.Lock()
				defer mu.Unlock()
				counts[data.Event]++
				if data.Event == listener.EventLogin && data.Extra[listener.ExtraKeyShared] == true {
					shared++
				}
			}, listener.ListenerConfig{Async: false})

			var results [attempts]struct {
				token string
				err   error
			}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range results {
				wg.Add(1)
				go func() {
					defer wg.Done()
					device := "web"
					if tt.mobile > 0 && i%2 == 1 {
						device = "mobile"
					}
					<-start
					results[i].token, results[i].err = m.Login(ctx, loginID, device)
				}()
			}
			close(start)
			wg.Wait()

			issued := make(map[string]bool)
			successes := 0
			for _, result := range results {
				if result.token == "" && errors.Is(result.err, derror.ErrLoginLimitExceeded) {
					continue
				}
				if result.err != nil || result.token == "" {
					t.Fatalf("Login() = %q, %v", result.token, result.err)
				}
				successes++
				issued[result.token] = true
			}
			if successes != tt.successes || len(issued) != tt.issued {
				t.Fatalf("successes=%d issued=%d, want %d and %d", successes, len(issued), tt.successes, tt.issued)
			}
			if counts[listener.EventLogin] != tt.successes || shared != tt.successes-tt.issued ||
				counts[listener.EventCreateSession] != 1 || counts[listener.EventDestroySession] != 0 ||
				counts[listener.EventKickout] != tt.kickouts || counts[listener.EventReplace] != tt.replacements {
				t.Fatalf("events=%v shared=%d", counts, shared)
			}
			sess, err := m.getSession(ctx, loginID)
			if err != nil {
				t.Fatal(err)
			}
			if sess.HistoryTerminalCount != int64(tt.issued) || len(sess.TerminalInfos) != tt.web+tt.mobile {
				t.Fatalf("history=%d terminals=%+v", sess.HistoryTerminalCount, sess.TerminalInfos)
			}
			devices := make(map[string]int)
			for _, terminal := range sess.TerminalInfos {
				record, err := m.getTokenRecord(ctx, terminal.Token)
				if !issued[terminal.Token] || err != nil || !terminalMatchesTokenRecord(loginID, terminal, record) {
					t.Fatalf("unmatched terminal=%+v error=%v", terminal, err)
				}
				devices[terminal.Device]++
				delete(issued, terminal.Token)
			}
			if devices["web"] != tt.web || devices["mobile"] != tt.mobile {
				t.Fatalf("online devices=%v", devices)
			}
			for token := range issued {
				want := derror.ErrTokenKickout
				if tt.replacements > 0 {
					want = derror.ErrTokenReplaced
				}
				if err := m.CheckLogin(ctx, token); !errors.Is(err, want) {
					t.Fatalf("retired token %q: got %v, want %v", token, err, want)
				}
			}
			m.loginLocksMu.Lock()
			remaining := len(m.loginLocks)
			m.loginLocksMu.Unlock()
			if remaining != 0 {
				t.Fatalf("remaining account locks=%d", remaining)
			}
		})
	}
}

// TestLoginRetirementFailureEvents checks the event boundary between primary mutations and cleanup. TestLoginRetirementFailureEvents 校验主记录变更与后续清理之间的事件边界。
func TestLoginRetirementFailureEvents(t *testing.T) {
	ctx := context.Background()
	const loginID = "retirement-failure"
	for _, tt := range []struct {
		name       string
		concurrent bool
		mode       config.LogoutMode
		event      listener.Event
		stateErr   error
	}{
		{"exclusive", false, config.LogoutModeReplaced, listener.EventReplace, derror.ErrTokenReplaced},
		{"replace", true, config.LogoutModeReplaced, listener.EventReplace, derror.ErrTokenReplaced},
		{"kickout", true, config.LogoutModeKickout, listener.EventKickout, derror.ErrTokenKickout},
		{"logout", true, config.LogoutModeLogout, listener.EventLogout, derror.ErrInvalidToken},
	} {
		for _, stage := range []string{"primary", "detail", "metadata"} {
			t.Run(tt.name+"/"+stage, func(t *testing.T) {
				m := newTestManager(t, func(c *config.Config) {
					c.IsConcurrent, c.IsShare = tt.concurrent, false
					c.MaxLoginCount, c.OverflowLogoutMode = 1, tt.mode
				})
				old, err := m.Login(ctx, loginID, "web", "old")
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, old)
				if err != nil {
					t.Fatal(err)
				}
				storage := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int)}
				switch stage {
				case "primary":
					if tt.mode == config.LogoutModeLogout {
						storage.failDeleteKey = m.getTokenKey(old)
					} else {
						storage.failSetKey = m.getTokenKey(old)
					}
				case "detail":
					storage.failDeleteKey = m.getTokenDetailKey(record.AccessID)
				case "metadata":
					storage.failDeleteKey = m.getRenewKey(old)
				}
				m.storage = storage
				events := registerTerminalLifecycleEvents(m)
				if token, err := m.Login(ctx, loginID, "web", "new"); token != "" || !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("failed login = %q, %v", token, err)
				}
				sess, err := m.getSession(ctx, loginID)
				if err != nil || len(sess.TerminalInfos) != 1 || sess.TerminalInfos[0].Token != old {
					t.Fatalf("failed terminal index lost: session=%+v error=%v", sess, err)
				}

				// Logout deletes the primary and detail in a single storage call. 注销在一次存储调用中删除主记录和详情。
				changed := stage == "metadata" || (stage == "detail" && tt.mode != config.LogoutModeLogout)
				got := events()
				if changed {
					if len(got) != 1 || got[0].Event != tt.event || got[0].Token != old || got[0].DeviceID != "old" {
						t.Fatalf("retirement events=%+v", got)
					}
					if _, err := m.getTokenRecord(ctx, old); !errors.Is(err, tt.stateErr) {
						t.Fatalf("old token state=%v, want %v", err, tt.stateErr)
					}
				} else if _, err := m.getTokenRecord(ctx, old); len(got) != 0 || err != nil {
					t.Fatalf("unexpected retirement: events=%+v error=%v", got, err)
				}

				storage.failSetKey, storage.failDeleteKey = "", ""
				if _, err := m.Login(ctx, loginID, "web", "retry"); err != nil {
					t.Fatal(err)
				}
				retirements := 0
				for _, event := range events() {
					if event.Event == tt.event && event.Token == old {
						retirements++
					}
				}
				if retirements != 1 {
					t.Fatalf("old terminal retired %d times across retry", retirements)
				}
			})
		}
	}
}
