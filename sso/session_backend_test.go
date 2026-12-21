package sso

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

// testSessionBackend creates a provider over the supplied shared storage. testSessionBackend 在指定的共享存储上创建会话后端。
func testSessionBackend(t *testing.T, storage contract.Storage, namespace string) SessionBackend {
	t.Helper()
	backend, err := NewSessionBackend(SessionBackendOptions{Storage: storage, Namespace: namespace})
	if err != nil {
		t.Fatal(err)
	}
	return backend
}

// sessionWriteStore runs a one-shot hook after a write and records the cleanup deadline. sessionWriteStore 在写入后执行一次回调并记录清理期限。
type sessionWriteStore struct {
	*MemoryStorage
	afterWrite func()
	key        string
	bounded    bool
}

// Set triggers the hook only once the session is visible. Set 在会话写入成功后触发回调。
func (s *sessionWriteStore) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	if err := s.MemoryStorage.Set(ctx, key, value, ttl); err != nil {
		return err
	}
	if hook := s.afterWrite; hook != nil && strings.Contains(key, ":token:") {
		s.key, s.afterWrite = key, nil
		hook()
	}
	return nil
}

// Delete records whether cleanup has its own timeout. Delete 记录清理是否有独立超时。
func (s *sessionWriteStore) Delete(ctx context.Context, keys ...string) error {
	_, s.bounded = ctx.Deadline()
	return s.MemoryStorage.Delete(ctx, keys...)
}

// TestCanceledSessionWrite verifies cleanup even when Create cannot return the stored token. TestCanceledSessionWrite 验证创建会话后无法返回令牌时仍能清理记录。
func TestCanceledSessionWrite(t *testing.T) {
	for name, create := range map[string]func(SessionBackendOptions) (SessionBackend, error){
		"shared-cookie": NewSharedCookieBackend,
		"shared-store":  NewSharedStoreBackend,
		"signed":        NewSessionBackend,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			store := &sessionWriteStore{MemoryStorage: NewMemoryStorage(), afterWrite: cancel}
			backend, err := create(SessionBackendOptions{Storage: store})
			if err != nil {
				t.Fatal(err)
			}
			info, err := backend.Create(ctx, SessionCreate{LoginID: "alice"})
			if info != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("unexpected creation result after cancellation: %v", err)
			}
			if store.key == "" || !store.bounded || store.Exists(context.Background(), store.key) {
				t.Fatal("canceled login left an unpublished token or used unbounded cleanup")
			}
		})
	}
}

// TestSignedGrantRevokedDuringWrite checks a notification arriving before Create returns. TestSignedGrantRevokedDuringWrite 验证创建签名会话期间收到注销通知时清理新记录。
func TestSignedGrantRevokedDuringWrite(t *testing.T) {
	ctx := t.Context()
	store := &sessionWriteStore{MemoryStorage: NewMemoryStorage()}
	local := testSessionBackend(t, store, "app")
	grant := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "first", ExpiresAt: time.Now().Add(time.Hour)}
	store.afterWrite = func() {
		if err := local.(GrantRevoker).RevokeGrant(ctx, grant); err != nil {
			t.Fatal(err)
		}
	}
	info, err := local.Create(ctx, SessionCreate{LoginID: "42", ClientID: grant.ClientID, Grant: &grant})
	if info != nil || !errors.Is(err, ErrSessionRevoked) || !strings.Contains(store.key, ":token:") || store.Exists(ctx, store.key) {
		t.Fatalf("unpublished signed terminal survived logout: %v", err)
	}
}

