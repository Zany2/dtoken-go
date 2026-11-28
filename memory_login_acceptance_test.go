package dtoken

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryBuilderLoginPersistence checks effective configuration against actual records and deadlines. TestMemoryBuilderLoginPersistence 根据实际记录与截止时间验证构建配置生效。
func TestMemoryBuilderLoginPersistence(t *testing.T) {
	for _, tc := range []struct {
		name           string
		timeout        int64
		override       time.Duration
		active         int64
		dynamic        bool
		activeOverride time.Duration
		wantTTL        time.Duration
		wantPolicy     int64
	}{
		{"finite", 300, 0, -1, false, 0, 5 * time.Minute, 0},
		{"finite override", 300, 2 * time.Minute, -1, false, 0, 2 * time.Minute, 0},
		{"permanent", -1, 0, -1, false, 0, contract.TTLNoExpire, 0},
		{"permanent override", -1, 2 * time.Minute, -1, false, 0, 2 * time.Minute, 0},
		{"global activity", 300, 0, 60, false, 0, 5 * time.Minute, 0},
		{"dynamic inherited", 300, 0, 60, true, 0, 5 * time.Minute, 0},
		{"dynamic inherited disabled", 300, 0, -1, true, 0, 5 * time.Minute, 0},
		{"dynamic enabled", 300, 0, -1, true, 30 * time.Second, 5 * time.Minute, 30},
		{"dynamic disabled", 300, 0, 60, true, -1, 5 * time.Minute, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			pool := &memoryAcceptancePool{}
			builder := NewBuilder().Storage(storage).SetPool(pool).IsPrintBanner(false).IsLog(false).
				AutoRenew(false).RenewInterval(-1).IsShare(false).Timeout(tc.timeout).
				ActiveTimeout(tc.active).DynamicActiveTimeout(tc.dynamic)
			auth, err := builder.BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.runAll(); auth.Close() })
			// Subsequent builder changes must not alter the already constructed engine. 后续修改构建器不能改变已构建引擎。
			builder.Timeout(900).ActiveTimeout(900).DynamicActiveTimeout(!tc.dynamic)
			started := time.Now()
			token, err := auth.Login(ctx, LoginOptions{
				LoginID: "account", Token: "fixed-token", Device: "phone", DeviceID: "phone-1",
				Timeout: tc.override, ActiveTimeout: tc.activeOverride,
				Extra: map[string]any{"scope": "profile"}, TerminalExtra: map[string]any{"os": "android"},
			})
			if err != nil || token != "fixed-token" {
				t.Fatalf("Login = %q, %v", token, err)
			}
			cfg := auth.Config()
			namespace := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			keys, err := storage.Keys(ctx, namespace+"*")
			if err != nil {
				t.Fatal(err)
			}
			wantKeys := 4 // Primary, detail, Extra and Session. 主记录、详情、扩展与会话。
			if tc.active > 0 || tc.dynamic {
				wantKeys++
			}
			if len(keys) != wantKeys {
				t.Fatalf("stored keys = %v, want %d records", keys, wantKeys)
			}
			kinds := make(map[string]int)
			for _, key := range keys {
				kind, _, _ := strings.Cut(strings.TrimPrefix(key, namespace), ":")
				kinds[kind]++
				assertMemoryLifetime(t, storage, key, tc.wantTTL, started)
				value, err := storage.Get(ctx, key)
				if err != nil || value == nil {
					t.Fatalf("Get(%s) = %v, %v", key, value, err)
				}
				if kind == "token-extra" {
					var extra map[string]any
					decodeMemoryJSON(t, value, &extra)
					if !reflect.DeepEqual(extra, map[string]any{"scope": "profile"}) {
						t.Fatalf("stored Extra = %v", extra)
					}
				}
				if kind == "active" {
					parts := strings.Split(fmt.Sprint(value), ",")
					at, parseErr := strconv.ParseInt(parts[0], 10, 64)
					if parseErr != nil || at < started.Unix() || at > time.Now().Unix() {
						t.Fatalf("stored activity = %v", value)
					}
					if tc.wantPolicy == 0 && len(parts) != 1 || tc.wantPolicy != 0 && (len(parts) != 2 || parts[1] != strconv.FormatInt(tc.wantPolicy, 10)) {
						t.Fatalf("stored activity policy = %v, want %d", value, tc.wantPolicy)
					}
				}
			}
			for _, kind := range []string{"token", "token-detail", "token-extra", "session"} {
				if kinds[kind] != 1 {
					t.Fatalf("record counts = %v", kinds)
				}
			}
			value, err := storage.Get(ctx, namespace+"session:account")
			if err != nil {
				t.Fatal(err)
			}
			var session contract.Session
			decodeMemoryJSON(t, value, &session)
			if session.LoginID != "account" || session.AuthType != cfg.AuthType || session.HistoryTerminalCount != 1 || len(session.TerminalInfos) != 1 {
				t.Fatalf("stored Session = %+v", session)
			}
			terminal := session.TerminalInfos[0]
			if terminal.Token != token || terminal.LoginID != "account" || terminal.Device != "phone" || terminal.DeviceID != "phone-1" || terminal.Index != 1 || terminal.Extra["os"] != "android" {
				t.Fatalf("stored terminal = %+v", terminal)
			}
			info, err := auth.GetTokenInfo(ctx, token)
			wantSeconds := int64(tc.wantTTL / time.Second)
			if tc.wantTTL == contract.TTLNoExpire {
				wantSeconds = -1
			}
			if err != nil || info == nil {
				t.Fatalf("GetTokenInfo = %+v, %v", info, err)
			}
			if info.LoginID != "account" || info.AuthType != cfg.AuthType || info.Timeout != wantSeconds || info.ActiveTimeout != tc.wantPolicy || info.Extra["scope"] != "profile" {
				t.Fatalf("TokenInfo = %+v", info)
			}
			if err := auth.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			pool.runAll()
			// Expire through the real adapter; leftover details must not authorize access. 通过真实适配器使主记录过期，残留详情不能放行。
			if err := storage.Expire(ctx, namespace+"token:"+token, 0); err != nil {
				t.Fatal(err)
			}
			if auth.IsLogin(ctx, token) || !errors.Is(auth.CheckLogin(ctx, token), derror.ErrInvalidToken) {
				t.Fatal("expired primary record still authorizes access")
			}
		})
	}
}

