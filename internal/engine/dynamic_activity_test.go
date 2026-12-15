package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestDynamicActivityPolicyMatrix keeps basic, full-context and terminal checks on one policy. TestDynamicActivityPolicyMatrix 保证基础、完整上下文和终端校验使用同一策略。
func TestDynamicActivityPolicyMatrix(t *testing.T) {
	for _, tc := range []struct {
		name        string
		global      int64
		dynamic     bool
		override    time.Duration
		wantTimeout int64
	}{
		{"global disabled", -1, false, 0, 0},
		{"global enabled", 60, false, 0, 60},
		{"dynamic inherit disabled", -1, true, 0, 0},
		{"dynamic inherit enabled", 60, true, 0, 60},
		{"dynamic enable", -1, true, 30 * time.Second, 30},
		{"dynamic override", 60, true, 30 * time.Second, 30},
		{"dynamic disable", 60, true, -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = tc.global; cfg.DynamicActiveTimeout = tc.dynamic })
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "policy", ActiveTimeout: tc.override})
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			base := m.storage
			key := m.getActiveKey(token)
			readsActivity := tc.global > 0 || tc.dynamic
			if base.Exists(ctx, key) != readsActivity {
				t.Fatal("unexpected activity record presence")
			}
			if readsActivity {
				value, err := base.Get(ctx, key)
				_, override, decodeErr := decodeActiveValue(value)
				if err != nil || decodeErr != nil || override != m.activeTimeoutToSeconds(tc.override) {
					t.Fatalf("policy = %v, %v, %v", value, err, decodeErr)
				}
			}
			pool := &managerQueuedMaintenancePool{}
			m.pool = pool
			t.Cleanup(pool.runAll)
			counted := &managerGetCountingStorage{Storage: base}
			m.storage = counted
			if err := m.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			wantReads := 0
			if readsActivity {
				wantReads = 1
			}
			if counted.getCount(m.getTokenKey(token)) != 1 || counted.getCount(key) != wantReads || counted.getCount(m.getTokenDetailKey(record.AccessID)) != 0 {
				t.Fatal("basic validation read unrelated records")
			}
			pool.runAll()
			m.storage = base
			if readsActivity {
				if err := base.Set(ctx, key, encodeActiveValue(time.Now().Add(-2*time.Minute).Unix(), record.ActiveTimeout), time.Hour); err != nil {
					t.Fatal(err)
				}
			}
			_, timeout, expired, err := m.inspectLoginToken(ctx, token, nil, false)
			if err != nil || timeout != tc.wantTimeout || expired != (timeout > 0) {
				t.Fatalf("full validation = %d, %v, %v", timeout, expired, err)
			}
			alive, err := m.checkTerminalTokenAlive(ctx, token)
			if err != nil || alive != (tc.wantTimeout == 0) {
				t.Fatalf("terminal = %v, %v", alive, err)
			}
			err = m.CheckLogin(ctx, token)
			if tc.wantTimeout > 0 && !errors.Is(err, derror.ErrActiveTimeout) || tc.wantTimeout == 0 && err != nil {
				t.Fatalf("basic validation = %v", err)
			}
		})
	}
}

// TestDynamicActivityRejectsOverrideBeforeLoginSideEffects protects existing logins from invalid options. TestDynamicActivityRejectsOverrideBeforeLoginSideEffects 防止无效选项影响已有登录。
func TestDynamicActivityRejectsOverrideBeforeLoginSideEffects(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) { cfg.IsConcurrent = false })
	token, err := m.Login(ctx, "existing")
	if err != nil {
		t.Fatal(err)
	}
	for _, timeout := range []time.Duration{-1, time.Minute} {
		_, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "existing", ActiveTimeout: timeout})
		if !errors.Is(err, derror.ErrInvalidParam) {
			t.Fatalf("override accepted without opt-in: %v", err)
		}
		if !m.IsLogin(ctx, token) {
			t.Fatal("invalid login retired existing token")
		}
	}
}

