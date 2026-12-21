package sso

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	"github.com/gin-gonic/gin"
)

// TestSharedStoreUUIDSessions checks application isolation, read counts and browser-specific logout. TestSharedStoreUUIDSessions 验证应用隔离、读取次数和按浏览器退出。
func TestSharedStoreUUIDSessions(t *testing.T) {
	ctx := context.Background()
	store := &sharedTokenStore{MemoryStorage: NewMemoryStorage()}
	options := SessionBackendOptions{Storage: store, Namespace: "company"}
	opts, err := NewSharedStoreCenterOptions(options, CookieOptions{Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := NewSharedStoreBackend(options)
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
	app := func(id string, backend SessionBackend) *BrowserClient {
		t.Helper()
		a := Application{ClientID: id, SecretKey: "key", Deployment: DeploymentSharedStore, CallbackURL: "https://" + id + ".test/sso/callback"}
		browser, err := a.NewBrowserClient(ApplicationOptions{
			Storage: NewMemoryStorage(), Sessions: backend, ServerURL: "https://login.center.test",
			StateCookie: CookieOptions{SecretKey: "state-key"}, ExchangeService: exchange,
		})
		if err != nil {
			t.Fatal(err)
		}
		return browser
	}
	alpha, beta := app("alpha", peer), app("beta", opts.Sessions)
	if err := alpha.RegisterRoutes(gin.New(), BrowserRoutes{AccountLogout: "/logout"}); !errors.Is(err, ErrLogoutScopeUnsupported) {
		t.Fatalf("account logout route: %v", err)
	}
	if _, err := alpha.shared.NewBrowserClient(BrowserClientOptions{}); !errors.Is(err, ErrPKCERequired) {
		t.Fatalf("missing PKCE: %v", err)
	}
	cfg := *alpha.shared
	cfg.Client.ExchangeService, err = NewExchangeService(server, DefaultExchangeOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); !errors.Is(err, ErrReplayProtectionConfig) {
		t.Fatalf("missing exchange replay protection: %v", err)
	}

	const subject = "001:张三"
	login := func() (*SessionInfo, *SessionInfo) {
		t.Helper()
		center, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: subject})
		if err != nil {
			t.Fatal(err)
		}
		terminal, err := alpha.shared.Sessions.Create(ctx, SessionCreate{
			LoginID: subject, ClientID: "alpha",
			Grant: &SessionGrant{CenterID: subject, CenterSessionID: center.CenterSessionID, ClientID: "alpha", ExpiresAt: time.Now().Add(time.Minute)},
		})
		if err != nil {
			t.Fatal(err)
		}
		return center, terminal
	}
	center, local := login()
	centerKey := "dtoken:sso:store:v2:center:company:token:" + sessionDigest(center.Token)
	appKey := "dtoken:sso:store:v2:app:company:" + sessionDigest("alpha") + ":token:" + sessionDigest(local.Token)
	for key, want := range map[string]string{centerKey: subject, appKey: subject, appKey + ":center": sessionDigest(center.Token)} {
		if raw, err := store.MemoryStorage.Get(ctx, key); err != nil || raw != want {
			t.Fatalf("unexpected plaintext mapping for %s: %v", key, err)
		}
	}
	if ttl, err := store.MemoryStorage.TTL(ctx, appKey); err != nil || ttl <= 0 || ttl > time.Minute {
		t.Fatalf("unexpected application TTL %v: %v", ttl, err)
	}
	resolve := func(browser *BrowserClient, token string) *SessionInfo {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "https://"+browser.app.config.ClientID+".test/", nil)
		r.AddCookie(&http.Cookie{Name: browser.shared.Cookie.Name, Value: token})
		info, err := browser.ResolveSession(r)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	r := httptest.NewRequest(http.MethodGet, "https://alpha.test/orders", nil)
	r.AddCookie(&http.Cookie{Name: alpha.shared.Cookie.Name, Value: local.Token})
	store.reads, store.writes, store.ttlReads = 0, 0, 0
	if id, err := alpha.ResolveLoginID(r); err != nil || id != subject || store.reads != 1 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("expected one GET without renewal: %v", err)
	}
	w := httptest.NewRecorder()
	router := gin.New()
	router.GET("/orders", alpha.RequireLogin(), func(c *gin.Context) { c.String(200, "%s", CurrentLoginID(c)) })
	router.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != subject || store.reads != 2 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatal("Gin identity lookup used more than one GET or changed the session")
	}
	duplicate := r.Clone(ctx)
	duplicate.AddCookie(&http.Cookie{Name: alpha.shared.Cookie.Name, Value: local.Token})
	if id, err := alpha.ResolveLoginID(duplicate); err != nil || id != "" || store.reads != 2 {
		t.Fatal("ambiguous cookies reached the identity store")
	}
	wrongApp := httptest.NewRequest(http.MethodGet, "https://beta.test/", nil)
	wrongApp.AddCookie(&http.Cookie{Name: beta.shared.Cookie.Name, Value: local.Token})
	if id, err := beta.ResolveLoginID(wrongApp); err != nil || id != "" {
		t.Fatal("identity lookup accepted another application's token")
	}
	store.reads = 0
	info := resolve(alpha, local.Token)
	if info == nil || info.LoginID != subject || info.Grant == nil || info.Grant.CenterSessionID != center.CenterSessionID ||
		!info.ExpiresAt.IsZero() || store.reads != 2 || store.writes != 0 || store.ttlReads != 0 {
		t.Fatalf("full session lookup: got %d GETs, %d writes, %d TTLs", store.reads, store.writes, store.ttlReads)
	}
	if resolve(beta, local.Token) != nil || resolve(alpha, center.Token) != nil {
		t.Fatal("application accepted another site's token")
	}
	if got, err := opts.Sessions.Resolve(ctx, local.Token); err != nil || got != nil {
		t.Fatal("center accepted an application token")
	}
	other, second := login()
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: center.Token}); err != nil {
		t.Fatal(err)
	}
	if resolve(alpha, local.Token) != nil || resolve(alpha, second.Token) == nil {
		t.Fatal("browser logout affected the wrong session")
	}
	if id, err := alpha.ResolveLoginID(r); err != nil || id != "" {
		t.Fatal("browser logout left the identity mapping active")
	}
	for _, key := range []string{appKey, appKey + ":center", centerKey, centerKey + ":apps"} {
		if raw, err := store.Get(ctx, key); err != nil || raw != nil {
			t.Fatalf("browser logout retained %s: %v", key, err)
		}
	}
	if err := store.Set(ctx, alpha.shared.Sessions.(*uuidSessionBackend).tokenPrefix+sessionDigest(second.Token)+":center", "invalid", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.shared.Sessions.Resolve(ctx, second.Token); !errors.Is(err, ErrSerializeFailed) {
		t.Fatalf("invalid application reference: %v", err)
	}
	if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: other.Token}); err != nil {
		t.Fatal(err)
	}
}

