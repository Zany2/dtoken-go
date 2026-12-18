package engine

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// storeTestTokenRecord publishes deliberately mutable test fixtures without production validation. storeTestTokenRecord 发布可刻意修改的测试数据，不执行生产校验。
func storeTestTokenRecord(ctx context.Context, m *Manager, token string, record *tokenRecord, ttl time.Duration) error {
	if err := m.storage.Set(ctx, m.getTokenDetailKey(record.AccessID), encodeTokenRecord(record), ttl); err != nil {
		return err
	}
	return m.storage.Set(ctx, m.getTokenKey(token), encodeTokenMapping(record), ttl)
}

// updateTestTokenRecord preserves a fixture's remaining lifetime when replacing its generation or details. updateTestTokenRecord 替换测试数据代次或详情时保留剩余有效期。
func updateTestTokenRecord(ctx context.Context, m *Manager, token string, record *tokenRecord) error {
	ttl, err := m.storage.TTL(ctx, m.getTokenKey(token))
	if err != nil {
		return err
	}
	if ttl == adapter.TTLNotFound {
		return derror.ErrKeyNotFound
	}
	return storeTestTokenRecord(ctx, m, token, record, ttl)
}

// TestBasicChecksNeverLoadTokenDetails checks all lightweight entrances even when detail storage fails. TestBasicChecksNeverLoadTokenDetails 验证详情存储故障也不影响所有轻量入口。
func TestBasicChecksNeverLoadTokenDetails(t *testing.T) {
	ctx := context.Background()
	for _, active := range []bool{false, true} {
		for _, fallback := range []bool{false, true} {
			t.Run(testBoolName(active)+"/"+testBoolName(fallback), func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					if active {
						cfg.ActiveTimeout = 60
					}
				})
				token, err := m.Login(ctx, "mapping-only", "web")
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				detailKey := m.getTokenDetailKey(record.AccessID)
				counted := &managerGetCountingStorage{Storage: &managerSessionReadErrorStorage{Storage: m.storage, key: detailKey}}
				m.storage = counted
				pool := &managerQueuedMaintenancePool{}
				if !fallback {
					m.pool = pool
					t.Cleanup(pool.runAll)
				}
				if !m.IsLogin(ctx, token) {
					t.Fatal("valid mapping rejected")
				}
				if err := m.CheckLogin(ctx, token); err != nil {
					t.Fatal(err)
				}
				if id, err := m.GetLoginID(ctx, token); err != nil || id != "mapping-only" {
					t.Fatalf("identity = %q, %v", id, err)
				}
				if _, err := CheckTokenAccess(ctx, m, token, nil, nil, false, false); err != nil {
					t.Fatal(err)
				}
				if counted.getCount(detailKey) != 0 || counted.getCount(m.getSessionKey("mapping-only")) != 0 {
					t.Fatal("basic checks loaded details or session")
				}
				if !fallback || !active {
					wantActive := 0
					if active {
						wantActive = 4
					}
					if counted.getCount(m.getTokenKey(token)) != 4 || counted.getCount(m.getActiveKey(token)) != wantActive {
						t.Fatal("unexpected foreground storage reads")
					}
				}
				if _, err := m.GetTokenInfo(ctx, token); !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("detail query hid failure: %v", err)
				}
			})
		}
	}
}

func testBoolName(value bool) string {
	if value {
		return "enabled"
	}
	return "disabled"
}

// TestMappingActiveOverrides checks token-specific enable and disable independently of the global policy. TestMappingActiveOverrides 验证单个 Token 可独立于全局策略启用或禁用活跃检测。
func TestMappingActiveOverrides(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		global   int64
		override time.Duration
		checks   bool
	}{
		{"inherit disabled", -1, 0, false},
		{"inherit enabled", 60, 0, true},
		{"enable override", -1, 30 * time.Second, true},
		{"disable override", 60, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = tc.global; cfg.DynamicActiveTimeout = true })
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "overrides", ActiveTimeout: tc.override})
			if err != nil {
				t.Fatal(err)
			}
			pool := &managerQueuedMaintenancePool{}
			m.pool = pool
			t.Cleanup(pool.runAll)
			if err := m.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			pool.runAll()
			if err := m.storage.Delete(ctx, m.getActiveKey(token)); err != nil {
				t.Fatal(err)
			}
			err = m.CheckLogin(ctx, token)
			if !errors.Is(err, derror.ErrInvalidToken) {
				t.Fatalf("missing activity = %v", err)
			}
			if !tc.checks {
				return
			}
			at := time.Now().Add(-2 * time.Minute).Unix()
			if err := m.storage.Set(ctx, m.getActiveKey(token), encodeActiveValue(at, m.activeTimeoutToSeconds(tc.override)), time.Hour); err != nil {
				t.Fatal(err)
			}
			if err := m.CheckLogin(ctx, token); !errors.Is(err, derror.ErrActiveTimeout) {
				t.Fatalf("expired activity = %v", err)
			}
			// Cleanup follows the result and leaves a stable timeout marker. 清理在结果之后执行，保存稳定超时标记。
			pool.runAll()
			value, err := m.storage.Get(ctx, m.getTokenKey(token))
			if err != nil || value != string(TokenStateActiveTimeout) {
				t.Fatalf("timeout state = %v, %v", value, err)
			}
		})
	}
}

