// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

type nonAtomicManagerStorage struct {
	adapter.Storage
}

// TestRefreshTokenRequiresIssuedLifetimes checks malformed policies cannot consume a credential or replace a login. TestRefreshTokenRequiresIssuedLifetimes 验证异常有效期不会消费刷新凭据或替换登录。
func TestRefreshTokenRequiresIssuedLifetimes(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                    string
		access, refresh, active int64
	}{
		{"missing access lifetime", 0, 60, 0},
		{"missing refresh lifetime", 60, 0, 0},
		{"invalid access lifetime", -2, 60, 0},
		{"invalid refresh lifetime", 60, -2, 0},
		{"invalid activity policy", 60, 60, -2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := newTestManager(t, nil)
			pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-lifetime", "web")
			if err != nil {
				t.Fatal(err)
			}
			record, err := mgr.getRefreshTokenInfo(ctx, pair.RefreshToken)
			if err != nil {
				t.Fatal(err)
			}
			record.AccessTTL, record.ExpiresIn, record.ActiveTTL = tc.access, tc.refresh, tc.active
			key := mgr.getRefreshTokenKey(pair.RefreshToken)
			if err := mgr.saveToStorage(ctx, key, record, time.Minute); err != nil {
				t.Fatal(err)
			}
			before := captureTerminalLifecycle(t, mgr, ctx, []string{
				key, mgr.getTokenRefreshKey(pair.AccessToken), mgr.getTokenKey(pair.AccessToken),
				mgr.getTokenDetailKey(record.AccessID), mgr.getSessionKey(pair.LoginID),
			})
			events := registerTerminalLifecycleEvents(mgr)
			if next, err := mgr.RefreshToken(ctx, pair.RefreshToken); next != nil || !errors.Is(err, derror.ErrInvalidRefreshToken) {
				t.Fatalf("rotation = %+v, %v", next, err)
			}
			if len(events()) != 0 {
				t.Fatal("invalid lifetime emitted lifecycle events")
			}
			assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
		})
	}
}

// TestManagerRefreshTokenFlow verifies login, rotation, and revocation. TestManagerRefreshTokenFlow 验证登录、轮换和撤销流程。
func TestManagerRefreshTokenFlow(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 120
	})

	pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{
		LoginOptions: LoginOptions{
			LoginID: "refresh-user",
			Device:  "web",
			Extra:   map[string]any{"trace": "login"},
		},
		RefreshTimeout: 2 * time.Minute,
	})
	if err != nil {
		t.Fatalf("LoginWithRefreshTokenOptions() error = %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || pair.AccessToken == pair.RefreshToken {
		t.Fatalf("token pair = %+v, want distinct non-empty tokens", pair)
	}
	if pair.LoginID != "refresh-user" || pair.Device != "web" {
		t.Fatalf("token pair subject = %s/%s, want refresh-user/web", pair.LoginID, pair.Device)
	}
	if pair.ExpiresIn <= 0 || pair.RefreshExpiresIn <= 0 {
		t.Fatalf("token pair ttl = %d/%d, want positive ttl", pair.ExpiresIn, pair.RefreshExpiresIn)
	}

	nextPair, err := mgr.RefreshToken(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	if nextPair.AccessToken == pair.AccessToken {
		t.Fatal("RefreshToken() returned the old access token")
	}
	if nextPair.RefreshToken == pair.RefreshToken {
		t.Fatal("RefreshToken() returned the old refresh token")
	}
	if _, err = mgr.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(old refresh token) error = %v, want ErrInvalidRefreshToken", err)
	}
	if err = mgr.CheckLogin(ctx, pair.AccessToken); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("CheckLogin(old access token) error = %v, want ErrInvalidToken", err)
	}
	if info, err := mgr.GetTokenInfo(ctx, nextPair.AccessToken); err != nil || info.Extra["trace"] != "login" {
		t.Fatalf("new access token extra = %+v, %v, want trace=login", info, err)
	}

	if err = mgr.RevokeRefreshToken(ctx, nextPair.RefreshToken); err != nil {
		t.Fatalf("RevokeRefreshToken() error = %v", err)
	}
	if err = mgr.CheckLogin(ctx, nextPair.AccessToken); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("CheckLogin(revoked access token) error = %v, want ErrInvalidToken", err)
	}
}