// TestSharedStoreBrowserIndex checks expiry bounds, local logout and registration races across replicas. TestSharedStoreBrowserIndex 验证期限上限、应用退出及跨副本登记冲突。
func TestSharedStoreBrowserIndex(t *testing.T) {
	for _, basic := range []bool{false, true} {
		memory := NewMemoryStorage()
		race := &bindingRaceStorage{MemoryStorage: memory}
		var store contract.Storage = race
		if basic {
			store = &basicSSOStorage{inner: memory}
		}
		options := SessionBackendOptions{Storage: store}
		backend, err := NewSharedStoreBackend(options)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		center, err := backend.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		alpha := backend.(*uuidSessionBackend).forClient("alpha")
		beta := backend.(*uuidSessionBackend).forClient("beta")
		request := func(id string) SessionCreate {
			return SessionCreate{LoginID: center.LoginID, ClientID: id, Grant: &SessionGrant{
				CenterID: center.LoginID, CenterSessionID: center.CenterSessionID, ClientID: id,
			}}
		}
		create := func(app *uuidSessionBackend) *SessionInfo {
			t.Helper()
			local, err := app.Create(ctx, request(app.clientID))
			if err != nil {
				t.Fatal(err)
			}
			ttl, err := store.TTL(ctx, app.tokenPrefix+sessionDigest(local.Token))
			if err != nil || ttl <= 0 || ttl > time.Minute || local.ExpiresAt.After(center.ExpiresAt) {
				t.Fatalf("application exceeded center deadline: %v, %v", ttl, err)
			}
			return local
		}
		var second *SessionInfo
		if basic {
			second = create(beta)
		} else {
			race.before = func() { second = create(beta) }
		}
		first := create(alpha)
		parallel := create(alpha)
		if second == nil {
			t.Fatal("missing concurrent application")
		}
		if err := alpha.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: first.Token}); err != nil {
			t.Fatal(err)
		}
		if got, err := alpha.Resolve(ctx, first.Token); err != nil || got != nil {
			t.Fatal("local logout retained the target token")
		}
		if got, err := alpha.Resolve(ctx, parallel.Token); err != nil || got == nil {
			t.Fatal("local logout removed a different terminal")
		}
		if got, err := beta.Resolve(ctx, second.Token); err != nil || got == nil {
			t.Fatal("local logout removed another application")
		}

		logout := func() {
			t.Helper()
			if err := backend.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: center.Token}); err != nil {
				t.Fatal(err)
			}
		}
		if basic {
			logout()
		} else {
			race.before = logout
		}
		if got, err := beta.Create(ctx, request("beta")); !errors.Is(err, ErrSessionRevoked) || got != nil {
			t.Fatalf("late callback survived browser logout: %v", err)
		}
		logout()
		if got, err := alpha.Resolve(ctx, parallel.Token); err != nil || got != nil {
			t.Fatal("browser logout missed a parallel callback")
		}
		if got, err := beta.Resolve(ctx, second.Token); err != nil || got != nil {
			t.Fatal("browser logout missed a concurrent registration")
		}
	}
}

