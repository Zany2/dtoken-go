package sso

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

// TestManagedStoreSessions checks terminal isolation, grant deadlines and delayed callbacks on both local adapters. TestManagedStoreSessions 在两种本地适配器检查终端隔离、授权期限和延迟回调。
func TestManagedStoreSessions(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "service", true: "adapter"}[legacy], func(t *testing.T) {
			ctx := context.Background()
			var protocol, auth contract.Storage = NewMemoryStorage(), NewMemoryStorage()
			if legacy {
				protocol = &basicSSOStorage{inner: NewMemoryStorage()}
				auth = &basicSSOStorage{inner: NewMemoryStorage()}
			}
			issuer, peer := NewServer(WithStorage(protocol)), NewServer(WithStorage(protocol))
			defer issuer.Close()
			defer peer.Close()
			opts := DefaultHTTPOptions()
			opts.Cookie.SecretKey, opts.SecretKey = "center-cookie", "request-key"
			opts.Sessions = testSessionBackend(t, auth, "company")
			opts.ReplayProtection = newReplayTestProtection(t, protocol)
			const callback = "https://app.alpha.test/sso/callback"
			opts.Clients["alpha"] = Client{SharedStore: true, RedirectURIs: []string{callback}, RequirePKCE: true, ClientSecret: "client-key"}
			center, err := NewHTTPServerChecked(issuer, opts)
			if err != nil {
				t.Fatal(err)
			}
			client := DefaultClientConfig()
			client.ClientID, client.ClientSecret, client.ServerURL, client.SecretKey = "alpha", "client-key", "https://login.center.test", opts.SecretKey
			client.ReplayProtection = opts.ReplayProtection
			client.HTTPClient = &http.Client{Transport: logoutReviewTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("unexpected HTTP exchange")
				return nil, ErrInvalidRequest
			})}
			if legacy {
				local := opts
				local.Clients = nil
				client.SharedStoreServer, err = NewHTTPServerChecked(peer, local)
			} else {
				exchange := DefaultExchangeOptions()
				exchange.SecretKey, exchange.ReplayProtection = opts.SecretKey, opts.ReplayProtection
				exchange.EnrichExchangeResult = func(_ context.Context, _ string, r *TicketExchangeResult) error {
					r.Grant = &SessionGrant{CenterSessionID: "untrusted"}
					return nil
				}
				client.ExchangeService, err = NewExchangeService(peer, exchange)
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg := DeploymentConfig{Deployment: DeploymentSharedStore, Client: client, Sessions: testSessionBackend(t, auth, "company"), Cookie: CookieOptions{SecretKey: "site-key"}}
			browser, err := cfg.NewBrowserClient(BrowserClientOptions{PKCE: true, Storage: NewMemoryStorage(), CallbackURL: callback, StateCookie: CookieOptions{SecretKey: "state-key"}})
			if err != nil {
				t.Fatal(err)
			}
			login := func() *SessionInfo {
				t.Helper()
				s, err := opts.Sessions.Create(ctx, SessionCreate{LoginID: "alice", ExpiresAt: time.Now().Add(30 * time.Minute)})
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			first, second := login(), login()
			if first.CenterSessionID == "" || first.CenterSessionID == second.CenterSessionID || first.Token == first.CenterSessionID {
				t.Fatal("invalid center link")
			}
			if s, err := cfg.Sessions.Resolve(ctx, first.CenterSessionID); err != nil || s != nil {
				t.Fatal("link accepted as login token")
			}

			issue := func(s *SessionInfo) *http.Request {
				t.Helper()
				start := httptest.NewRecorder()
				if err := browser.BeginLogin(ginTestContext(start, httptest.NewRequest("GET", "https://app.alpha.test/login", nil)), "/orders", nil); err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest("GET", start.Header().Get("Location"), nil)
				req.AddCookie(sharedTestCookie(opts.Cookie, s.Token))
				w := httptest.NewRecorder()
				ginTestHandler(center.HandleAuthorize)(w, req)
				if w.Code != 302 {
					t.Fatalf("authorize: %d %s", w.Code, w.Body.String())
				}
				target := w.Header().Get("Location")
				if strings.Contains(target, s.Token) || strings.Contains(target, s.CenterSessionID) {
					t.Fatal("center identifiers in redirect")
				}
				r := httptest.NewRequest("GET", target, nil)
				r.AddCookie(start.Result().Cookies()[0])
				ticket, err := issuer.ValidateTicket(ctx, r.URL.Query().Get("ticket"))
				if err != nil || ticket.Grant == nil || ticket.Grant.CenterSessionID != s.CenterSessionID || ticket.Grant.ClientID != "alpha" {
					t.Fatalf("missing link: %v", err)
				}
				if _, err := issuer.ConsumeTicket(ctx, ticket.Ticket, "alpha", "client-key", callback); !errors.Is(err, ErrModeUnsupported) {
					t.Fatalf("unmanaged consumption: %v", err)
				}
				return r
			}
			complete := func(s *SessionInfo) *http.Request {
				t.Helper()
				w := httptest.NewRecorder()
				result, err := browser.CompleteLogin(ginTestContext(w, issue(s)))
				if err != nil || result.Identity.Grant == nil || !result.ExpiresAt.Equal(s.ExpiresAt) || result.ReturnTo != "/orders" {
					t.Fatalf("completion: %v", err)
				}
				payload, err := json.Marshal(result.Identity)
				if err != nil || strings.Contains(string(payload), s.Token) || strings.Contains(string(payload), s.CenterSessionID) {
					t.Fatal("private association in response")
				}
				page := httptest.NewRequest("GET", "https://app.alpha.test/orders", nil)
				for _, cookie := range w.Result().Cookies() {
					if cookie.MaxAge > 0 {
						if cookie.Domain != "" || !cookie.Secure || !cookie.HttpOnly || cookie.MaxAge > 1800 {
							t.Fatal("cookie bounds")
						}
						page.AddCookie(cookie)
					}
				}
				info, err := browser.ResolveSession(page)
				if err != nil || info == nil || info.Grant.CenterSessionID != s.CenterSessionID || info.Token == s.Token || !info.ExpiresAt.Equal(s.ExpiresAt) {
					t.Fatalf("application grant: %v", err)
				}
				return page
			}
			a, b := complete(first), complete(second)
			pending := issue(first)
			if err := opts.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: first.Token}); err != nil {
				t.Fatal(err)
			}
			if info, err := browser.ResolveSession(a); err != nil || info != nil {
				t.Fatal("stale child session")
			}
			if info, err := browser.ResolveSession(b); err != nil || info == nil {
				t.Fatal("other browser affected")
			}
			denied := httptest.NewRecorder()
			if _, err := browser.CompleteLogin(ginTestContext(denied, pending)); !errors.Is(err, ErrSessionRevoked) {
				t.Fatalf("late callback: %v", err)
			}
			for _, cookie := range denied.Result().Cookies() {
				if cookie.MaxAge > 0 {
					t.Fatal("issued cookie after center logout")
				}
			}
			if _, err := center.LogoutAccount(httptest.NewRequest("POST", "/internal", nil), "alice"); err != nil {
				t.Fatal(err)
			}
			if info, err := browser.ResolveSession(b); err != nil || info != nil {
				t.Fatal("account session survived logout")
			}
		})
	}
}

