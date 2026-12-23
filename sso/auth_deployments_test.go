package sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dtoken "github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/event"
	"github.com/gin-gonic/gin"
)

// deploymentAuth builds a dedicated engine for one test site. deploymentAuth 为测试站点创建独立引擎。
func deploymentAuth(t *testing.T, store contract.Storage) *dtoken.Auth {
	t.Helper()
	auth, err := dtoken.NewBuilder().Storage(store).AuthType("sso").IsConcurrent(true).
		AutoRenew(false).AsyncEvent(false).Timeout(300).IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(auth.Close)
	return auth
}

// TestAuthDirectAuthorization covers authorization policy, reuse and cancellation in both Ticket modes. TestAuthDirectAuthorization 验证两种票据模式的授权策略、复用和取消。
func TestAuthDirectAuthorization(t *testing.T) {
	for _, mode := range []Deployment{DeploymentSharedStore, DeploymentHTTP} {
		t.Run(string(mode), func(t *testing.T) {
			app := Application{Deployment: mode, ClientID: "alpha", SecretKey: "alpha-key", CallbackURL: "https://alpha.test/callback"}
			setup := NewSharedStoreAuthOptions
			if mode == DeploymentHTTP {
				app.LogoutCallbackURL = "https://alpha.test/notify"
				setup = NewIndependentAuthOptions
			}
			checkDirectAuthorization(t, app, func(opts SessionBackendOptions, cookie CookieOptions) (HTTPOptions, error) {
				return setup(deploymentAuth(t, opts.Storage), cookie)
			}, CookieOptions{Secure: true})
		})
	}
}

