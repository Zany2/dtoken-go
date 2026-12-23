package sso

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// sharedTokenStore counts operations on the protected request path. sharedTokenStore 统计受保护请求的存储访问次数。
type sharedTokenStore struct {
	*MemoryStorage
	reads, writes, ttlReads int
}

// Get counts session lookups. Get 统计会话读取次数。
func (s *sharedTokenStore) Get(ctx context.Context, key string) (any, error) {
	s.reads++
	return s.MemoryStorage.Get(ctx, key)
}

// Set counts mapping writes. Set 统计映射写入次数。
func (s *sharedTokenStore) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	s.writes++
	return s.MemoryStorage.Set(ctx, key, value, ttl)
}

// TTL detects additional expiration lookups. TTL 检测额外的过期时间查询。
func (s *sharedTokenStore) TTL(ctx context.Context, key string) (time.Duration, error) {
	s.ttlReads++
	return s.MemoryStorage.TTL(ctx, key)
}

// TestSharedCookiePlainToken verifies the cross-language format and single-read identity lookup. TestSharedCookiePlainToken 验证跨语言存储格式和单次读取鉴权。
func TestSharedCookiePlainToken(t *testing.T) {
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	options := SessionBackendOptions{Storage: store, Namespace: "company", MaxAge: time.Hour}
	opts, err := NewCenterOptions(options, CookieOptions{Domain: "example.com", Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := NewSharedCookieBackend(options)
	if err != nil {
		t.Fatal(err)
	}
	app := Application{ClientID: "orders", Origin: "https://orders.example.com", Deployment: DeploymentSharedCookie, SecretKey: "request-key"}
	browser, err := app.NewBrowserClient(ApplicationOptions{Sessions: sessions, Cookie: opts.Cookie, Storage: store, ServerURL: "https://login.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	const subject = "001:张三"
	first, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject})
	if err != nil || first.Token == second.Token || store.writes != 2 {
		t.Fatalf("expected one mapping per browser: %v", err)
	}
	digest := sha256.Sum256([]byte(first.Token))
	key := "dtoken:sso:shared:v1:company:token:" + hex.EncodeToString(digest[:])
	raw, err := store.MemoryStorage.Get(ctx, key)
	if err != nil || raw != subject {
		t.Fatalf("expected a plain login ID: %v", err)
	}
	if ttl, err := store.MemoryStorage.TTL(ctx, key); err != nil || ttl <= 0 || ttl > time.Minute {
		t.Fatalf("unexpected session TTL %v: %v", ttl, err)
	}

	r := httptest.NewRequest(http.MethodGet, app.Origin+"/orders", nil)
	r.AddCookie(&http.Cookie{Name: opts.Cookie.Name, Value: first.Token})
	info, err := browser.ResolveSession(r)
	if err != nil || info == nil || info.LoginID != subject || info.CenterSessionID != first.CenterSessionID ||
		store.reads != 1 || store.ttlReads != 0 || store.writes != 2 {
		t.Fatalf("expected one GET and no renewal: %v", err)
	}
	store.reads = 0
	if id, err := browser.ResolveLoginID(r); err != nil || id != subject || store.reads != 1 || store.ttlReads != 0 || store.writes != 2 {
		t.Fatalf("expected a single identity read without renewal: %v", err)
	}
	if err := sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionAccount, LoginID: subject}); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("account logout: %v", err)
	}
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: first.Token}); err != nil {
		t.Fatal(err)
	}
	if got, err := browser.ResolveSession(r); err != nil || got != nil {
		t.Fatal("revoked browser still authenticated")
	}
	if got, err := sessions.Resolve(ctx, second.Token); err != nil || got == nil || got.LoginID != subject {
		t.Fatal("other browser lost its session")
	}
	if err := store.Expire(ctx, "dtoken:sso:shared:v1:company:token:"+second.CenterSessionID, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := sessions.Resolve(ctx, second.Token); err != nil || got != nil {
		t.Fatal("expired mapping still authenticated")
	}
}

// TestSharedCookieUUID checks the published lookup example and separates browser tokens from session references. TestSharedCookieUUID 验证公开的查询示例并区分浏览器令牌和会话关联标识。
func TestSharedCookieUUID(t *testing.T) {
	const token = "550e8400-e29b-41d4-a716-446655440000"
	const digest = "a3a9e1ed9732cab28868127be00f1ce921acaefdd5c3b23a6e9e0072bd9c1a34"
	const key = "dtoken:sso:shared:v1:company:token:" + digest
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	sessions, err := NewSharedCookieBackend(SessionBackendOptions{Storage: store, Namespace: "company"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, key, "001:张三", time.Minute); err != nil {
		t.Fatal(err)
	}

	resolver := sessions.(CenterSessionResolver)
	for _, invalid := range []string{
		digest, strings.ToUpper(token), strings.ReplaceAll(token, "-", ""), "{" + token + "}",
		"550e8400-e29b-11d4-a716-446655440000", "550e8400-e29b-41d4-c716-446655440000",
	} {
		if got, err := sessions.Resolve(ctx, invalid); err != nil || got != nil {
			t.Fatalf("unexpected lookup for invalid token %q: %v", invalid, err)
		}
		if err := sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: invalid}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("invalid token accepted for revocation: %q", invalid)
		}
	}
	if got, err := resolver.ResolveCenterSession(ctx, token); err != nil || got != nil || store.reads != 0 {
		t.Fatal("invalid token or reference reached storage")
	}

	info, err := sessions.Resolve(ctx, token)
	if err != nil || info == nil || info.LoginID != "001:张三" || info.CenterSessionID != digest || store.reads != 1 {
		t.Fatalf("UUID lookup disagrees with the cross-language example: %v", err)
	}
	profile, err := resolver.ResolveCenterSession(ctx, digest)
	if err != nil || profile == nil || profile.LoginID != info.LoginID || profile.Token != "" {
		t.Fatalf("profile lookup by digest failed: %v", err)
	}
	if err := sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: token}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, key); err != nil || got != nil {
		t.Fatal("logout did not remove the documented Redis key")
	}
}

// TestSharedCookieBackendBoundaries rejects incompatible deployment and lifetime settings. TestSharedCookieBackendBoundaries 拒绝不兼容的部署和有效期配置。
func TestSharedCookieBackendBoundaries(t *testing.T) {
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: NewMemoryStorage()}, CookieOptions{Domain: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(-time.Minute)}); !errors.Is(err, ErrRequestExpired) {
		t.Fatal("expired login accepted")
	}
	if _, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", Grant: &SessionGrant{}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("application grant accepted")
	}
	if info, err := opts.Sessions.Resolve(ctx, "v1.old.signature"); err != nil || info != nil {
		t.Fatal("signed cookie accepted as a raw token")
	}
	opts.Cookie.SecretKey = "unused"
	if !errors.Is(opts.Validate(), ErrSSOConfig) {
		t.Fatal("conflicting cookie signing key accepted")
	}
	opts.Cookie.SecretKey = ""
	opts.Clients["ticket"] = Client{SecretKey: "key", SharedStore: true, RedirectURIs: []string{"https://app.test/callback"}}
	if !errors.Is(opts.Validate(), ErrModeUnsupported) {
		t.Fatal("browser-only backend accepted a ticket application")
	}
}