// TestMemoryBuilderLoginPolicies checks sharing and concurrency policies through stored terminal membership. TestMemoryBuilderLoginPolicies 通过持久化终端归属验证共享及并发配置。
func TestMemoryBuilderLoginPolicies(t *testing.T) {
	allow, deny := true, false
	for _, tc := range []struct {
		name           string
		configure      func(*Builder) *Builder
		second         LoginOptions
		wantShared     bool
		wantCount      int
		wantFirstError error
		wantLoginError error
	}{
		{"shared", func(b *Builder) *Builder { return b.IsShare(true) }, LoginOptions{}, true, 1, nil, nil},
		{"independent", func(b *Builder) *Builder { return b.IsShare(false) }, LoginOptions{}, false, 2, nil, nil},
		{"replace old", func(b *Builder) *Builder { return b.IsConcurrent(false) }, LoginOptions{}, false, 1, derror.ErrTokenReplaced, nil},
		{"reject new", func(b *Builder) *Builder {
			return b.IsConcurrent(false).ReplacedLoginExitMode(config.ReplacedLoginExitModeNewDevice)
		}, LoginOptions{}, false, 1, nil, derror.ErrLoginLimitExceeded},
		{"overflow logout", func(b *Builder) *Builder { return b.MaxLoginCount(1).OverflowLogoutMode(config.LogoutModeLogout) }, LoginOptions{}, false, 1, derror.ErrInvalidToken, nil},
		{"override sharing", func(b *Builder) *Builder { return b.IsShare(true) }, LoginOptions{IsShare: &deny}, false, 2, nil, nil},
		{"override concurrency", func(b *Builder) *Builder { return b.IsConcurrent(false) }, LoginOptions{IsConcurrent: &allow}, false, 2, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			builder := NewBuilder().Storage(storage).IsPrintBanner(false).IsLog(false).
				AutoRenew(false).ActiveTimeout(-1).RenewInterval(-1).Timeout(300).
				IsShare(false).IsConcurrent(true).ConcurrencyScope(config.ConcurrencyScopeAccount)
			auth, err := tc.configure(builder).BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(auth.Close)
			first, err := auth.Login(ctx, LoginOptions{LoginID: "account", Device: "web", DeviceID: "browser"})
			if err != nil {
				t.Fatal(err)
			}
			cfg := auth.Config()
			namespace := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			before := captureMemoryNamespace(t, storage, namespace)
			opts := tc.second
			opts.LoginID, opts.Device, opts.DeviceID = "account", "web", "browser"
			second, err := auth.Login(ctx, opts)
			if !errors.Is(err, tc.wantLoginError) {
				t.Fatalf("second Login error = %v, want %v", err, tc.wantLoginError)
			}
			if tc.wantLoginError != nil {
				if second != "" {
					t.Fatal("rejected login returned a token")
				}
				assertMemoryNamespaceUnchanged(t, storage, namespace, before)
			} else if second == "" || (first == second) != tc.wantShared || !auth.IsLogin(ctx, second) {
				t.Fatalf("first/second tokens = %q/%q, want shared=%v and valid second token", first, second, tc.wantShared)
			}
			if err := auth.CheckLogin(ctx, first); !errors.Is(err, tc.wantFirstError) {
				t.Fatalf("first CheckLogin = %v, want %v", err, tc.wantFirstError)
			}
			value, err := storage.Get(ctx, namespace+"session:account")
			if err != nil {
				t.Fatal(err)
			}
			var session contract.Session
			decodeMemoryJSON(t, value, &session)
			if len(session.TerminalInfos) != tc.wantCount {
				t.Fatalf("stored terminals = %+v, want %d", session.TerminalInfos, tc.wantCount)
			}
			seen := make(map[string]bool)
			for _, terminal := range session.TerminalInfos {
				if seen[terminal.Token] || terminal.LoginID != "account" || terminal.Device != "web" || terminal.DeviceID != "browser" {
					t.Fatalf("invalid stored terminal = %+v", terminal)
				}
				seen[terminal.Token] = true
			}
			if seen[first] != (tc.wantFirstError == nil) || second != "" && !seen[second] {
				t.Fatalf("terminal membership = %v", seen)
			}
			assertMemoryLifetime(t, storage, namespace+"session:account", 5*time.Minute, before.at)
		})
	}
}

