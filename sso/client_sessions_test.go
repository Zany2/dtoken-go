package sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

// bindingRaceStorage lets a second replica commit immediately before the first write. bindingRaceStorage 让第二个副本在首次写入前提交变更。
type bindingRaceStorage struct {
	*MemoryStorage
	before   func()
	attempts int
	conflict bool
	failure  error
}

// CompareAndSwapBytes injects conflicts or failures without timing assumptions. CompareAndSwapBytes 注入冲突或写入故障，不依赖时序。
func (s *bindingRaceStorage) CompareAndSwapBytes(ctx context.Context, key string, expected, next []byte, ttl time.Duration) (bool, error) {
	s.attempts++
	if s.conflict || s.failure != nil {
		return false, s.failure
	}
	if before := s.before; before != nil {
		s.before = nil
		before()
	}
	return s.MemoryStorage.CompareAndSwapBytes(ctx, key, expected, next, ttl)
}

// bindingTestCodec models an in-place decoder and a missing encoded index. bindingTestCodec 模拟原地解码和未生成索引数据的情况。
type bindingTestCodec struct {
	JSONCodec
	omitIndex bool
}

// Decode reuses the input buffer after decoding an index. Decode 在解码索引后复用输入缓冲区。
func (c *bindingTestCodec) Decode(data []byte, target any) error {
	err := c.JSONCodec.Decode(data, target)
	if _, ok := target.(*[]ClientSession); ok {
		clear(data)
	}
	return err
}

// Encode can return a nil payload for a nonempty index. Encode 可模拟非空索引被编码成 nil。
func (c *bindingTestCodec) Encode(value any) ([]byte, error) {
	if _, ok := value.([]ClientSession); ok && c.omitIndex {
		return nil, nil
	}
	return c.JSONCodec.Encode(value)
}

// TestBindingCodecSnapshot keeps the stored index intact through decoding and failed encoding. TestBindingCodecSnapshot 验证解码和编码失败均不会破坏已存索引。
func TestBindingCodecSnapshot(t *testing.T) {
	ctx := context.Background()
	codec := &bindingTestCodec{}
	server := NewServer(WithCodec(codec))
	defer server.Close()
	registerNotificationClients(t, server, "alpha", "beta")
	for range 2 {
		if bindings, err := server.GetClientSessions(ctx, "alice"); err != nil || len(bindings) != 2 {
			t.Fatalf("index changed during read: %+v %v", bindings, err)
		}
	}
	codec.omitIndex = true
	if err := server.saveClientSession(ctx, &ClientSession{LoginID: "alice", ClientID: "gamma"}, 0); !errors.Is(err, ErrSerializeFailed) {
		t.Fatalf("missing index payload: %v", err)
	}
	if bindings, err := server.GetClientSessions(ctx, "alice"); err != nil || len(bindings) != 2 {
		t.Fatalf("lost original index: %+v %v", bindings, err)
	}
}

// TestBindingReplicaMerge checks concurrent registration and the distinct-client limit. TestBindingReplicaMerge 检查并发登记与不同应用数量上限。
func TestBindingReplicaMerge(t *testing.T) {
	ctx := context.Background()
	for _, limit := range []int{1, 2} {
		store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage()}
		first := NewServer(WithStorage(store))
		peer := NewServer(WithStorage(store.MemoryStorage))
		t.Cleanup(func() {
			_ = first.Close()
			_ = peer.Close()
		})
		for _, id := range []string{"alpha", "beta"} {
			client := newTestClient()
			client.ClientID = id
			if err := first.RegisterClient(client); err != nil {
				t.Fatal(err)
			}
		}
		callback := newTestClient().RedirectURIs[0]
		store.before = func() {
			if _, err := peer.RegisterClientSession(ctx, "alice", "beta", callback); err != nil {
				t.Fatal(err)
			}
		}
		center := NewHTTPServer(first, HTTPOptions{ServerOptions: ServerOptions{MaxRegisteredClient: limit}})
		_, err := center.registerClientSession(ctx, "alice", "alpha", callback)
		if limit == 1 && !errors.Is(err, ErrClientSessionLimit) || limit == 2 && err != nil {
			t.Fatalf("limit %d: %v", limit, err)
		}
		if limit == 1 && store.attempts != 1 || limit == 2 && store.attempts != 2 {
			t.Fatalf("unexpected write attempts for limit %d: %d", limit, store.attempts)
		}
		bindings, err := peer.GetClientSessions(ctx, "alice")
		if err != nil || len(bindings) != limit || bindings[0].ClientID != "beta" || limit == 2 && bindings[1].ClientID != "alpha" {
			t.Fatalf("lost concurrent binding: %+v %v", bindings, err)
		}
	}
}