// TestSharedStoreFailedReplacement keeps the previous browser login when the new center login disappears. TestSharedStoreFailedReplacement 验证新中心登录失效时保留浏览器原有登录。
func TestSharedStoreFailedReplacement(t *testing.T) {
	ctx := t.Context()
	store := &sessionWriteStore{MemoryStorage: NewMemoryStorage()}
	sessions := testSessionBackend(t, store, "company")
	create := func(req SessionCreate) *SessionInfo {
		t.Helper()
		info, err := sessions.Create(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	first := create(SessionCreate{LoginID: "alice"})
	second := create(SessionCreate{LoginID: "alice"})
	grant := SessionGrant{ClientID: "alpha", CenterID: "alice", CenterSessionID: first.CenterSessionID}
	previous := create(SessionCreate{LoginID: "alice", ClientID: "alpha", Grant: &grant})
	cookie := CookieOptions{Name: "site", SecretKey: "test-key", MaxAge: time.Hour}
	browser := &BrowserClient{
		app:    &ClientApp{config: ClientConfig{ClientID: "alpha"}, centers: sessions},
		shared: &DeploymentConfig{Deployment: DeploymentSharedStore, Sessions: sessions, Cookie: cookie},
	}
	r := httptest.NewRequest(http.MethodGet, "https://alpha.test/callback", nil)
	r.AddCookie(sharedTestCookie(cookie, previous.Token))
	w := httptest.NewRecorder()
	store.afterWrite = func() {
		if err := sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: second.Token}); err != nil {
			t.Fatal(err)
		}
	}
	grant.CenterSessionID = second.CenterSessionID
	result := &BrowserLoginResult{ExpiresAt: second.ExpiresAt, Identity: TicketExchangeResult{LoginID: "alice", Grant: &grant}}
	if err := browser.establishTerminal(ginTestContext(w, r), result); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("expected revoked center login: %v", err)
	}
	if len(w.Result().Cookies()) != 0 || !strings.Contains(store.key, ":token:") || store.Exists(ctx, store.key) {
		t.Fatal("failed replacement left a cookie or an unpublished session")
	}
	if current, err := browser.ResolveSession(r); err != nil || current == nil || current.Token != previous.Token {
		t.Fatalf("failed replacement lost the previous session: %v", err)
	}
}

// TestSessionBackendLifecycle exercises both storage paths and independent account generations. TestSessionBackendLifecycle 覆盖两种存储路径和独立的账号版本。
func TestSessionBackendLifecycle(t *testing.T) {
	for name, store := range map[string]contract.Storage{
		"atomic":   NewMemoryStorage(),
		"ordinary": &basicSSOStorage{inner: NewMemoryStorage()},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			center := testSessionBackend(t, store, "company")
			peer := testSessionBackend(t, store, "company")
			isolated := testSessionBackend(t, store, "other")
			create := func(backend SessionBackend, id string) *SessionInfo {
				t.Helper()
				info, err := backend.Create(ctx, SessionCreate{LoginID: id})
				if err != nil || info == nil || info.Token == "" || info.DeviceID == "" || info.Grant != nil {
					t.Fatalf("create %s: %v", id, err)
				}
				return info
			}
			check := func(backend SessionBackend, session *SessionInfo, active bool) {
				t.Helper()
				got, err := backend.Resolve(ctx, session.Token)
				if err != nil || (got != nil) != active {
					t.Fatalf("resolve %s: expected active=%v, error=%v", session.LoginID, active, err)
				}
				if active && (got.LoginID != session.LoginID || got.Token != session.Token || got.Namespace != session.Namespace || got.DeviceID != session.DeviceID || !got.ExpiresAt.Equal(session.ExpiresAt)) {
					t.Fatal("session changed during read")
				}
			}
			first, second := create(center, "alice"), create(peer, "alice")
			bob, other := create(center, "bob"), create(isolated, "alice")
			if first.Token == second.Token || first.DeviceID == second.DeviceID {
				t.Fatal("login reused a terminal")
			}
			check(peer, first, true)
			check(isolated, first, false)
			for _, target := range []SessionRevoke{
				{Scope: "unknown", LoginID: "alice"},
				{Scope: RevokeSessionToken},
				{Scope: RevokeSessionAccount},
				{Scope: RevokeSessionAccount, LoginID: "alice", Token: first.Token},
				{Scope: RevokeSessionToken, Token: first.Token, LoginID: "alice"},
			} {
				if err := center.Revoke(ctx, target); !errors.Is(err, ErrInvalidRequest) {
					t.Fatalf("invalid scope: %v", err)
				}
			}
			check(peer, first, true)

			for range 2 {
				if err := peer.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: first.Token}); err != nil {
					t.Fatal(err)
				}
			}
			check(center, first, false)
			check(center, second, true)
			third := create(center, "alice")
			for range 2 {
				if err := center.Revoke(ctx, SessionRevoke{Scope: RevokeSessionAccount, LoginID: "alice"}); err != nil {
					t.Fatal(err)
				}
			}
			check(peer, second, false)
			check(peer, third, false)
			fresh := create(peer, "alice")
			check(center, fresh, true)
			check(center, second, false)
			check(center, third, false)
			check(peer, bob, true)
			check(isolated, other, true)
		})
	}
}

