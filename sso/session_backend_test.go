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