// TestBindingRenewalOrder preserves the newer timestamp and deadline when an older request commits last. TestBindingRenewalOrder 验证早到的请求后提交时不会回退更新时间和期限。
func TestBindingRenewalOrder(t *testing.T) {
	ctx := context.Background()
	store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage()}
	first := NewServer(WithStorage(store))
	peer := NewServer(WithStorage(store.MemoryStorage))
	defer first.Close()
	defer peer.Close()
	early := ClientSession{LoginID: "alice", ClientID: "app", CenterSessionID: "one", CreateTime: 10, UpdateTime: 10, GrantExpiresAt: time.Now().Add(time.Minute)}
	later := early
	later.CreateTime, later.UpdateTime, later.GrantExpiresAt = 20, 20, time.Now().Add(time.Hour)
	store.before = func() {
		if err := peer.saveClientSession(ctx, &later, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.saveClientSession(ctx, &early, 1); err != nil {
		t.Fatal(err)
	}
	if early.CreateTime != later.CreateTime || early.UpdateTime != later.UpdateTime || !early.GrantExpiresAt.Equal(later.GrantExpiresAt) {
		t.Fatalf("renewal regressed: %+v", early)
	}
}

// TestBindingLimitAfterConsumption keeps a credential consumed when another center takes the last slot. TestBindingLimitAfterConsumption 验证其他中心占满名额后凭证仍保持已消费状态。
func TestBindingLimitAfterConsumption(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []Mode{ModeTicket, ModeOAuth2} {
		issuer, app, client := directExchangeTestClient(t, mode, false)
		req := sharedStoreCredential(t, issuer, app, client)
		other := *client
		other.ClientID = "other-app"
		if err := issuer.RegisterClient(&other); err != nil {
			t.Fatal(err)
		}
		service := app.config.ExchangeService
		service.options.MaxRegisteredClient = 1
		calls := 0
		service.options.EnrichExchangeResult = func(ctx context.Context, _ string, result *TicketExchangeResult) error {
			calls++
			_, err := issuer.RegisterClientSession(ctx, result.LoginID, other.ClientID, app.config.LogoutCallbackURL)
			return err
		}
		if _, err := app.ExchangeCredential(ctx, req); !errors.Is(err, ErrClientSessionLimit) || calls != 1 {
			t.Fatalf("%s registration: calls=%d err=%v", mode, calls, err)
		}
		if bindings, err := issuer.GetClientSessions(ctx, "alice"); err != nil || len(bindings) != 1 || bindings[0].ClientID != other.ClientID {
			t.Fatalf("%s unexpected bindings: %+v %v", mode, bindings, err)
		}
		if err := issuer.ClearClientSessions(ctx, "alice"); err != nil {
			t.Fatal(err)
		}
		if _, err := app.ExchangeCredential(ctx, req); err == nil || calls != 1 {
			t.Fatalf("%s consumed credential was reused", mode)
		}
	}
}

// TestBindingWriteFailures bounds conflicts and returns storage errors immediately. TestBindingWriteFailures 验证冲突次数有上限且存储错误立即返回。
func TestBindingWriteFailures(t *testing.T) {
	ctx := context.Background()
	store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage(), conflict: true}
	server := NewServer(WithStorage(store))
	defer server.Close()
	session := &ClientSession{LoginID: "alice", ClientID: "app"}
	if err := server.saveClientSession(ctx, session, 0); !errors.Is(err, ErrStorageUnavailable) || store.attempts != bindingWriteAttempts {
		t.Fatalf("conflict attempts = %d, error = %v", store.attempts, err)
	}

	store.attempts, store.conflict, store.failure = 0, false, errors.New("write failed")
	if err := server.saveClientSession(ctx, session, 0); !errors.Is(err, store.failure) || !errors.Is(err, ErrStorageUnavailable) || store.attempts != 1 {
		t.Fatalf("failure attempts = %d, error = %v", store.attempts, err)
	}
	if sessions, err := server.GetClientSessions(ctx, "alice"); err != nil || len(sessions) != 0 {
		t.Fatalf("unexpected fallback write: %+v %v", sessions, err)
	}
}

// TestAccountLogoutRenewal protects a new registration even at the same callback URL. TestAccountLogoutRenewal 保护回调地址相同的新登记。
func TestAccountLogoutRenewal(t *testing.T) {
	ctx := context.Background()
	store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage()}
	server := NewServer(WithStorage(store))
	peer := NewServer(WithStorage(store.MemoryStorage))
	defer server.Close()
	defer peer.Close()
	registerNotificationClients(t, server, "alpha")
	old, err := server.GetClientSessions(ctx, "alice")
	if err != nil || len(old) != 1 || old[0].Revision == "" {
		t.Fatal("missing original binding")
	}
	calls := 0
	h := NewHTTPServer(server, HTTPOptions{
		CenterLogout: func(*http.Request, string) error { return nil },
		ServerOptions: ServerOptions{EnableSLO: true, LogoutHTTPClient: &http.Client{Transport: logoutReviewTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return notificationResponse(200, "ok"), nil
		})}},
	})
	store.before = func() {
		if _, err := peer.RegisterClientSession(ctx, "alice", "alpha", old[0].LogoutCallbackURL); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest("POST", "/internal/logout", nil)
	result, err := h.LogoutAccount(req, "alice")
	if !errors.Is(err, ErrLogoutTargetsChanged) || result.Stage != "cleanup" || result.Complete || result.BindingsCleared || !result.CenterRevoked || !result.CredentialsRevoked || calls != 1 {
		t.Fatalf("unexpected progress: %+v %v", result, err)
	}
	current, err := peer.GetClientSessions(ctx, "alice")
	if err != nil || len(current) != 1 || current[0].Revision == old[0].Revision {
		t.Fatalf("renewed registration lost: %+v %v", current, err)
	}
	result, err = h.LogoutAccount(req, "alice")
	if err != nil || !result.Complete || !result.BindingsCleared || calls != 2 {
		t.Fatalf("fresh logout: %+v %v", result, err)
	}
}