// TestSharedStoreAuth checks two instances sharing one engine namespace and a read-only application view. TestSharedStoreAuth 验证两个实例共享认证体系及应用只读视图。
func TestSharedStoreAuth(t *testing.T) {
	ctx := t.Context()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	clock := &shortAuthTTL{sharedTokenStore: store}
	auth := deploymentAuth(t, store)
	opts, err := NewSharedStoreAuthOptions(auth, CookieOptions{MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewSharedStoreAuthOptions(deploymentAuth(t, clock), CookieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	protocol := NewMemoryStorage()
	server := NewServer(WithStorage(protocol))
	defer server.Close()
	exchangeOptions := DefaultExchangeOptions()
	exchangeOptions.ReplayProtection = newReplayTestProtection(t, protocol)
	exchange, err := NewExchangeService(server, exchangeOptions)
	if err != nil {
		t.Fatal(err)
	}
	app := Application{Deployment: DeploymentSharedStore, ClientID: "alpha", SecretKey: "key", CallbackURL: "https://alpha.test/callback"}
	browser, err := app.NewBrowserClient(ApplicationOptions{
		ServerURL: "https://center.test", Sessions: peer.Sessions, Storage: NewMemoryStorage(),
		StateCookie: CookieOptions{SecretKey: "state-key"}, ExchangeService: exchange,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	view := browser.shared.Sessions
	if _, err := view.Create(ctx, SessionCreate{LoginID: "alice"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("application created a center login: %v", err)
	}
	if err := view.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: session.Token}); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("application revoked a center login: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "https://alpha.test/", nil)
	r.AddCookie(&http.Cookie{Name: browser.shared.Cookie.Name, Value: session.Token})
	store.reads, store.ttlReads, store.writes = 0, 0, 0
	if id, err := browser.ResolveLoginID(r); err != nil || id != "alice" || store.reads != 1 || store.ttlReads != 0 || store.writes != 0 {
		t.Fatalf("expected one shared login read: %v", err)
	}
	info, err := browser.ResolveSession(r)
	if err != nil || info == nil || info.Grant == nil || info.Grant.ClientID != app.ClientID || info.Grant.CenterSessionID != session.CenterSessionID {
		t.Fatalf("wrong application grant: %v", err)
	}
	clock.remaining = 800 * time.Millisecond
	result := &BrowserLoginResult{ExpiresAt: time.Now().Add(time.Hour), Identity: TicketExchangeResult{
		LoginID: "alice", TokenValue: session.Token, Grant: info.Grant,
	}}
	w := httptest.NewRecorder()
	if err := browser.establishTerminal(ginTestContext(w, r), result); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	remaining := time.Until(result.ExpiresAt)
	if len(cookies) != 1 || cookies[0].MaxAge != 1 || cookies[0].Value != session.Token || remaining <= 0 || remaining > clock.remaining {
		t.Fatalf("unexpected shared cookie lifetime: %v", remaining)
	}

	if err := auth.Manager().Kickout(ctx, session.Token); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	result.ExpiresAt = time.Now().Add(time.Hour)
	result.Identity.TokenValue = session.Token
	if err := browser.establishTerminal(ginTestContext(w, r), result); !errors.Is(err, ErrSessionRevoked) || len(w.Result().Cookies()) != 0 {
		t.Fatalf("callback accepted an inactive engine login: %v", err)
	}
}

// TestIndependentAuthCenter checks grant lifetime, deployment isolation and account logout. TestIndependentAuthCenter 验证中心授权期限、部署隔离及账号注销。
func TestIndependentAuthCenter(t *testing.T) {
	ctx := t.Context()
	auth := deploymentAuth(t, NewMemoryStorage())
	opts, err := NewIndependentAuthOptions(auth, CookieOptions{MaxAge: time.Minute})
	if err != nil || opts.LogoutCallbackMaxAttempts != 2 {
		t.Fatalf("independent center defaults: %v", err)
	}
	app := Application{Deployment: DeploymentHTTP, ClientID: "alpha", SecretKey: "alpha-key",
		CallbackURL: "https://alpha.test/callback", LogoutCallbackURL: "https://alpha.test/notify"}
	if _, err := app.NewBrowserClient(ApplicationOptions{ServerURL: "https://center.test", Storage: NewMemoryStorage(),
		Sessions: opts.Sessions, StateCookie: CookieOptions{SecretKey: "state-key"}}); !errors.Is(err, ErrModeUnsupported) {
		t.Fatalf("application accepted the center backend: %v", err)
	}
	first, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	grant := &SessionGrant{Independent: true, ClientID: app.ClientID, CenterID: first.LoginID, CenterSessionID: first.CenterSessionID, ExpiresAt: first.ExpiresAt}
	if err := checkCenterGrant(ctx, opts.Sessions, grant, app.ClientID, first.LoginID); err != nil || grant.ExpiresAt.IsZero() || grant.ExpiresAt.After(first.ExpiresAt) {
		t.Fatalf("grant exceeded the center lifetime: %v", err)
	}
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionAccount, LoginID: first.LoginID}); err != nil {
		t.Fatal(err)
	}
	if auth.IsLogin(ctx, first.Token) || auth.IsLogin(ctx, second.Token) {
		t.Fatal("account logout retained a center login")
	}
	if err := checkCenterGrant(ctx, opts.Sessions, grant, app.ClientID, first.LoginID); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("center accepted a revoked grant: %v", err)
	}
}

// shortAuthTTL simulates the tail of a live token without sleeping. shortAuthTTL 模拟即将到期的令牌，避免等待真实过期。
type shortAuthTTL struct {
	*sharedTokenStore
	remaining time.Duration
}

// TTL overrides the reported lifetime only after login. TTL 仅在登录完成后覆盖剩余时间。
func (s *shortAuthTTL) TTL(ctx context.Context, key string) (time.Duration, error) {
	if s.remaining != 0 {
		return s.remaining, nil
	}
	return s.sharedTokenStore.TTL(ctx, key)
}

// TestAuthShortTTL checks that live subsecond tokens remain usable without changing whole-second callers. TestAuthShortTTL 验证不足一秒的有效令牌仍可使用，并保留原接口的整秒语义。
func TestAuthShortTTL(t *testing.T) {
	ctx := t.Context()
	store := &shortAuthTTL{sharedTokenStore: &sharedTokenStore{MemoryStorage: NewMemoryStorage()}}
	auth := deploymentAuth(t, store)
	opts, err := NewIndependentAuthOptions(auth, CookieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	store.remaining = 800 * time.Millisecond
	if seconds, err := auth.GetTokenTTL(ctx, session.Token); err != nil || seconds != 0 {
		t.Fatalf("whole seconds = %d, %v", seconds, err)
	}
	info, err := opts.Sessions.Resolve(ctx, session.Token)
	if err != nil || info == nil || time.Until(info.ExpiresAt) <= 0 || time.Until(info.ExpiresAt) > store.remaining {
		t.Fatalf("unexpected short center login: %v", err)
	}
	grant := &SessionGrant{Independent: true, ClientID: "alpha", CenterID: session.LoginID, CenterSessionID: session.CenterSessionID, ExpiresAt: session.ExpiresAt}
	if err := checkCenterGrant(ctx, opts.Sessions, grant, "alpha", session.LoginID); err != nil || time.Until(grant.ExpiresAt) <= 0 || time.Until(grant.ExpiresAt) > store.remaining {
		t.Fatalf("unexpected short grant: %v", err)
	}
	for _, missing := range []time.Duration{contract.TTLNotFound, contract.TTLNoExpire} {
		store.remaining = missing
		if info, err := opts.Sessions.Resolve(ctx, session.Token); err != nil || info != nil {
			t.Fatalf("unexpected unbounded or missing login: %v", err)
		}
	}
}

// TestIndependentAuthGrant checks local account mapping, logout scope, retry and late delivery. TestIndependentAuthGrant 验证本地账号映射、注销范围、重试和延迟回调。
func TestIndependentAuthGrant(t *testing.T) {
	for name, reads := range map[string]int{"conditional": 2, "ordinary": 3} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			counter := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
			var store contract.Storage = counter
			if name == "ordinary" {
				// Expose only the storage contract, keeping the same read counter. 仅暴露基础存储契约，保留相同的读取计数器。
				store = struct{ contract.Storage }{counter}
			}
			auth := deploymentAuth(t, store)
			local, err := NewIndependentAuthBackend(auth, "alpha")
			if err != nil {
				t.Fatal(err)
			}
			other, err := NewIndependentAuthBackend(auth, "beta")
			if err != nil {
				t.Fatal(err)
			}
			grant := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "first", ExpiresAt: time.Now().Add(time.Minute)}
			create := func(g SessionGrant, id string) string {
				t.Helper()
				session, err := local.Create(ctx, SessionCreate{LoginID: id, ClientID: g.ClientID, Grant: &g})
				if err != nil || session == nil || !session.ExpiresAt.Equal(g.ExpiresAt) {
					t.Fatalf("create local session: %v", err)
				}
				counter.reads, counter.ttlReads, counter.writes = 0, 0, 0
				info, err := local.Resolve(ctx, session.Token)
				if err != nil || info == nil || info.LoginID != id || info.Grant == nil || info.Grant.CenterID != g.CenterID || info.Grant.CenterSessionID != g.CenterSessionID {
					t.Fatalf("local grant mismatch: %v", err)
				}
				if counter.reads != reads || counter.ttlReads != 0 || counter.writes != 0 {
					t.Fatalf("local check used %d GETs, %d TTLs and %d writes", counter.reads, counter.ttlReads, counter.writes)
				}
				if ttl, err := auth.GetTokenTTL(ctx, session.Token); err != nil || ttl <= 0 || ttl > 60 {
					t.Fatalf("unexpected local TTL %d: %v", ttl, err)
				}
				return session.Token
			}
			first := create(grant, "local-42")
			second := create(grant, "local-42")
			mapped := create(grant, "local-99")
			another := grant
			another.CenterSessionID = "second"
			survivor := create(another, "local-42")
			if info, err := other.Resolve(ctx, first); err != nil || info != nil {
				t.Fatalf("wrong client resolved a local token: %v", err)
			}
			revoke := SessionRevoke{Scope: RevokeSessionToken, Token: first}
			if err := other.Revoke(ctx, revoke); err != nil || !auth.IsLogin(ctx, first) {
				t.Fatalf("wrong client revoked a local token: %v", err)
			}
			if err := local.Revoke(ctx, revoke); err != nil || auth.IsLogin(ctx, first) || !auth.IsLogin(ctx, second) {
				t.Fatalf("single terminal logout: %v", err)
			}
			logouts := 0
			auth.EventManager().RegisterFuncWithConfig(event.EventLogout, func(*event.EventData) {
				mu := &local.(*independentBackend).markers.mu
				if !mu.TryLock() {
					t.Error("synchronous logout held the registration lock")
					return
				}
				mu.Unlock()
				logouts++
			}, event.ListenerConfig{Async: false})
			for range 2 {
				if err := local.(GrantRevoker).RevokeGrant(ctx, grant); err != nil {
					t.Fatal(err)
				}
			}
			if logouts != 2 || auth.IsLogin(ctx, second) || auth.IsLogin(ctx, mapped) || !auth.IsLogin(ctx, survivor) {
				t.Fatal("grant logout did not isolate engine terminals")
			}
			if _, err := local.Create(ctx, SessionCreate{LoginID: "local-42", ClientID: "alpha", Grant: &grant}); !errors.Is(err, ErrSessionRevoked) {
				t.Fatalf("late callback: %v", err)
			}
			if err := auth.Manager().Kickout(ctx, survivor); err != nil {
				t.Fatal(err)
			}
			if info, err := local.Resolve(ctx, survivor); err != nil || info != nil {
				t.Fatalf("local binding outlived engine login: %v", err)
			}
		})
	}
}