// TestSharedStoreUUIDConfig checks the standalone center's deployment restrictions. TestSharedStoreUUIDConfig 检查轻量中心的部署约束。
func TestSharedStoreUUIDConfig(t *testing.T) {
	options := SessionBackendOptions{Storage: NewMemoryStorage()}
	for _, cookie := range []CookieOptions{{Domain: "example.com"}, {SecretKey: "key"}, {SameSite: http.SameSiteStrictMode}} {
		if _, err := NewSharedStoreCenterOptions(options, cookie); err == nil {
			t.Fatal("accepted incompatible center cookie")
		}
	}
	opts, err := NewSharedStoreCenterOptions(options, CookieOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []Client{
		{SharedStore: true, SecretKey: "key", RedirectURIs: []string{"https://app.test/callback"}},
		{SharedCookie: true, SecretKey: "key", AllowOrigins: []string{"https://app.test"}},
	} {
		opts.Clients["app"] = client
		if !errors.Is(opts.Validate(), ErrModeUnsupported) {
			t.Fatal("accepted another deployment or a client without PKCE")
		}
	}
}

// TestSharedStoreTicketDigest checks digest storage and live session checks during Ticket inspection. TestSharedStoreTicketDigest 检查票据摘要存储和查询时的中心会话校验。
func TestSharedStoreTicketDigest(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStorage()
	server := NewServer(WithStorage(store))
	defer server.Close()
	app := Application{Deployment: DeploymentSharedStore, ClientID: "alpha", SecretKey: "key", CallbackURL: "https://alpha.test/sso/callback"}
	client, err := app.Registration()
	if err != nil {
		t.Fatal(err)
	}
	auth := &browserFaultStorage{Storage: NewMemoryStorage()}
	options, err := NewSharedStoreCenterOptions(SessionBackendOptions{Storage: auth, Namespace: "company"}, CookieOptions{Secure: true})
	if err != nil {
		t.Fatal(err)
	}
	options.Clients[app.ClientID] = client
	options.ReplayProtection = newReplayTestProtection(t, store)
	center, err := NewHTTPServerChecked(server, options)
	if err != nil {
		t.Fatal(err)
	}
	session, err := options.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	verifier := NewPKCEVerifier()
	challenge, err := PKCEChallenge(verifier)
	if err != nil {
		t.Fatal(err)
	}
	grant := &SessionGrant{CenterID: session.LoginID, ClientID: app.ClientID, CenterSessionID: session.CenterSessionID}
	opts := OneTimeCredentialOptions{CodeChallenge: challenge, CodeChallengeMethod: PKCEMethodS256}
	ticket, err := server.generateTicket(ctx, app.ClientID, grant.CenterID, app.CallbackURL, nil, nil, opts, grant, true)
	if err != nil {
		t.Fatal(err)
	}
	key := server.getTicketKey(ticket.Ticket)
	digest := storeTicketPrefix + sessionDigest(ticket.Ticket)
	if !strings.HasPrefix(ticket.Ticket, storeTicketPrefix) || !strings.HasSuffix(key, digest) || strings.Contains(key, ticket.Ticket) {
		t.Fatal("expected digest in Ticket key")
	}
	value, err := store.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := toBytes(value)
	if err != nil || bytes.Contains(raw, []byte(ticket.Ticket)) || !bytes.Contains(raw, []byte(digest)) {
		t.Fatal("expected digest in Ticket payload")
	}
	if got, err := server.ValidateTicket(ctx, ticket.Ticket); err != nil || got == nil || got.Ticket != ticket.Ticket {
		t.Fatalf("Ticket lookup: %v", err)
	}

	// Keep the Ticket alive while only its linked login expires. 仅让关联登录失效，保留票据本身。
	router := center.Handler()
	inspect := func(action, path string, status int, expected string) {
		t.Helper()
		p := options.Params
		values := url.Values{p.Client: {app.ClientID}, p.Ticket: {ticket.Ticket}, p.CodeVerifier: {verifier}}
		values = options.ReplayProtection.stamp(values, p, action)
		w := replayTestRequest(router, http.MethodPost, path, NewSignerWithParams(app.SecretKey, p).AttachSign(values))
		if w.Code != status || !strings.Contains(w.Body.String(), expected) || (expected != session.LoginID && strings.Contains(w.Body.String(), session.LoginID)) {
			t.Fatalf("%s: unexpected response %d %s", action, w.Code, w.Body.String())
		}
	}
	inspect(ActionIntrospect, options.Endpoints.Introspect, 200, session.LoginID)
	inspect(ActionUserInfo, options.Endpoints.UserInfo, 200, session.LoginID)
	auth.fail = "get"
	inspect(ActionIntrospect, options.Endpoints.Introspect, 500, "")
	auth.fail = ""
	if err := auth.Expire(ctx, "dtoken:sso:store:v2:center:company:token:"+session.CenterSessionID, 0); err != nil {
		t.Fatal(err)
	}
	inspect(ActionIntrospect, options.Endpoints.Introspect, 200, `"active":false`)
	inspect(ActionUserInfo, options.Endpoints.UserInfo, 401, "")
	if _, err := server.ValidateTicket(ctx, ticket.Ticket); err != nil {
		t.Fatalf("inspection consumed the pending Ticket: %v", err)
	}

	if err := server.RevokeTicket(ctx, ticket.Ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ValidateTicket(ctx, ticket.Ticket); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("revoked Ticket: %v", err)
	}
}