// TestBasicLoginFailurePaths checks error precedence, reads and task admission across basic checks. TestBasicLoginFailurePaths 验证各基础校验入口的错误优先级、读取次数与任务提交。
func TestBasicLoginFailurePaths(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) {
		cfg.AutoRenew = true
		cfg.DynamicActiveTimeout = true
	})
	token, err := m.Login(ctx, "basic-failures")
	if err != nil {
		t.Fatal(err)
	}
	primary, activity := m.getTokenKey(token), m.getActiveKey(token)
	if err := m.storage.Set(ctx, activity, 123.5, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := m.storage.Set(ctx, m.getTokenKey("kicked"), []byte(TokenStateKickOut), time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := m.storage.Set(ctx, m.getTokenKey("revoked"), tokenRevokedPrefix+"batch:owner", time.Hour); err != nil {
		t.Fatal(err)
	}

	base := m.storage
	both := map[string]int{primary: 4, activity: 4}
	for _, tc := range []struct {
		name, token, failKey string
		want                 error
		gets                 map[string]int
	}{
		{"empty", "", "", derror.ErrInvalidToken, nil},
		{"missing", "missing", "", derror.ErrInvalidToken, map[string]int{m.getTokenKey("missing"): 4}},
		{"kicked", "kicked", m.getActiveKey("kicked"), derror.ErrTokenKickout, map[string]int{m.getTokenKey("kicked"): 4}},
		{"revoked", "revoked", m.getActiveKey("revoked"), derror.ErrInvalidToken, map[string]int{m.getTokenKey("revoked"): 4}},
		{"primary unavailable", token, primary, derror.ErrStorageUnavailable, map[string]int{primary: 4}},
		{"activity unavailable", token, activity, derror.ErrStorageUnavailable, both},
		{"malformed activity", token, "", derror.ErrInvalidToken, both},
		{"closed manager", token, "", derror.ErrManagerNotFound, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int), failGetKey: tc.failKey}
			mgr := m
			if tc.want == derror.ErrManagerNotFound {
				mgr = newTestManager(t, nil)
				BeginClose(mgr)
			}
			pool := &managerQueuedMaintenancePool{}
			mgr.storage, mgr.pool = storage, pool
			t.Cleanup(pool.runAll)
			if mgr.IsLogin(ctx, tc.token) {
				t.Fatal("IsLogin accepted an invalid credential")
			}
			if err := mgr.CheckLogin(ctx, tc.token); !errors.Is(err, tc.want) {
				t.Fatalf("CheckLogin = %v, want %v", err, tc.want)
			}
			if id, err := mgr.GetLoginID(ctx, tc.token); id != "" || !errors.Is(err, tc.want) {
				t.Fatalf("GetLoginID = %q, %v, want empty ID and %v", id, err, tc.want)
			}
			if id, err := CheckTokenAccess(ctx, mgr, tc.token, nil, nil, false, false); id != "" || !errors.Is(err, tc.want) {
				t.Fatalf("CheckTokenAccess = %q, %v, want empty ID and %v", id, err, tc.want)
			}
			if !maps.Equal(storage.gets, tc.gets) || pool.taskCount() != 0 {
				t.Fatalf("reads = %v, tasks = %d, want %v and no tasks", storage.gets, pool.taskCount(), tc.gets)
			}
		})
	}
}