// TestDynamicDisabledPolicySurvivesRenewal retains the policy key without treating it as user activity. TestDynamicDisabledPolicySurvivesRenewal 保留禁用策略键，不将续期视为用户活跃。
func TestDynamicDisabledPolicySurvivesRenewal(t *testing.T) {
	for _, operation := range []string{"auto", "manual", "forced"} {
		t.Run(operation, func(t *testing.T) {
			ctx := context.Background()
			m := newTestManager(t, func(cfg *config.Config) {
				cfg.DynamicActiveTimeout = true
				cfg.ActiveTimeout = 60
				cfg.Timeout = 600
				cfg.AutoRenew = true
				cfg.RenewMaxRefresh = 600
			})
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "disabled-policy", ActiveTimeout: -1})
			if err != nil {
				t.Fatal(err)
			}
			key := m.getActiveKey(token)
			before, err := m.storage.Get(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{key, m.getTokenKey(token)} {
				if err := m.storage.Expire(ctx, k, time.Minute); err != nil {
					t.Fatal(err)
				}
			}
			pool := &managerQueuedMaintenancePool{}
			m.pool = pool
			t.Cleanup(pool.runAll)
			switch operation {
			case "auto":
				err = m.CheckLogin(ctx, token)
			case "manual":
				err = m.RenewTimeout(ctx, token, 10*time.Minute)
			case "forced":
				err = m.LoginByToken(ctx, token)
			}
			if err != nil {
				t.Fatal(err)
			}
			pool.runAll()
			after, err := m.storage.Get(ctx, key)
			if err != nil || before != after {
				t.Fatalf("disabled policy timestamp changed: %v -> %v, %v", before, after, err)
			}
			if ttl, err := m.storage.TTL(ctx, key); err != nil || ttl <= time.Minute {
				t.Fatalf("policy TTL was not renewed: %v, %v", ttl, err)
			}
		})
	}
}

// TestDynamicActivityRefreshPreservesOverride checks rotation and configuration rejection before consumption. TestDynamicActivityRefreshPreservesOverride 验证轮换保留覆盖值以及配置不符时在消费前拒绝。
func TestDynamicActivityRefreshPreservesOverride(t *testing.T) {
	for _, override := range []time.Duration{-1, 0, 30 * time.Second} {
		ctx := context.Background()
		m := newTestManager(t, func(cfg *config.Config) { cfg.DynamicActiveTimeout = true })
		pair, err := m.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{LoginID: "rotation", ActiveTimeout: override}})
		if err != nil {
			t.Fatal(err)
		}
		if override != 0 {
			// Simulate an incompatible restart without consuming the credential. 模拟不兼容的重启配置，不能消费凭据。
			m.config.DynamicActiveTimeout = false
			if _, err := m.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidParam) {
				t.Fatalf("incompatible refresh = %v", err)
			}
			if !m.storage.Exists(ctx, m.getRefreshTokenKey(pair.RefreshToken)) {
				t.Fatal("incompatible refresh consumed credential")
			}
			m.config.DynamicActiveTimeout = true
		}
		next, err := m.RefreshToken(ctx, pair.RefreshToken)
		if err != nil {
			t.Fatal(err)
		}
		value, err := m.storage.Get(ctx, m.getActiveKey(next.AccessToken))
		_, duration, decodeErr := decodeActiveValue(value)
		if err != nil || decodeErr != nil || duration != m.activeTimeoutToSeconds(override) {
			t.Fatalf("rotated policy = %v, %v, %v", value, err, decodeErr)
		}
		if err := m.CheckLogin(ctx, next.AccessToken); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDynamicActivityMissingOrMalformedFailsAllChecks prevents partial policy records from granting access. TestDynamicActivityMissingOrMalformedFailsAllChecks 防止缺失或损坏策略记录放行。