// TestIndependentAuthInFlightLogout verifies cleanup when notification wins the registration race. TestIndependentAuthInFlightLogout 验证登记过程中先收到注销通知时的清理。
func TestIndependentAuthInFlightLogout(t *testing.T) {
	ctx := t.Context()
	store := &independentRaceStore{MemoryStorage: NewMemoryStorage()}
	auth := deploymentAuth(t, store)
	local, err := NewIndependentAuthBackend(auth, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	grant := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "first", ExpiresAt: time.Now().Add(time.Minute)}
	store.beforeLink = func() {
		if err := local.(GrantRevoker).RevokeGrant(ctx, grant); err != nil {
			t.Fatal(err)
		}
	}
	request := SessionCreate{LoginID: "42", ClientID: "alpha", Grant: &grant}
	if got, err := local.Create(ctx, request); got != nil || !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("in-flight login survived logout: %v", err)
	}
	if tokens, err := auth.GetTokenValueListByLoginID(ctx, "42", false); err != nil || len(tokens) != 0 {
		t.Fatalf("unpublished engine terminal was not removed: %v", err)
	}
	grant.CenterSessionID = "second"
	if err := auth.Manager().Disable(ctx, "42", time.Minute); err != nil {
		t.Fatal(err)
	}
	_, err = local.Create(ctx, request)
	if !errors.Is(err, ErrAuthorizationDenied) {
		t.Fatalf("local ban was ignored: %v", err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	browserWriteError(c, err)
	if w.Code != http.StatusForbidden {
		t.Fatalf("local ban status = %d", w.Code)
	}
}