// TestSessionBackendDeadlines checks grant binding, deadlines, snapshots and expiry without waiting for cleanup. TestSessionBackendDeadlines 检查授权绑定、期限、快照和不依赖清理的过期判断。
func TestSessionBackendDeadlines(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStorage()
	sessions := testSessionBackend(t, store, "")
	now := time.Now()
	grant := SessionGrant{CenterID: "alice", CenterSessionID: "login-1", ClientID: "alpha", ExpiresAt: now.Add(time.Hour)}
	for _, req := range []SessionCreate{
		{LoginID: "local", Grant: &grant},
		{LoginID: "local", ClientID: "alpha"},
		{LoginID: "local", ClientID: "beta", Grant: &grant},
		{LoginID: "local", ClientID: "alpha", Grant: &SessionGrant{ClientID: "alpha", CenterID: "alice"}},
		{LoginID: "local", ClientID: "alpha", Grant: &SessionGrant{ClientID: "alpha", CenterSessionID: "login-1"}},
	} {
		if _, err := sessions.Create(ctx, req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("invalid grant: %v", err)
		}
	}
	if _, err := sessions.Create(ctx, SessionCreate{}); !errors.Is(err, ErrUserIDEmpty) {
		t.Fatal(err)
	}
	req := SessionCreate{LoginID: "local", ClientID: "alpha", Grant: &grant, ExpiresAt: now.Add(3 * time.Hour)}
	info, err := sessions.Create(ctx, req)
	if err != nil || !info.ExpiresAt.Equal(grant.ExpiresAt) || info.Grant == &grant {
		t.Fatalf("grant cap: %v", err)
	}
	grant.CenterID = "changed"
	info.Grant.CenterID = "also changed"
	got, err := sessions.Resolve(ctx, info.Token)
	if err != nil || got == nil || got.Grant == nil || got.Grant.CenterID != "alice" || got.LoginID != "local" {
		t.Fatalf("grant snapshot: %v", err)
	}

	req.ExpiresAt = now.Add(time.Minute)
	local, err := sessions.Create(ctx, req)
	if err != nil || !local.ExpiresAt.Equal(req.ExpiresAt) {
		t.Fatalf("request cap: %v", err)
	}
	grant.ExpiresAt = now.Add(-time.Minute)
	if _, err := sessions.Create(ctx, req); !errors.Is(err, ErrRequestExpired) {
		t.Fatalf("expired grant: %v", err)
	}
	if _, err := sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: now}); !errors.Is(err, ErrRequestExpired) {
		t.Fatalf("expired login: %v", err)
	}

	// Retain a stale record as a store with delayed TTL cleanup might do. 保留过期记录，模拟存储延迟清理。
	key := sessions.(*sessionBackend).key("token", info.Token)
	raw, err := store.Get(ctx, key)
	if err != nil || raw == nil || strings.Contains(key, info.Token) || strings.Contains(raw.(string), info.Token) {
		t.Fatalf("private token storage: %v", err)
	}
	var record sessionRecord
	if err := json.Unmarshal([]byte(raw.(string)), &record); err != nil {
		t.Fatal(err)
	}
	record.ExpiresAt = now.Add(-time.Second)
	stale, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, key, stale, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := sessions.Resolve(ctx, info.Token); err != nil || got != nil {
		t.Fatalf("expired session: %v", err)
	}
	if err := store.Set(ctx, key, "{}", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Resolve(ctx, info.Token); !errors.Is(err, ErrSerializeFailed) {
		t.Fatalf("malformed session: %v", err)
	}
}

