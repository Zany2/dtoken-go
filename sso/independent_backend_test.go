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
)

// TestIndependentUUIDConfiguration isolates the center, client and signed backend configurations. TestIndependentUUIDConfiguration 验证中心、应用及签名后端的配置隔离。
func TestIndependentUUIDConfiguration(t *testing.T) {
	options := SessionBackendOptions{Storage: NewMemoryStorage()}
	for _, cookie := range []CookieOptions{{SecretKey: "key"}, {VerificationKey: "old"}, {Domain: "example.test"}, {SameSite: http.SameSiteStrictMode}} {
		if _, err := NewIndependentCenterOptions(options, cookie); !errors.Is(err, ErrSSOConfig) {
			t.Fatal("accepted incompatible independent center cookie")
		}
	}
	opts, err := NewIndependentCenterOptions(options, CookieOptions{})
	if err != nil || opts.LogoutCallbackMaxAttempts != 2 || !opts.CheckSign || opts.ReplayProtection == nil {
		t.Fatalf("independent defaults: %v", err)
	}
	app := Application{Deployment: DeploymentHTTP, ClientID: "alpha", SecretKey: "request",
		CallbackURL: "https://alpha.test/callback", LogoutCallbackURL: "https://alpha.test/notify"}
	client, err := app.Registration()
	if err != nil {
		t.Fatal(err)
	}
	client.RequirePKCE = false
	opts.Clients[app.ClientID] = client
	if !errors.Is(opts.Validate(), ErrModeUnsupported) {
		t.Fatal("accepted an independent UUID client without PKCE")
	}
	foreign, err := NewIndependentBackend(options, "other")
	if err != nil {
		t.Fatal(err)
	}
	for _, sessions := range []SessionBackend{foreign, opts.Sessions} {
		_, err := app.NewBrowserClient(ApplicationOptions{ServerURL: "https://center.test", Storage: options.Storage,
			Sessions: sessions, StateCookie: CookieOptions{SecretKey: "state"}})
		if !errors.Is(err, ErrModeUnsupported) {
			t.Fatalf("unexpected backend accepted: %v", err)
		}
	}
}

// TestIndependentUUIDLifecycle checks local read cost, deadlines and exact logout scope. TestIndependentUUIDLifecycle 验证本地读取开销、期限及精确注销范围。
func TestIndependentUUIDLifecycle(t *testing.T) {
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	app := Application{Deployment: DeploymentHTTP, ClientID: "alpha", SecretKey: "request",
		CallbackURL: "https://alpha.test/callback", LogoutCallbackURL: "https://alpha.test/notify"}
	browser, err := app.NewBrowserClient(ApplicationOptions{Storage: store, ServerURL: "https://center.test",
		StateCookie: CookieOptions{SecretKey: "state"}})
	if err != nil {
		t.Fatal(err)
	}
	local := browser.shared.Sessions
	replica, err := NewIndependentBackend(SessionBackendOptions{Storage: store, Namespace: app.ClientID}, app.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	grant := SessionGrant{Independent: true, ClientID: app.ClientID, CenterID: "1001", CenterSessionID: "first", ExpiresAt: time.Now().Add(time.Hour)}
	create := func(backend SessionBackend, g SessionGrant) *SessionInfo {
		t.Helper()
		info, err := backend.Create(ctx, SessionCreate{LoginID: "001:张三", ClientID: app.ClientID, Grant: &g})
		if err != nil || info == nil || !validSharedToken(info.Token) || !info.ExpiresAt.Equal(g.ExpiresAt) || info.DeviceID != "" {
			t.Fatalf("unexpected application session: %v", err)
		}
		return info
	}
	first, second := create(local, grant), create(replica, grant)
	other := grant
	other.CenterSessionID = "second"
	third := create(local, other)
	if first.Token == second.Token || first.Token == third.Token {
		t.Fatal("application tokens must be independent")
	}
	request := httptest.NewRequest(http.MethodGet, "https://alpha.test/orders", nil)
	request.AddCookie(&http.Cookie{Name: browser.shared.Cookie.Name, Value: second.Token})
	store.reads, store.writes, store.ttlReads = 0, 0, 0
	if id, err := browser.ResolveLoginID(request); err != nil || id != "001:张三" || store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("protected page expected one read and no renewal: %v", err)
	}
	if err := local.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: first.Token}); err != nil {
		t.Fatal(err)
	}
	if info, err := replica.Resolve(ctx, first.Token); err != nil || info != nil {
		t.Fatal("local logout did not remove the selected token")
	}
	if info, err := replica.Resolve(ctx, second.Token); err != nil || info == nil {
		t.Fatal("local logout crossed token boundaries")
	}
	key := local.(*independentBackend).prefix + "links:" + sessionDigest(grant.CenterID) + ":" + sessionDigest(grant.CenterSessionID)
	raw, err := readBindingBytes(ctx, store, key)
	var links map[string]time.Time
	if err != nil || json.Unmarshal(raw, &links) != nil || len(links) != 1 || !links[sessionDigest(second.Token)].Equal(second.ExpiresAt) {
		t.Fatalf("unexpected index after single logout: %v", err)
	}
	fourth := create(local, grant)
	for range 2 {
		if err := replica.(GrantRevoker).RevokeGrant(ctx, grant); err != nil {
			t.Fatal(err)
		}
	}
	for _, session := range []*SessionInfo{first, second, fourth} {
		if info, err := local.Resolve(ctx, session.Token); err != nil || info != nil {
			t.Fatal("revoked application session survived")
		}
	}
	if info, err := replica.Resolve(ctx, third.Token); err != nil || info == nil || info.Grant.CenterSessionID != other.CenterSessionID {
		t.Fatal("notification affected another browser")
	}
	if _, err := local.Create(ctx, SessionCreate{LoginID: "001", ClientID: app.ClientID, Grant: &grant}); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("late response after logout: %v", err)
	}
}