// TestBrowserCleanupReplicaMerge keeps another browser's grant and its deadline. TestBrowserCleanupReplicaMerge 保留其他浏览器的授权及其截止时间。
func TestBrowserCleanupReplicaMerge(t *testing.T) {
	ctx := context.Background()
	store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage()}
	server := NewServer(WithStorage(store))
	peer := NewServer(WithStorage(store.MemoryStorage))
	defer server.Close()
	defer peer.Close()
	first := ClientSession{LoginID: "alice", ClientID: "app", CenterSessionID: "one", GrantExpiresAt: time.Now().Add(time.Minute)}
	second := first
	second.CenterSessionID, second.GrantExpiresAt = "two", time.Now().Add(time.Hour)
	if err := server.saveClientSession(ctx, &first, 1); err != nil {
		t.Fatal(err)
	}
	store.before = func() {
		if err := peer.saveClientSession(ctx, &second, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.clearLogoutTargets(ctx, "alice", "one", []ClientSession{first}); err != nil {
		t.Fatal(err)
	}
	bindings, err := peer.GetClientSessions(ctx, "alice")
	if err != nil || len(bindings) != 1 || bindings[0].CenterSessionID != "two" {
		t.Fatalf("unexpected remaining bindings: %+v %v", bindings, err)
	}
	if ttl, err := store.TTL(ctx, server.getClientSessionIndexKey("alice")); err != nil || ttl < 59*time.Minute {
		t.Fatalf("remaining deadline: %v %v", ttl, err)
	}
	attempts := store.attempts
	store.failure = errors.New("unexpected write")
	if err := server.clearLogoutTargets(ctx, "alice", "one", []ClientSession{first}); err != nil || store.attempts != attempts {
		t.Fatalf("repeated cleanup rewrote another login: %v", err)
	}
	if err := server.clearLogoutTargets(ctx, "alice", "one", nil); err != nil || store.attempts != attempts {
		t.Fatalf("unrelated login rewritten: %v", err)
	}
	if err := server.clearLogoutTargets(ctx, "alice", "two", nil); !errors.Is(err, ErrLogoutTargetsChanged) {
		t.Fatalf("new target missed: %v", err)
	}
}

// TestMissingBindingCleanup checks that ordinary storage need not delete a missing index. TestMissingBindingCleanup 验证普通存储无需删除已不存在的索引。
func TestMissingBindingCleanup(t *testing.T) {
	store := &logoutReportStorage{Storage: NewMemoryStorage(), fail: "cleanup"}
	server := NewServer(WithStorage(store))
	defer server.Close()
	if err := server.clearLogoutTargets(context.Background(), "alice", "", nil); err != nil {
		t.Fatalf("empty cleanup attempted a delete: %v", err)
	}
}

// TestGrantReplicaExtension prevents a late retry from shortening an existing marker. TestGrantReplicaExtension 防止延迟重试缩短已有撤销标记的有效期。
func TestGrantReplicaExtension(t *testing.T) {
	ctx := context.Background()
	for _, permanent := range []bool{false, true} {
		store := &bindingRaceStorage{MemoryStorage: NewMemoryStorage()}
		first := testSessionBackend(t, store, "app").(*sessionBackend)
		peer := testSessionBackend(t, store.MemoryStorage, "app").(*sessionBackend)
		g := SessionGrant{Independent: true, ClientID: "app", CenterID: "alice", CenterSessionID: "login", ExpiresAt: time.Now().Add(time.Minute)}
		if err := first.RevokeGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		store.before = func() {
			long := g
			long.ExpiresAt = time.Now().Add(time.Hour)
			if permanent {
				long.ExpiresAt = time.Time{}
			}
			if err := peer.RevokeGrant(ctx, long); err != nil {
				t.Fatal(err)
			}
		}
		g.ExpiresAt = time.Now().Add(5 * time.Minute)
		if err := first.RevokeGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		ttl, err := store.TTL(ctx, first.grantKey(g))
		if err != nil || permanent && ttl != contract.TTLNoExpire || !permanent && ttl < 59*time.Minute {
			t.Fatalf("revocation lifetime: %v %v", ttl, err)
		}
	}
}