// TestMappingStatesAndReservedLoginIDs checks byte markers and keeps account IDs distinct from states. TestMappingStatesAndReservedLoginIDs 验证字节状态标记且账号 ID 不与状态混淆。
func TestMappingStatesAndReservedLoginIDs(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, nil)
	for _, id := range []string{"KICK_OUT", "LOGOUT", "user\nwith:separator"} {
		token, err := m.Login(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := m.GetLoginID(ctx, token); err != nil || got != id {
			t.Fatalf("identity = %q, %v", got, err)
		}
	}
	for _, tc := range []struct {
		value any
		want  error
	}{
		{"", derror.ErrInvalidToken},
		{[]byte(TokenStateKickOut), derror.ErrTokenKickout},
		{string(TokenStateReplaced), derror.ErrTokenReplaced},
		{[]byte(TokenStateLogout), derror.ErrInvalidToken},
		{string(TokenStateActiveTimeout), derror.ErrActiveTimeout},
		{"dtg:v1::owner", derror.ErrInvalidToken},
		{"dtg:v1:batch:", derror.ErrInvalidToken},
		{"dtg:v1:batch\nowner", derror.ErrInvalidToken},
		{"dtg:v1:batch\ntenant:owner", derror.ErrInvalidToken},
		{"dtg:v9:batch:owner", derror.ErrInvalidToken},
		{"dtg:d:v1:batch:owner", derror.ErrInvalidToken},
		{[]byte("dtg:r:v1:batch:owner"), derror.ErrInvalidToken},
		{"dtm:2:batch\nowner", derror.ErrInvalidToken},
		{"dtk:2:old", derror.ErrInvalidToken},
		{"dtm:1:a:missing-owner", derror.ErrInvalidToken},
		{[]byte("dtm:1:r:batch\nowner"), derror.ErrInvalidToken},
		{"dtm:1:x:batch\nowner", derror.ErrInvalidToken},
		{"dtm:1:i:\nowner", derror.ErrInvalidToken},
		{"dtm:1:n:batch\n", derror.ErrInvalidToken},
		{"dtm:2:\nowner", derror.ErrInvalidToken},
		{"dtm:2:batch\n", derror.ErrInvalidToken},
		{"dtm:2:missing-separator", derror.ErrInvalidToken},
		{[]byte("dtr:1:batch\nowner"), derror.ErrInvalidToken},
	} {
		if err := m.storage.Set(ctx, m.getTokenKey("state"), tc.value, time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := m.CheckLogin(ctx, "state"); !errors.Is(err, tc.want) {
			t.Fatalf("state %v = %v, want %v", tc.value, err, tc.want)
		}
	}
}

// TestDeferredTimeoutCleanupPreservesTokenReuse checks the invalid result is lightweight and old cleanup cannot retire a new login. TestDeferredTimeoutCleanupPreservesTokenReuse 验证无效结果保持轻量且旧清理不会下线新登录。
func TestDeferredTimeoutCleanupPreservesTokenReuse(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 30; cfg.IsShare = false })
	opts := LoginOptions{LoginID: "timeout-reuse", Token: "reused-token", Device: "web"}
	token, err := m.LoginWithOptions(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	old, err := m.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.storage.Set(ctx, m.getActiveKey(token), time.Now().Add(-time.Minute).Unix(), time.Hour); err != nil {
		t.Fatal(err)
	}
	pool := &managerQueuedMaintenancePool{}
	m.pool = pool
	t.Cleanup(pool.runAll)
	counted := &managerGetCountingStorage{Storage: m.storage}
	m.storage = counted
	if err := m.CheckLogin(ctx, token); !errors.Is(err, derror.ErrActiveTimeout) {
		t.Fatalf("timeout = %v", err)
	}
	if counted.getCount(m.getTokenDetailKey(old.AccessID)) != 0 || counted.getCount(m.getSessionKey(opts.LoginID)) != 0 || pool.taskCount() != 1 {
		t.Fatal("timeout decoded details or failed to defer cleanup")
	}
	if err := m.storage.Delete(ctx, m.getTokenKey(token)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoginWithOptions(ctx, opts); err != nil {
		t.Fatal(err)
	}
	current, err := m.getTokenRecord(ctx, token)
	if err != nil || current.AccessID == old.AccessID {
		t.Fatalf("new lifecycle = %+v, %v", current, err)
	}
	pool.runAll()
	if err := m.CheckLogin(ctx, token); err != nil {
		t.Fatalf("old cleanup retired new login: %v", err)
	}
}

// TestDeferredTimeoutCleanupFlushesMergedActivity retains activity accepted while an obsolete timeout cleanup was queued. TestDeferredTimeoutCleanupFlushesMergedActivity 保留过时超时清理排队期间接收到的有效活跃时间。
func TestDeferredTimeoutCleanupFlushesMergedActivity(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) { cfg.ActiveTimeout = 60 })
	token, err := m.Login(ctx, "cleanup-activity")
	if err != nil {
		t.Fatal(err)
	}
	pool := &managerQueuedMaintenancePool{}
	m.pool = pool
	t.Cleanup(pool.runAll)
	key := m.getActiveKey(token)
	if err := m.storage.Set(ctx, key, time.Now().Add(-2*time.Minute).Unix(), time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckLogin(ctx, token); !errors.Is(err, derror.ErrActiveTimeout) {
		t.Fatal(err)
	}
	refreshed := time.Now().Add(-10 * time.Second).Unix()
	if err := m.storage.Set(ctx, key, refreshed, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := m.CheckLogin(ctx, token); err != nil {
		t.Fatal(err)
	}
	if pool.taskCount() != 1 {
		t.Fatal("expected merged activity")
	}
	pool.runAll()
	value, err := m.storage.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	at, _, err := decodeActiveValue(value)
	if err != nil || at <= refreshed {
		t.Fatalf("merged activity lost: %v, %v", value, err)
	}
}

// TestTokenMappingV1 checks the wire format and unambiguous separation of account and lifecycle IDs. TestTokenMappingV1 验证存储格式及账号与登录批次的无歧义分隔。
func TestTokenMappingV1(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, nil)
	record := tokenRecord{TokenInfo: TokenInfo{AuthType: m.config.AuthType, LoginID: "tenant:10086", Timeout: 3600}, AccessID: "8f6a92bc", TerminalIndex: 1}
	if err := m.saveTokenRecord(ctx, "example", &record, time.Hour); err != nil {
		t.Fatal(err)
	}
	raw, err := m.storage.Get(ctx, m.getTokenKey("example"))
	if err != nil || raw != "dtg:v1:8f6a92bc:tenant:10086" {
		t.Fatalf("primary = %v, %v", raw, err)
	}
	if id, err := m.GetLoginID(ctx, "example"); err != nil || id != record.LoginID {
		t.Fatalf("login ID = %q, %v", id, err)
	}
	record.Revoked = true
	if got := encodeTokenMapping(&record); got != "dtg:r:v1:8f6a92bc:tenant:10086" {
		t.Fatalf("revoked = %q", got)
	}
	for _, id := range []string{"a:b", "a\nb"} {
		record.AccessID = id
		if err := m.saveTokenRecord(ctx, "invalid", &record, time.Hour); !errors.Is(err, derror.ErrInvalidToken) ||
			m.storage.Exists(ctx, m.getTokenKey("invalid")) || m.storage.Exists(ctx, m.getTokenDetailKey(id)) {
			t.Fatalf("invalid access ID %q reached storage, err=%v", id, err)
		}
	}
}