// independentRaceStore interleaves notifications with index registration and simulates a failed delete. independentRaceStore 交错执行注销与索引登记，并模拟删除失败。
type independentRaceStore struct {
	*MemoryStorage
	beforeLink func()
	failDelete bool
}

// CompareAndSwapBytes injects one competing operation before the link write. CompareAndSwapBytes 在关联写入前插入一次并发操作。
func (s *independentRaceStore) CompareAndSwapBytes(ctx context.Context, key string, old, next []byte, ttl time.Duration) (bool, error) {
	if s.beforeLink != nil && strings.Contains(key, ":links:") {
		hook := s.beforeLink
		s.beforeLink = nil
		hook()
	}
	return s.MemoryStorage.CompareAndSwapBytes(ctx, key, old, next, ttl)
}

// Delete simulates a transient session storage failure. Delete 模拟一次会话存储故障。
func (s *independentRaceStore) Delete(ctx context.Context, keys ...string) error {
	if s.failDelete {
		return ErrStorageUnavailable
	}
	return s.MemoryStorage.Delete(ctx, keys...)
}

// TestIndependentLogoutRetry verifies delivery before registration, write conflicts and recoverable failure. TestIndependentLogoutRetry 验证提前通知、写入冲突及失败重试。
func TestIndependentLogoutRetry(t *testing.T) {
	ctx := context.Background()
	store := &independentRaceStore{MemoryStorage: NewMemoryStorage()}
	options := SessionBackendOptions{Storage: store}
	local, err := NewIndependentBackend(options, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	replica, err := NewIndependentBackend(options, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	g := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "one"}
	req := SessionCreate{LoginID: "42", ClientID: "alpha", Grant: &g}
	notify := func() {
		t.Helper()
		if err := replica.(GrantRevoker).RevokeGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}
	store.beforeLink = notify
	if info, err := local.Create(ctx, req); info != nil || !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("revoked during exchange: %v", err)
	}
	g.CenterSessionID = "two"
	var other *SessionInfo
	store.beforeLink = func() {
		var err error
		other, err = replica.Create(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
	}
	session, err := local.Create(ctx, req)
	if err != nil || other == nil {
		t.Fatalf("conflicting login: %v", err)
	}
	store.failDelete = true
	if err := replica.(GrantRevoker).RevokeGrant(ctx, g); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("acknowledged failed cleanup: %v", err)
	}
	store.failDelete = false
	notify()
	for _, token := range []string{session.Token, other.Token} {
		if info, err := local.Resolve(ctx, token); err != nil || info != nil {
			t.Fatalf("retry missed a session: %v", err)
		}
	}
}

// TestIndependentTerminalRemoval preserves concurrent replacements and drops the last empty index. TestIndependentTerminalRemoval 保留并发替换的终端，并删除最后一个空索引。
func TestIndependentTerminalRemoval(t *testing.T) {
	ctx := context.Background()
	store := &independentRaceStore{MemoryStorage: NewMemoryStorage()}
	local, err := NewIndependentBackend(SessionBackendOptions{Storage: store}, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	g := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "alice", CenterSessionID: "one"}
	req := SessionCreate{LoginID: "42", ClientID: g.ClientID, Grant: &g}
	first, err := local.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var replacement *SessionInfo
	store.beforeLink = func() {
		replacement, err = local.Create(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := revokeTerminal(ctx, local, first); err != nil || replacement == nil {
		t.Fatalf("replacement during removal: %v", err)
	}
	key := local.(*independentBackend).prefix + "links:" + sessionDigest(g.CenterID) + ":" + sessionDigest(g.CenterSessionID)
	raw, err := readBindingBytes(ctx, store, key)
	var links map[string]time.Time
	if err != nil || json.Unmarshal(raw, &links) != nil || len(links) != 1 || !links[sessionDigest(replacement.Token)].Equal(replacement.ExpiresAt) {
		t.Fatalf("replacement missing from index: %v", err)
	}
	if err := revokeTerminal(ctx, local, replacement); err != nil {
		t.Fatal(err)
	}
	if raw, err := readBindingBytes(ctx, store, key); err != nil || raw != nil {
		t.Fatalf("empty index retained: %v", err)
	}
}

// TestIndependentBasicStorage checks revocation on adapters without conditional writes. TestIndependentBasicStorage 验证无条件写扩展的适配器也能撤销会话。
func TestIndependentBasicStorage(t *testing.T) {
	ctx := context.Background()
	store := &basicSSOStorage{inner: NewMemoryStorage()}
	local, err := NewIndependentBackend(SessionBackendOptions{Storage: store}, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	g := SessionGrant{Independent: true, ClientID: "alpha", CenterID: "user", CenterSessionID: "one"}
	req := SessionCreate{LoginID: "42", ClientID: g.ClientID, Grant: &g}
	session, err := local.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := local.Resolve(ctx, session.Token); err != nil || info == nil || !info.Grant.ExpiresAt.IsZero() {
		t.Fatalf("local session with unbounded grant: %v", err)
	}
	if err := local.(GrantRevoker).RevokeGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if info, err := local.Resolve(ctx, session.Token); err != nil || info != nil {
		t.Fatal("unchecked revocation marker")
	}
	if _, err := local.Create(ctx, req); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("late exchange: %v", err)
	}
}