// TestManagerRevokeRefreshTokenInvalidatesDetachedAccessToken verifies revocation cleans an access mapping even when terminal metadata is stale. TestManagerRevokeRefreshTokenInvalidatesDetachedAccessToken 验证终端元数据过期时撤销刷新令牌仍会清理访问 Token 映射。
func TestManagerRevokeRefreshTokenInvalidatesDetachedAccessToken(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 120
		cfg.AutoRenew = false
	})

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-detached-revoke", "web", "browser")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}
	sess, err := mgr.GetSession(ctx, "refresh-detached-revoke")
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}
	if _, ok := sessionRemoveTerminalByToken(sess, pair.AccessToken); !ok {
		t.Fatal("removeTerminalByToken() did not find access token")
	}
	if err = mgr.saveToStorage(ctx, mgr.getSessionKey("refresh-detached-revoke"), *sess, mgr.getExpiration()); err != nil {
		t.Fatalf("saveToStorage(session) error = %v", err)
	}

	if err = mgr.RevokeRefreshToken(ctx, pair.RefreshToken); err != nil {
		t.Fatalf("RevokeRefreshToken() error = %v", err)
	}
	if err = mgr.CheckLogin(ctx, pair.AccessToken); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("CheckLogin(detached access token) error = %v, want ErrInvalidToken", err)
	}
	if ttl, ttlErr := mgr.GetRefreshTokenTTL(ctx, pair.RefreshToken); ttlErr != nil || ttl != -2 {
		t.Fatalf("GetRefreshTokenTTL() = %d, %v, want -2, nil", ttl, ttlErr)
	}
}

// TestManagerRefreshTokenAllowsExpiredAccessToken verifies refresh token is independent from access ttl. TestManagerRefreshTokenAllowsExpiredAccessToken 验证刷新令牌不依赖访问令牌有效期。
func TestManagerRefreshTokenAllowsExpiredAccessToken(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 1
		cfg.RefreshTokenTimeout = 60
	})

	pair, err := mgr.LoginWithRefreshToken(ctx, "expired-access-user", "app")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err = mgr.CheckLogin(ctx, pair.AccessToken); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("CheckLogin(expired access token) error = %v, want ErrInvalidToken", err)
	}

	nextPair, err := mgr.RefreshToken(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken(expired access token) error = %v", err)
	}
	if nextPair.AccessToken == "" || nextPair.RefreshToken == "" {
		t.Fatalf("RefreshToken() pair = %+v, want non-empty tokens", nextPair)
	}
	tokens, err := mgr.GetTokenValueListByLoginID(ctx, "expired-access-user")
	if err != nil {
		t.Fatalf("GetTokenValueListByLoginID() error = %v", err)
	}
	if len(tokens) != 1 || tokens[0] != nextPair.AccessToken {
		t.Fatalf("session tokens after refresh = %+v, want only new access token %q", tokens, nextPair.AccessToken)
	}
}

// TestManagerRefreshTokenReverseLookupTTLDoesNotExceedRefreshTTL verifies reverse mappings never outlive refresh tokens. TestManagerRefreshTokenReverseLookupTTLDoesNotExceedRefreshTTL 验证反向映射不会超过刷新令牌有效期。
func TestManagerRefreshTokenReverseLookupTTLDoesNotExceedRefreshTTL(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = config.NoLimit
		cfg.RefreshTokenTimeout = 60
		cfg.AutoRenew = false
	})

	pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{
		LoginOptions:   LoginOptions{LoginID: "refresh-reverse-ttl"},
		RefreshTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("LoginWithRefreshTokenOptions() error = %v", err)
	}
	reverseTTL, err := mgr.storage.TTL(ctx, mgr.getTokenRefreshKey(pair.AccessToken))
	if err != nil {
		t.Fatalf("TTL(reverse key) error = %v", err)
	}
	if reverseTTL <= 0 || reverseTTL > time.Minute {
		t.Fatalf("reverse TTL = %v, want positive and <= refresh ttl", reverseTTL)
	}
}