// TestManagedStoreBoundaries checks configuration, mismatched associations and missing login metadata. TestManagedStoreBoundaries 检查配置、关联不符及登录元数据缺失。
func TestManagedStoreBoundaries(t *testing.T) {
	_, app, _ := directExchangeTestClient(t, ModeTicket, false)
	base := DeploymentConfig{Deployment: DeploymentSharedStore, Client: app.config, Cookie: CookieOptions{SecretKey: "cookie"}, Sessions: testSessionBackend(t, NewMemoryStorage(), "company")}
	base.Client.RegisterCallback = false
	for _, mutate := range []func(*DeploymentConfig){
		func(c *DeploymentConfig) { c.Cookie.SecretKey = "" },
		func(c *DeploymentConfig) { c.Cookie.Domain = "alpha.test" },
		func(c *DeploymentConfig) { c.Client.RegisterCallback = true },
		func(c *DeploymentConfig) { c.Sessions = deploymentTestBackend{} },
	} {
		cfg := base
		mutate(&cfg)
		if !errors.Is(cfg.Validate(), ErrSSOConfig) {
			t.Fatal("invalid managed deployment accepted")
		}
	}
	if err := validateStoreAuthorization(url.Values{"mode": {"ticket"}}, DefaultParamNames()); !errors.Is(err, ErrModeUnsupported) {
		t.Fatal("missing deployment accepted")
	}
	ctx := context.Background()
	center, err := base.Sessions.Create(ctx, SessionCreate{LoginID: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	resolver := base.Sessions.(CenterSessionResolver)
	reference, err := resolver.ResolveCenterSession(ctx, center.CenterSessionID)
	if err != nil || reference == nil || reference.Token != "" {
		t.Fatal("center lookup exposed bearer")
	}
	wrongSubject := &SessionGrant{ClientID: "alpha", CenterID: "bob", CenterSessionID: center.CenterSessionID}
	if err := checkCenterGrant(ctx, base.Sessions, wrongSubject, "alpha", "bob"); !errors.Is(err, ErrSharedSession) {
		t.Fatalf("incorrect center subject: %v", err)
	}

	for _, grant := range []*SessionGrant{
		nil,
		{ClientID: "other", CenterID: "alice", CenterSessionID: center.CenterSessionID},
		wrongSubject,
		{ClientID: "alpha", CenterID: "alice", CenterSessionID: center.CenterSessionID, ExpiresAt: time.Now().Add(-time.Minute)},
	} {
		if err := checkCenterGrant(ctx, base.Sessions, grant, "alpha", "alice"); err == nil {
			t.Fatal("invalid grant accepted")
		}
	}
}
