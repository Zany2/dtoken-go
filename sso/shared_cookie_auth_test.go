package sso

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	dtoken "github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestSharedCookieAuth verifies that separate engines read the same browser login without a second mapping. TestSharedCookieAuth 验证独立引擎无需第二套映射即可共享浏览器登录。
func TestSharedCookieAuth(t *testing.T) {
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	newSite := func() (*dtoken.Auth, HTTPOptions) {
		t.Helper()
		auth, err := dtoken.NewBuilder().AuthType("company").Storage(store).
			Timeout(300).AutoRenew(false).IsPrintBanner(false).BuildInstance()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(auth.Close)
		opts, err := NewSharedCookieAuthOptions(auth, CookieOptions{Domain: "example.com", Secure: true})
		if err != nil || opts.Cookie.MaxAge != 5*time.Minute {
			t.Fatalf("expected cookie capped at the engine timeout, got %v: %v", opts.Cookie.MaxAge, err)
		}
		return auth, opts
	}
	auth, opts := newSite()
	peer, local := newSite()
	app := Application{ClientID: "orders", Origin: "https://orders.example.com", Deployment: DeploymentSharedCookie, SecretKey: "request-key"}
	browser, err := app.NewBrowserClient(ApplicationOptions{
		Sessions: local.Sessions, Cookie: local.Cookie, Storage: store, ServerURL: "https://login.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	const subject = "001:张三"
	first, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	second, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject})
	if err != nil || !validSharedToken(first.Token) || !validSharedToken(second.Token) || first.Token == second.Token {
		t.Fatalf("expected independent browser UUIDs: %v", err)
	}
	if ttl, err := peer.GetTokenTTL(ctx, first.Token); err != nil || ttl <= 0 || ttl > 60 {
		t.Fatalf("engine TTL = %d: %v", ttl, err)
	}
	tokens, err := peer.GetTokenValueListByLoginID(ctx, subject, false)
	if err != nil || len(tokens) != 2 || !slices.Contains(tokens, first.Token) || !slices.Contains(tokens, second.Token) {
		t.Fatalf("expected two engine terminals: %v", err)
	}
	if raw, err := store.Get(ctx, "dtoken:sso:shared:v1:company:token:"+sessionDigest(first.Token)); err != nil || raw != nil {
		t.Fatalf("unexpected lightweight session mapping: %v", err)
	}

	r := httptest.NewRequest(http.MethodGet, app.Origin+"/orders", nil)
	r.AddCookie(&http.Cookie{Name: opts.Cookie.Name, Value: first.Token})
	store.reads, store.writes, store.ttlReads = 0, 0, 0
	info, err := browser.ResolveSession(r)
	if err != nil || info == nil || info.LoginID != subject || info.CenterSessionID != sessionDigest(first.Token) ||
		store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("expected one engine read, got GET=%d SET=%d TTL=%d: %v", store.reads, store.writes, store.ttlReads, err)
	}
	store.reads = 0
	if id, err := browser.ResolveLoginID(r); err != nil || id != subject || store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("identity check should only read the primary record: %v", err)
	}
	duplicate := r.Clone(ctx)
	duplicate.AddCookie(&http.Cookie{Name: opts.Cookie.Name, Value: second.Token})
	if id, err := browser.ResolveLoginID(duplicate); err != nil || id != "" || store.reads != 1 {
		t.Fatalf("duplicate cookies reached the engine: %v", err)
	}

	if err := auth.Manager().Kickout(ctx, first.Token); err != nil {
		t.Fatal(err)
	}
	if id, err := browser.ResolveLoginID(r); err != nil || id != "" {
		t.Fatalf("identity lookup accepted the removed terminal: %v", err)
	}
	if got, err := browser.ResolveSession(r); err != nil || got != nil || !peer.IsLogin(ctx, second.Token) {
		t.Fatalf("kickout did not isolate the first browser: %v", err)
	}
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionAccount, LoginID: subject}); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("account logout: %v", err)
	}
	for range 2 {
		if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: second.Token}); err != nil {
			t.Fatal(err)
		}
	}
	if peer.IsLogin(ctx, second.Token) {
		t.Fatal("engine still accepts a logged-out browser")
	}
}