// TestMappingIdentityMatchesEncoding keeps identity and revocation independent of activity policy. TestMappingIdentityMatchesEncoding 保证身份和撤销状态独立于活跃策略。
func TestMappingIdentityMatchesEncoding(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		for _, timeout := range []int64{-1, 0, 30} {
			record := tokenRecord{TokenInfo: TokenInfo{LoginID: "owner\nwith:separator", ActiveTimeout: timeout}, AccessID: "lifecycle", Revoked: revoked}
			mapping, err := readTokenMapping(encodeTokenMapping(&record))
			if err != nil || mapping.revoked != record.Revoked || mapping.accessID != record.AccessID || mapping.loginID != record.LoginID {
				t.Fatalf("mapping round trip = %+v, %v", mapping, err)
			}
		}
	}
}

// TestSharedActivityWriterPreservesLifetimeModes checks unchanged TTL, finite renewal and permanent renewal through the shared loop. TestSharedActivityWriterPreservesLifetimeModes 验证共用循环保留 TTL、有限续期及永久续期的区别。
func TestSharedActivityWriterPreservesLifetimeModes(t *testing.T) {
	ctx := context.Background()
	finite, permanent := time.Hour, time.Duration(0)
	for _, tc := range []struct {
		name       string
		expiration *time.Duration
	}{
		{"preserve", nil}, {"finite", &finite}, {"permanent", &permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(t, nil)
			const token = "activity-writer"
			key := m.getActiveKey(token)
			if err := m.storage.Set(ctx, key, int64(100), time.Minute); err != nil {
				t.Fatal(err)
			}
			record := tokenRecord{TokenInfo: TokenInfo{LoginID: "owner"}, AccessID: "generation"}
			generation, ok := m.beginLoginMaintenance(token, record.loginIdentity(), 200, false)
			if !ok {
				t.Fatal("maintenance reservation failed")
			}
			unlock := m.lockLoginWrite(record.LoginID)
			err := m.writeLoginActivityLocked(ctx, token, generation, 30, 250, tc.expiration)
			unlock()
			if err != nil {
				t.Fatal(err)
			}
			value, err := m.storage.Get(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			at, timeout, err := decodeActiveValue(value)
			if err != nil || at != 250 || timeout != 30 || m.isLoginMaintenanceCurrent(token, generation) {
				t.Fatalf("activity = %v, %v", value, err)
			}
			ttl, err := m.storage.TTL(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "preserve":
				if ttl <= 0 || ttl > time.Minute {
					t.Fatalf("preserved TTL = %v", ttl)
				}
			case "finite":
				if ttl <= 59*time.Minute || ttl > time.Hour {
					t.Fatalf("renewed TTL = %v", ttl)
				}
			case "permanent":
				if ttl != adapter.TTLNoExpire {
					t.Fatalf("permanent TTL = %v", ttl)
				}
			}
		})
	}
}