// TestSessionCookieGrant checks third-party session deadlines and independent snapshots. TestSessionCookieGrant 检查自定义后端的授权期限和快照隔离。
func TestSessionCookieGrant(t *testing.T) {
	cookie := CookieOptions{SecretKey: "cookie-key"}
	r := httptest.NewRequest(http.MethodGet, "https://app.example.com/", nil)
	r.AddCookie(sharedTestCookie(cookie, "token"))
	grant := &SessionGrant{ClientID: "alpha", CenterID: "alice", CenterSessionID: "login-1", ExpiresAt: time.Now().Add(time.Minute)}
	backend := &sharedTestBackend{current: &SessionInfo{LoginID: "local", Token: "token", Grant: grant}}
	info, err := ResolveSessionCookie(r, cookie, backend)
	if err != nil || info == nil || info.Grant == grant || info.Grant == nil || *info.Grant != *grant {
		t.Fatalf("shared grant snapshot: %v", err)
	}
	grant.ExpiresAt = time.Now().Add(-time.Minute)
	if got, err := ResolveSessionCookie(r, cookie, backend); err != nil || got != nil {
		t.Fatalf("expired grant: %v", err)
	}
}

// TestSessionBackendFailures distinguishes unavailable storage and cancellation from inactivity. TestSessionBackendFailures 区分存储故障、取消和未登录状态。
func TestSessionBackendFailures(t *testing.T) {
	for _, opts := range []SessionBackendOptions{{}, {Storage: NewMemoryStorage(), MaxAge: -1}, {Storage: NewMemoryStorage(), Namespace: "bad name"}} {
		if _, err := NewSessionBackend(opts); !errors.Is(err, ErrSSOConfig) {
			t.Fatalf("configuration: %v", err)
		}
	}
	store := &browserFaultStorage{Storage: NewMemoryStorage()}
	sessions := testSessionBackend(t, store, "company")
	req := SessionCreate{LoginID: "alice"}
	ctx := context.Background()
	if _, err := testSessionBackend(t, &replayAtomicFaultStorage{NewMemoryStorage()}, "company").Create(ctx, req); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("atomic failure: %v", err)
	}
	info, err := sessions.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	revoke := SessionRevoke{Scope: RevokeSessionToken, Token: info.Token}
	store.fail = "set"
	if _, err := sessions.Create(ctx, req); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("write: %v", err)
	}
	store.fail = "get"
	if _, err := sessions.Resolve(ctx, info.Token); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("read: %v", err)
	}
	store.fail = "delete"
	if err := sessions.Revoke(ctx, revoke); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("delete: %v", err)
	}
	store.fail = ""
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := sessions.Create(canceled, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := sessions.Resolve(canceled, info.Token); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := sessions.Revoke(canceled, revoke); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := sessions.Resolve(ctx, info.Token); err != nil || got == nil {
		t.Fatal("failed logout changed session")
	}
}

// TestSessionBackendCenter verifies shared cookie lookup and center logout on a real session store. TestSessionBackendCenter 使用真实会话存储验证共享 Cookie 查询与中心退出。
func TestSessionBackendCenter(t *testing.T) {
	ctx := context.Background()
	sessions, err := NewSessionBackend(SessionBackendOptions{Storage: NewMemoryStorage(), MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	opts := DefaultHTTPOptions()
	opts.Sessions, opts.Cookie.SecretKey = sessions, "cookie-key"
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}

	login, err := sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil || login.ExpiresAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("backend cap: %v", err)
	}
	request := func(token string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "https://center.example.com/", nil)
		r.AddCookie(sharedTestCookie(opts.Cookie, token))
		return r
	}
	r := request(login.Token)
	if info, err := center.centerSession(r); err != nil || info == nil || info.LoginID != "alice" {
		t.Fatalf("center cookie: %v", err)
	}
	child, err := sessions.Create(ctx, SessionCreate{LoginID: "alice", ClientID: "alpha", Grant: &SessionGrant{ClientID: "alpha", CenterID: "alice", CenterSessionID: "login-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if info, err := center.centerSession(request(child.Token)); err != nil || info != nil {
		t.Fatal("child accepted as center login")
	}
	if _, err := center.LogoutAccount(r, "alice"); err != nil {
		t.Fatal(err)
	}
	if info, err := center.centerSession(r); err != nil || info != nil {
		t.Fatal("revoked center cookie accepted")
	}
	if info, err := sessions.Resolve(ctx, child.Token); err != nil || info != nil {
		t.Fatal("child survived account revocation")
	}
}