func TestDynamicActivityMissingOrMalformedFailsAllChecks(t *testing.T) {
	for _, value := range []any{nil, "bad", "100,-2", "100,0", "-1,-1", "100,30,extra", -0.5, 123.5} {
		ctx := context.Background()
		m := newTestManager(t, func(cfg *config.Config) { cfg.DynamicActiveTimeout = true })
		token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "bad-policy", ActiveTimeout: -1})
		if err != nil {
			t.Fatal(err)
		}
		key := m.getActiveKey(token)
		if value == nil {
			err = m.storage.Delete(ctx, key)
		} else {
			err = m.storage.Set(ctx, key, value, time.Hour)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := m.CheckLogin(ctx, token); !errors.Is(err, derror.ErrInvalidToken) {
			t.Fatalf("basic accepted %v: %v", value, err)
		}
		if _, _, _, err := m.inspectLoginToken(ctx, token, nil, false); !errors.Is(err, derror.ErrInvalidToken) {
			t.Fatalf("full accepted %v: %v", value, err)
		}
		if alive, err := m.checkTerminalTokenAlive(ctx, token); err != nil || alive {
			t.Fatalf("terminal accepted %v: %v, %v", value, alive, err)
		}
	}
}

// TestDynamicActivitySurvivesSkippedRenewal isolates accepted activity from optional renewal failures and pool rejection. TestDynamicActivitySurvivesSkippedRenewal 将已接受的活跃更新与可选续期失败及池拒绝隔离。
func TestDynamicActivitySurvivesSkippedRenewal(t *testing.T) {
	for _, scenario := range []string{"detail failure", "device restriction", "rejected pool"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			m := newTestManager(t, func(cfg *config.Config) {
				cfg.Timeout = 600
				cfg.AutoRenew = true
				cfg.RenewMaxRefresh = 600
				cfg.DynamicActiveTimeout = true
			})
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "renew-isolation", Device: "web", ActiveTimeout: time.Minute})
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			base := m.storage
			key := m.getActiveKey(token)
			old := time.Now().Add(-10 * time.Second).Unix()
			if err := base.Set(ctx, key, encodeActiveValue(old, 60), time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := base.Expire(ctx, m.getTokenKey(token), time.Minute); err != nil {
				t.Fatal(err)
			}
			pool := &managerQueuedMaintenancePool{}
			m.pool = pool
			t.Cleanup(pool.runAll)
			switch scenario {
			case "detail failure":
				m.storage = &managerSessionReadErrorStorage{Storage: base, key: m.getTokenDetailKey(record.AccessID)}
			case "device restriction":
				if err := m.DisableDevice(ctx, record.LoginID, "web", time.Hour); err != nil {
					t.Fatal(err)
				}
			case "rejected pool":
				m.pool = managerSubmitErrorPool{}
			}
			if err := m.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			pool.runAll()
			value, err := base.Get(ctx, key)
			at, override, decodeErr := decodeActiveValue(value)
			if err != nil || decodeErr != nil || at <= old || override != 60 {
				t.Fatalf("lost activity: %v, %v, %v", value, err, decodeErr)
			}
			for _, k := range []string{key, m.getTokenKey(token)} {
				if ttl, err := base.TTL(ctx, k); err != nil || ttl <= 0 || ttl > time.Minute {
					t.Fatalf("skipped renewal changed TTL: %v, %v", ttl, err)
				}
			}
		})
	}
}

// TestActivityStorageFormats covers both raw timestamps and per-login policy values. TestActivityStorageFormats 覆盖原始时间戳和单次登录策略值。
func TestActivityStorageFormats(t *testing.T) {
	for _, v := range []any{int64(123), uint32(123), float32(123), float64(123), " 123 ", []byte("123")} {
		if at, override, err := decodeActiveValue(v); err != nil || at != 123 || override != 0 {
			t.Fatalf("decode(%v) = %d, %d, %v", v, at, override, err)
		}
	}
	for _, v := range []any{"123,-1", []byte("123,-1")} {
		if at, override, err := decodeActiveValue(v); err != nil || at != 123 || override != -1 {
			t.Fatalf("decode(%v) = %d, %d, %v", v, at, override, err)
		}
	}
	for _, v := range []any{true, false, float32(123.5), -0.5, 123.5, uint64(1) << 63} {
		if at, override, err := decodeActiveValue(v); !errors.Is(err, derror.ErrInvalidToken) || at != 0 || override != 0 {
			t.Fatalf("decode(%T %v) = %d, %d, %v", v, v, at, override, err)
		}
	}
}