// assertMemoryLifetime checks persisted TTL against the operation's time window. assertMemoryLifetime 根据操作时间窗口校验实际持久化 TTL。
func assertMemoryLifetime(t *testing.T, storage contract.Storage, key string, want time.Duration, started time.Time) {
	t.Helper()
	ttl, err := storage.TTL(context.Background(), key)
	if err != nil || want == contract.TTLNoExpire && ttl != want || want > 0 && (ttl <= 0 || ttl > want || ttl < want-time.Since(started)-time.Second) {
		t.Fatalf("TTL(%s) = %v, %v, want %v within elapsed time", key, ttl, err, want)
	}
}

// decodeMemoryJSON inspects persisted JSON independently of the public read facade. decodeMemoryJSON 独立于公开读取门面检查持久化 JSON。
func decodeMemoryJSON(t *testing.T, value any, target any) {
	t.Helper()
	data, ok := value.([]byte)
	if !ok {
		t.Fatalf("stored JSON type = %T, want []byte", value)
	}
	if err := json.Unmarshal(data, target); err != nil {
		t.Fatal(err)
	}
}

// memoryAcceptancePool holds accepted tasks until the test explicitly drains them. memoryAcceptancePool 保留已接收任务，直到测试显式执行。
type memoryAcceptancePool struct {
	mu    sync.Mutex
	tasks []func()
}

// Submit queues a task without executing it on the caller's stack. Submit 排队任务，不在调用栈内执行。
func (p *memoryAcceptancePool) Submit(task func()) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, task)
	return nil
}

// Stop drains remaining test tasks. Stop 执行剩余测试任务。
func (p *memoryAcceptancePool) Stop() { p.runAll() }

// Stats reports the number of accepted pending tasks. Stats 返回已接收的待执行任务数。
func (p *memoryAcceptancePool) Stats() (int, int, float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.tasks), 1, 0
}

// runAll completes queued work before assertions or manager shutdown. runAll 在断言或关闭管理器前完成排队工作。
func (p *memoryAcceptancePool) runAll() {
	p.mu.Lock()
	tasks := p.tasks
	p.tasks = nil
	p.mu.Unlock()
	for _, task := range tasks {
		task()
	}
}