// TestSharedCookieAuthPolicy checks engine replacement and account bans through the SSO backend. TestSharedCookieAuthPolicy 验证 SSO 后端遵循引擎的顶替和账号封禁策略。
func TestSharedCookieAuthPolicy(t *testing.T) {
	auth, err := dtoken.NewBuilder().IsConcurrent(false).AutoRenew(false).IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	opts, err := NewSharedCookieAuthOptions(auth, CookieOptions{Domain: "example.com", MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	login := SessionCreate{LoginID: "alice"}
	first, err := opts.Sessions.Create(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	next, err := opts.Sessions.Create(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := opts.Sessions.Resolve(ctx, first.Token); err != nil || info != nil {
		t.Fatalf("replaced token still active: %v", err)
	}
	if ttl, err := auth.GetTokenTTL(ctx, next.Token); err != nil || ttl <= 0 || ttl > 60 {
		t.Fatalf("cookie lifetime not applied to the engine: %d, %v", ttl, err)
	}
	if err := auth.Manager().Disable(ctx, login.LoginID, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := opts.Sessions.Create(ctx, login); !errors.Is(err, ErrAuthorizationDenied) || !errors.Is(err, derror.ErrAccountDisabled) {
		t.Fatalf("expected account ban and SSO denial: %v", err)
	}
}

// TestSharedCookieAuthBeforeReplacement verifies that only approved submissions can replace an existing browser. TestSharedCookieAuthBeforeReplacement 验证只有通过授权的提交才能顶替原浏览器。
func TestSharedCookieAuthBeforeReplacement(t *testing.T) {
	const origin = "https://login.example.com"
	const app = "https://orders.example.com"
	ctx := context.Background()
	auth, err := dtoken.NewBuilder().IsConcurrent(false).AutoRenew(false).IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	opts, err := NewSharedCookieAuthOptions(auth, CookieOptions{Domain: "example.com", Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	opts.LoginPageURL = "/login"
	opts.Clients["orders"] = Client{SharedCookie: true, SecretKey: "key", AllowOrigins: []string{app}}
	var allowed bool
	var policyErr error
	calls := 0
	opts.AuthorizationPolicy = func(_ context.Context, req AuthorizationRequest) (AuthorizationDecision, error) {
		calls++
		if req.LoginID != "alice" || req.ClientID != "orders" || !auth.IsLogin(ctx, original.Token) {
			t.Fatal("policy did not see the original active login and verified subject")
		}
		return AuthorizationDecision{Allowed: allowed}, policyErr
	}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	login, err := center.LoginHandler(origin, func(context.Context, string, string) (string, error) { return "alice", nil })
	if err != nil {
		t.Fatal(err)
	}
	p := opts.Params
	form := func() string {
		query := url.Values{p.Client: {"orders"}, p.Deployment: {string(DeploymentSharedCookie)}, p.Redirect: {app + "/orders"}, p.SharedCookieMiss: {"1"}}
		query = opts.ReplayProtection.stamp(query, p, ActionAuthorize)
		back := opts.Endpoints.Authorize + "?" + NewSignerWithParams("key", p).AttachSign(query).Encode()
		return url.Values{p.Back: {back}, p.Name: {"alice"}, p.Password: {"password"}}.Encode()
	}
	submit := func(body string, status int) *http.Response {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, origin+"/login", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		ginTestHandler(login)(w, r)
		resp := w.Result()
		if w.Code != status {
			t.Fatalf("login returned %d, want %d", w.Code, status)
		}
		if status != http.StatusSeeOther && (len(resp.Cookies()) != 0 || resp.Header.Get("Location") != "") {
			t.Fatal("rejected login published a cookie or redirect")
		}
		return resp
	}

	denied := form()
	submit(denied, http.StatusForbidden)
	allowed = true
	submit(denied, http.StatusUnauthorized)
	policyErr = errors.New("policy unavailable")
	submit(form(), http.StatusServiceUnavailable)
	if calls != 2 || !auth.IsLogin(ctx, original.Token) {
		t.Fatal("denial, replay or policy failure changed the original login")
	}

	policyErr = nil
	accepted := form()
	cookies := submit(accepted, http.StatusSeeOther).Cookies()
	if len(cookies) != 1 || auth.IsLogin(ctx, original.Token) || !auth.IsLogin(ctx, cookies[0].Value) {
		t.Fatal("approved login did not replace the original terminal")
	}
	submit(accepted, http.StatusUnauthorized)
	if calls != 3 || !auth.IsLogin(ctx, cookies[0].Value) {
		t.Fatal("repeated form changed the approved login")
	}
}

// TestSharedCookieAuthProfile binds profile access to the original browser and subject. TestSharedCookieAuthProfile 验证资料查询必须匹配原浏览器和账号。
func TestSharedCookieAuthProfile(t *testing.T) {
	auth, err := dtoken.NewBuilder().AutoRenew(false).IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	opts, err := NewSharedCookieAuthOptions(auth, CookieOptions{Domain: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	client := Client{ClientID: "orders", SharedCookie: true, SecretKey: "key", AllowOrigins: []string{"https://orders.example.com"}}
	opts.Clients[client.ClientID] = client
	loads := 0
	opts.LoadUser = func(_ context.Context, id, subject string) (map[string]any, error) {
		loads++
		return map[string]any{"subject": subject}, nil
	}
	server := NewServer()
	defer server.Close()
	center, err := NewHTTPServerChecked(server, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	session, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	query := func(subject string) (*UserProfile, error) {
		data, err := json.Marshal(profileQuery{CenterID: subject, CenterSessionID: session.CenterSessionID})
		if err != nil {
			t.Fatal(err)
		}
		return center.currentUser(ctx, &client, data)
	}
	if got, err := query("alice"); err != nil || got == nil || got.CenterID != "alice" {
		t.Fatalf("active profile: %v", err)
	}
	if _, err := query("bob"); !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("mismatched identity: %v", err)
	}
	if err := auth.Manager().Logout(ctx, session.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := query("alice"); !errors.Is(err, ErrSessionRevoked) || loads != 1 {
		t.Fatalf("revoked profile: %v, loads=%d", err, loads)
	}
}

// TestSharedCookieAuthBoundaries checks fixed expiry, configuration and engine ownership. TestSharedCookieAuthBoundaries 校验固定期限、配置和引擎生命周期。
func TestSharedCookieAuthBoundaries(t *testing.T) {
	cookie := CookieOptions{Domain: "example.com", MaxAge: time.Minute}
	if _, err := NewSharedCookieAuthOptions(nil, cookie); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("missing auth: %v", err)
	}
	sliding, err := dtoken.NewBuilder().IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer sliding.Close()
	if _, err := NewSharedCookieAuthOptions(sliding, cookie); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("automatic renewal: %v", err)
	}
	auth, err := dtoken.NewBuilder().AutoRenew(false).IsPrintBanner(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	for _, invalid := range []CookieOptions{{}, {Domain: cookie.Domain, SecretKey: "key"}, {Domain: cookie.Domain, MaxAge: -1}} {
		if _, err := NewSharedCookieAuthOptions(auth, invalid); !errors.Is(err, ErrSSOConfig) {
			t.Fatalf("invalid cookie: %v", err)
		}
	}
	opts, err := NewSharedCookieAuthOptions(auth, cookie)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", Grant: &SessionGrant{}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("application grant: %v", err)
	}
	if _, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(-time.Minute)}); !errors.Is(err, ErrRequestExpired) {
		t.Fatalf("expired login: %v", err)
	}
	opts.Clients["ticket"] = Client{SecretKey: "key", SharedStore: true, RedirectURIs: []string{"https://app.test/callback"}}
	if !errors.Is(opts.Validate(), ErrModeUnsupported) {
		t.Fatal("accepted a ticket application")
	}
	auth.Close()
	if _, err := NewSharedCookieAuthOptions(auth, cookie); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("closed auth: %v", err)
	}
	if _, err := opts.Sessions.Resolve(ctx, "550e8400-e29b-41d4-a716-446655440000"); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("engine failure treated as a missing login: %v", err)
	}
}