// TestManagerRefreshTokenBoundaries verifies invalid, ttl, revoke, and expiry behavior. TestManagerRefreshTokenBoundaries 验证刷新令牌非法值、TTL、撤销和过期行为。
func TestManagerRefreshTokenBoundaries(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 120
	})

	if _, err := mgr.RefreshToken(ctx, ""); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(empty) error = %v, want ErrInvalidRefreshToken", err)
	}
	if _, err := mgr.RefreshToken(ctx, "missing"); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(missing) error = %v, want ErrInvalidRefreshToken", err)
	}
	if _, err := mgr.GetRefreshTokenTTL(ctx, ""); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("GetRefreshTokenTTL(empty) error = %v, want ErrInvalidRefreshToken", err)
	}
	if ttl, err := mgr.GetRefreshTokenTTL(ctx, "missing"); err != nil || ttl != -2 {
		t.Fatalf("GetRefreshTokenTTL(missing) = %d, %v, want -2, nil", ttl, err)
	}
	if err := mgr.RevokeRefreshToken(ctx, "missing"); err != nil {
		t.Fatalf("RevokeRefreshToken(missing) error = %v, want nil", err)
	}

	pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{
		LoginOptions: LoginOptions{
			LoginID:  "refresh-boundary",
			Device:   "web",
			DeviceID: "browser-1",
			Extra:    map[string]any{"trace": "boundary"},
		},
		RefreshTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("LoginWithRefreshTokenOptions() error = %v", err)
	}
	ttl, err := mgr.GetRefreshTokenTTL(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("GetRefreshTokenTTL() error = %v", err)
	}
	if ttl <= 0 || ttl > 60 {
		t.Fatalf("GetRefreshTokenTTL() = %d, want 1..60", ttl)
	}

	nextPair, err := mgr.RefreshToken(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken() error = %v", err)
	}
	if nextPair.LoginID != "refresh-boundary" || nextPair.Device != "web" || nextPair.DeviceID != "browser-1" {
		t.Fatalf("RefreshToken() subject = %+v, want inherited subject", nextPair)
	}
	info, err := mgr.GetTokenInfo(ctx, nextPair.AccessToken)
	if err != nil {
		t.Fatalf("GetTokenInfo(refreshed) error = %v", err)
	}
	if info.Extra["trace"] != "boundary" {
		t.Fatalf("refreshed token extra = %+v, want trace=boundary", info.Extra)
	}
}

// TestManagerRefreshTokenRejectsMalformedInfo verifies malformed refresh metadata is handled safely. TestManagerRefreshTokenRejectsMalformedInfo 验证畸形刷新令牌元数据会被安全处理。
func TestManagerRefreshTokenRejectsMalformedInfo(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
	})

	malformedRefreshToken := "malformed-refresh"
	record := refreshTokenRecord{RefreshTokenInfo: RefreshTokenInfo{AuthType: mgr.config.AuthType, LoginID: "malformed-user", ExpiresIn: 60}, AccessID: "life"}
	if err := mgr.saveToStorage(ctx, mgr.getRefreshTokenKey(malformedRefreshToken), record, time.Minute); err != nil {
		t.Fatalf("save malformed refresh token error = %v", err)
	}
	if err := mgr.storage.Set(ctx, mgr.getTokenRefreshKey(""), malformedRefreshToken, time.Minute); err != nil {
		t.Fatalf("save empty access reverse key error = %v", err)
	}

	if _, err := mgr.RefreshToken(ctx, malformedRefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(malformed) error = %v, want ErrInvalidRefreshToken", err)
	}
	if err := mgr.RevokeRefreshToken(ctx, malformedRefreshToken); err != nil {
		t.Fatalf("RevokeRefreshToken(malformed) error = %v", err)
	}
	if !mgr.storage.Exists(ctx, mgr.getTokenRefreshKey("")) {
		t.Fatal("RevokeRefreshToken(malformed) deleted empty access reverse key")
	}
	if mgr.storage.Exists(ctx, mgr.getRefreshTokenKey(malformedRefreshToken)) {
		t.Fatal("RevokeRefreshToken(malformed) did not delete refresh token key")
	}
}

// TestRefreshTokenRequiresLifecycle rejects missing namespace and lifecycle bindings before rotation. TestRefreshTokenRequiresLifecycle 验证刷新前拒绝缺失命名空间或登录批次的凭据。
func TestRefreshTokenRequiresLifecycle(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout, cfg.RefreshTokenTimeout = 60, 120
	})
	pair, err := mgr.LoginWithRefreshToken(ctx, "account")
	if err != nil {
		t.Fatal(err)
	}
	record, err := mgr.getRefreshTokenInfo(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ authType, accessID string }{
		{"", record.AccessID}, {record.AuthType, ""}, {record.AuthType, "a:b"},
	} {
		invalid := *record
		invalid.AuthType, invalid.AccessID = tc.authType, tc.accessID
		if err := mgr.saveToStorage(ctx, mgr.getRefreshTokenKey(pair.RefreshToken), invalid, time.Minute); err != nil {
			t.Fatal(err)
		}
		if next, err := mgr.RefreshToken(ctx, pair.RefreshToken); next != nil || !errors.Is(err, derror.ErrInvalidRefreshToken) {
			t.Fatalf("rotation with invalid identity = %v, %v", next, err)
		}
		if !mgr.IsLogin(ctx, pair.AccessToken) {
			t.Fatal("invalid refresh retired the active login")
		}
	}
}

// TestManagerRefreshTokenCleanupIgnoresCorruptReverseLookup verifies cleanup tolerates malformed reverse mappings. TestManagerRefreshTokenCleanupIgnoresCorruptReverseLookup 验证清理流程能够容忍损坏的反向映射。
func TestManagerRefreshTokenCleanupIgnoresCorruptReverseLookup(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
	})

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-corrupt-reverse", "web")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}
	if err = mgr.storage.Set(ctx, mgr.getTokenRefreshKey(pair.AccessToken), 12345, time.Minute); err != nil {
		t.Fatalf("Set(corrupt reverse key) error = %v", err)
	}
	if err = mgr.Logout(ctx, pair.AccessToken); err != nil {
		t.Fatalf("Logout() with corrupt reverse key error = %v", err)
	}
	if mgr.storage.Exists(ctx, mgr.getTokenRefreshKey(pair.AccessToken)) {
		t.Fatal("corrupt reverse key still exists after cleanup")
	}
}

// TestManagerRefreshTokenExpires verifies expired refresh tokens cannot rotate. TestManagerRefreshTokenExpires 验证过期刷新令牌不能轮换。
func TestManagerRefreshTokenExpires(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
	})

	pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{
		LoginOptions:   LoginOptions{LoginID: "refresh-expiring"},
		RefreshTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("LoginWithRefreshTokenOptions() error = %v", err)
	}

	// Expire an issued credential so setup latency cannot consume the tested lifetime. 先完成签发再缩短有效期，避免准备阶段耗尽待测生命周期。
	if err = mgr.storage.Expire(ctx, mgr.getRefreshTokenKey(pair.RefreshToken), 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if _, err = mgr.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(expired) error = %v, want ErrInvalidRefreshToken", err)
	}
	if ttl, err := mgr.GetRefreshTokenTTL(ctx, pair.RefreshToken); err != nil || ttl != -2 {
		t.Fatalf("GetRefreshTokenTTL(expired) = %d, %v, want -2, nil", ttl, err)
	}
	if !mgr.IsLogin(ctx, pair.AccessToken) {
		t.Fatal("refresh expiry invalidated the independently valid access token")
	}
}

// TestManagerRefreshTokenLoginDoesNotShareAccessToken verifies refresh-token login always gets an independent access token. TestManagerRefreshTokenLoginDoesNotShareAccessToken 验证刷新令牌登录不会共享 access token。
func TestManagerRefreshTokenLoginDoesNotShareAccessToken(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
		cfg.IsShare = true
	})

	first, err := mgr.LoginWithRefreshToken(ctx, "refresh-share", "web", "browser")
	if err != nil {
		t.Fatalf("first LoginWithRefreshToken() error = %v", err)
	}
	second, err := mgr.LoginWithRefreshToken(ctx, "refresh-share", "web", "browser")
	if err != nil {
		t.Fatalf("second LoginWithRefreshToken() error = %v", err)
	}
	if second.AccessToken == first.AccessToken {
		t.Fatalf("second access token = %q, want independent token", second.AccessToken)
	}
	if _, err = mgr.RefreshToken(ctx, first.RefreshToken); err != nil {
		t.Fatalf("RefreshToken(first refresh token) error = %v", err)
	}
	if _, err = mgr.RefreshToken(ctx, second.RefreshToken); err != nil {
		t.Fatalf("RefreshToken(second refresh token) error = %v", err)
	}
}

// TestManagerRefreshTokenSupportsNonAtomicStorage verifies basic storage uses the serialized fallback. TestManagerRefreshTokenSupportsNonAtomicStorage 验证基础存储使用串行化回退逻辑。
func TestManagerRefreshTokenSupportsNonAtomicStorage(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
	})
	baseStorage := requireManagerTestStorage(t, mgr)
	mgr.storage = nonAtomicManagerStorage{Storage: baseStorage}

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-non-atomic", "web")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken(non-atomic storage) error = %v", err)
	}
	nextPair, err := mgr.RefreshToken(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("RefreshToken(non-atomic storage) error = %v", err)
	}
	if _, err = mgr.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
		t.Fatalf("RefreshToken(replayed non-atomic token) error = %v, want ErrInvalidRefreshToken", err)
	}
	if err = mgr.CheckLogin(ctx, pair.AccessToken); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("CheckLogin(old access token) error = %v, want ErrInvalidToken", err)
	}
	if err = mgr.CheckLogin(ctx, nextPair.AccessToken); err != nil {
		t.Fatalf("CheckLogin(new access token) error = %v", err)
	}
}

// TestManagerConcurrentRefreshTokenFallbackConsumesOnce verifies local replay protection without AtomicStorage. TestManagerConcurrentRefreshTokenFallbackConsumesOnce 验证缺少 AtomicStorage 时的本地并发重放保护。
func TestManagerConcurrentRefreshTokenFallbackConsumesOnce(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.Timeout = 60
		cfg.RefreshTokenTimeout = 60
	})
	baseStorage := requireManagerTestStorage(t, mgr)
	mgr.storage = nonAtomicManagerStorage{Storage: baseStorage}

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-non-atomic-concurrent", "web")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}

	const attempts = 8
	start := make(chan struct{})
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	wg.Add(attempts)
	for i := 0; i < attempts; i++ {
		go func() {
			defer wg.Done()
			<-start
			_, refreshErr := mgr.RefreshToken(ctx, pair.RefreshToken)
			results <- refreshErr
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	invalid := 0
	for refreshErr := range results {
		switch {
		case refreshErr == nil:
			successes++
		case errors.Is(refreshErr, derror.ErrInvalidRefreshToken):
			invalid++
		default:
			t.Fatalf("RefreshToken() unexpected error = %v", refreshErr)
		}
	}
	if successes != 1 || invalid != attempts-1 {
		t.Fatalf("concurrent refresh results: successes=%d invalid=%d, want 1 and %d", successes, invalid, attempts-1)
	}
}

// TestManagerRefreshTokenKeepsOldAccessTokenOnNewTokenFailure verifies old access token is kept when rotation fails. TestManagerRefreshTokenKeepsOldAccessTokenOnNewTokenFailure 验证轮换失败时旧 access token 仍保留。
func TestManagerRefreshTokenKeepsOldAccessTokenOnNewTokenFailure(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.IsPrintBanner = false
	cfg.IsLog = false
	cfg.AsyncEvent = false
	cfg.AutoRenew = false
	cfg.RenewInterval = config.NoLimit
	cfg.ActiveTimeout = config.NoLimit
	cfg.Timeout = 60
	cfg.RefreshTokenTimeout = 60
	if err := cfg.Validate(); err != nil {
		t.Fatalf("test config invalid: %v", err)
	}

	mgr := NewManager(
		cfg,
		&managerTestGenerator{},
		newManagerTestStorage(),
		managerTestCodec{},
		adapter.NewNopLogger(),
		nil,
		nil,
	)
	t.Cleanup(mgr.CloseManager)

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-rollback", "web")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}
	baseStorage := requireManagerTestStorage(t, mgr).(*managerTestStorage)
	mgr.storage = &managerTestFailingSetStorage{
		FullStorage:     baseStorage,
		failKey:         mgr.getTokenKey("token-refresh-rollback-web--2"),
		failSetIfAbsent: true,
	}
	if _, err = mgr.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrStorageUnavailable) {
		t.Fatalf("RefreshToken() error = %v, want ErrStorageUnavailable", err)
	}
	if err = mgr.CheckLogin(ctx, pair.AccessToken); err != nil {
		t.Fatalf("old access token CheckLogin() error = %v, want nil", err)
	}
}

// TestManagerRefreshTokenSkipsConcurrencyBeforeNewPairSucceeds verifies rotation failure does not replace old access. TestManagerRefreshTokenSkipsConcurrencyBeforeNewPairSucceeds 验证轮换失败不会提前顶替旧 access。
func TestManagerRefreshTokenSkipsConcurrencyBeforeNewPairSucceeds(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.IsPrintBanner = false
	cfg.IsLog = false
	cfg.AsyncEvent = false
	cfg.AutoRenew = false
	cfg.RenewInterval = config.NoLimit
	cfg.ActiveTimeout = config.NoLimit
	cfg.Timeout = 60
	cfg.RefreshTokenTimeout = 60
	cfg.IsConcurrent = false
	cfg.ConcurrencyScope = config.ConcurrencyScopeAccount
	if err := cfg.Validate(); err != nil {
		t.Fatalf("test config invalid: %v", err)
	}

	mgr := NewManager(
		cfg,
		&managerTestGenerator{},
		newManagerTestStorage(),
		managerTestCodec{},
		adapter.NewNopLogger(),
		nil,
		nil,
	)
	t.Cleanup(mgr.CloseManager)

	pair, err := mgr.LoginWithRefreshToken(ctx, "refresh-no-replace-before-success", "web")
	if err != nil {
		t.Fatalf("LoginWithRefreshToken() error = %v", err)
	}
	baseStorage := requireManagerTestStorage(t, mgr).(*managerTestStorage)
	mgr.storage = &managerTestFailingSetStorage{
		FullStorage:     baseStorage,
		failKeyPrefix:   mgr.getRefreshTokenKey(""),
		failSetIfAbsent: true,
	}
	if _, err = mgr.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrStorageUnavailable) {
		t.Fatalf("RefreshToken() error = %v, want ErrStorageUnavailable", err)
	}
	if err = mgr.CheckLogin(ctx, pair.AccessToken); err != nil {
		t.Fatalf("old access token CheckLogin() error = %v, want nil", err)
	}
}

// TestManagerIntrospectToken verifies active and inactive token responses. TestManagerIntrospectToken 验证活跃和非活跃令牌响应。
func TestManagerIntrospectToken(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManagerWithAccessProvider(t, nil, AccessProviderFunc{
		PermissionFunc: func(_ context.Context, subject AccessSubject) ([]string, error) {
			if subject.LoginID != "inspect-user" {
				t.Fatalf("Permissions subject loginID = %q, want inspect-user", subject.LoginID)
			}
			return []string{"article:read"}, nil
		},
		RoleFunc: func(_ context.Context, subject AccessSubject) ([]string, error) {
			if subject.Device != "web" {
				t.Fatalf("Roles subject device = %q, want web", subject.Device)
			}
			return []string{"admin"}, nil
		},
	})

	token, err := mgr.LoginWithOptions(ctx, LoginOptions{
		LoginID: "inspect-user",
		Device:  "web",
		Extra:   map[string]any{"scene": "introspection"},
	})
	if err != nil {
		t.Fatalf("LoginWithOptions() error = %v", err)
	}

	info, err := mgr.IntrospectToken(ctx, token)
	if err != nil {
		t.Fatalf("IntrospectToken() error = %v", err)
	}
	if !info.Active || info.LoginID != "inspect-user" || info.Device != "web" {
		t.Fatalf("IntrospectToken() = %+v, want active inspect-user/web", info)
	}
	if len(info.Permissions) != 1 || info.Permissions[0] != "article:read" {
		t.Fatalf("Permissions = %+v, want article:read", info.Permissions)
	}
	if len(info.Roles) != 1 || info.Roles[0] != "admin" {
		t.Fatalf("Roles = %+v, want admin", info.Roles)
	}
	if info.Extra["scene"] != "introspection" {
		t.Fatalf("Extra = %+v, want scene=introspection", info.Extra)
	}

	// Introspection follows token mapping even when terminal metadata is stale. 终端元数据过期时，自省仍以 Token 映射为准。
	sess, err := mgr.GetSession(ctx, "inspect-user")
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}
	if _, ok := sessionRemoveTerminalByToken(sess, token); !ok {
		t.Fatal("removeTerminalByToken() did not find introspection token")
	}
	if err = mgr.saveToStorage(ctx, mgr.getSessionKey("inspect-user"), *sess, mgr.getExpiration()); err != nil {
		t.Fatalf("saveToStorage(session) error = %v", err)
	}
	info, err = mgr.IntrospectToken(ctx, token)
	if err != nil || !info.Active {
		t.Fatalf("IntrospectToken(detached terminal) = %+v, %v, want active", info, err)
	}

	if err = mgr.Logout(ctx, token); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	info, err = mgr.IntrospectToken(ctx, token)
	if err != nil {
		t.Fatalf("IntrospectToken(logged out token) error = %v", err)
	}
	if info.Active || info.Error == "" {
		t.Fatalf("IntrospectToken(logged out token) = %+v, want inactive with error", info)
	}
}
