package sso

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestApplicationStartup checks a mixed center and three independently configured browser clients. TestApplicationStartup 检查混合部署中心与三个独立配置的浏览器客户端。
func TestApplicationStartup(t *testing.T) {
	store := &configurationStorage{MemoryStorage: NewMemoryStorage()}
	defer store.Close()
	server := NewServer(WithStorage(store))
	defer server.Close()
	opts, err := NewCenterOptions(SessionBackendOptions{Storage: store, Namespace: "company"}, CookieOptions{Domain: "example.com", SecretKey: "cookie"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.CheckSign || !opts.EnableSLO || opts.ReplayProtection == nil || opts.ReplayProtection.storage != store || opts.Cookie.Path != "/" {
		t.Fatal("incomplete center defaults")
	}
	opts.LoginPageURL, opts.LogoutOrigin = "/login", "https://login.example.com"
	exchangeOptions := DefaultExchangeOptions()
	exchangeOptions.ReplayProtection = opts.ReplayProtection
	exchange, err := NewExchangeService(server, exchangeOptions)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []Application{
		{Deployment: DeploymentSharedCookie, ClientID: "portal", SecretKey: "portal-key", Origin: "https://portal.example.com"},
		{Deployment: DeploymentSharedStore, ClientID: "store", SecretKey: "store-key", ClientSecret: "exchange-key", CallbackURL: "https://store.test/callback"},
		{Deployment: DeploymentHTTP, ClientID: "orders", SecretKey: "orders-key", CallbackURL: "https://orders.test/callback", LogoutCallbackURL: "https://orders.test/notify"},
	} {
		registration, err := a.Registration()
		if err != nil {
			t.Fatal(err)
		}
		opts.Clients[a.ClientID] = registration
		if a.Deployment != DeploymentSharedCookie && (len(registration.RedirectURIs) != 1 || registration.RedirectURIs[0] != a.CallbackURL) {
			t.Fatalf("%s login callback differs from registration", a.ClientID)
		}
		local := &configurationStorage{MemoryStorage: NewMemoryStorage()}
		t.Cleanup(func() { _ = local.Close() })
		options := ApplicationOptions{
			ServerURL: opts.LogoutOrigin, Storage: local,
			Cookie: CookieOptions{SecretKey: "local-cookie"}, StateCookie: CookieOptions{SecretKey: "state-key"},
		}
		switch a.Deployment {
		case DeploymentSharedCookie:
			options.Sessions, options.Cookie = opts.Sessions, opts.Cookie
			options.StateCookie = CookieOptions{}
			if len(registration.RedirectURIs) != 0 || len(registration.AllowOrigins) != 1 || registration.AllowOrigins[0] != a.Origin {
				t.Fatal("expected only the registered shared-cookie origin")
			}
		case DeploymentSharedStore:
			options.Sessions, options.ExchangeService = opts.Sessions, exchange
		case DeploymentHTTP:
			options.HTTPClient = &http.Client{}
		}
		browser, err := a.NewBrowserClient(options)
		if err != nil {
			t.Fatal(err)
		}
		cfg := browser.app.Config()
		if !cfg.CheckSign || cfg.ReplayProtection == nil || cfg.ReplayProtection.storage != local || cfg.ClientID != registration.ClientID ||
			cfg.SecretKey != registration.SecretKey || cfg.ClientSecret != registration.ClientSecret || browser.options.CallbackURL != a.CallbackURL {
			t.Fatalf("%s registration and application differ", a.ClientID)
		}
		if registration.SharedCookie != (a.Deployment == DeploymentSharedCookie) || registration.SharedStore != (a.Deployment == DeploymentSharedStore) ||
			registration.RequirePKCE != (a.Deployment != DeploymentSharedCookie) || browser.options.PKCE != registration.RequirePKCE ||
			cfg.ExchangeService != options.ExchangeService || cfg.HTTPClient != options.HTTPClient || cfg.RegisterCallback != (a.Deployment == DeploymentHTTP) ||
			cfg.LogoutCallbackURL != a.LogoutCallbackURL || registration.IndependentCallbackURL != a.LogoutCallbackURL {
			t.Fatalf("%s incorrect exchange or callback settings", a.ClientID)
		}
		if a.Deployment == DeploymentHTTP {
			backend, ok := browser.shared.Sessions.(*sessionBackend)
			if !ok || backend.options.Storage != local || backend.options.Namespace != a.ClientID || options.Sessions != nil {
				t.Fatal("independent sessions must use the local store and client namespace")
			}
			options.Sessions = testSessionBackend(t, local, "custom")
			custom, err := a.NewBrowserClient(options)
			if err != nil || custom.shared.Sessions != options.Sessions {
				t.Fatalf("custom sessions replaced: %v", err)
			}
		} else if browser.shared.Sessions != opts.Sessions {
			t.Fatal("shared session backend replaced")
		}
		if local.closed || local.writes != 0 || store.closed || store.writes != 0 {
			t.Fatal("application startup wrote to or closed borrowed storage")
		}
	}
	if _, err := NewHTTPServerChecked(server, opts); err != nil {
		t.Fatal(err)
	}
	for id := range opts.Clients {
		if _, err := server.GetClient(id); err != nil {
			t.Fatalf("missing registration for %s: %v", id, err)
		}
	}
}

// TestMixedDomainSessionCookies resolves a local terminal alongside a parent-domain login. TestMixedDomainSessionCookies 在父域登录和本域终端 Cookie 共存时解析本地会话。
func TestMixedDomainSessionCookies(t *testing.T) {
	app := Application{
		Deployment: DeploymentHTTP, ClientID: "订单", SecretKey: "signing-key",
		CallbackURL: "https://orders.example.com/callback", LogoutCallbackURL: "https://orders.example.com/notify",
	}
	options := ApplicationOptions{
		ServerURL: "https://login.example.com", Storage: NewMemoryStorage(),
		Cookie: CookieOptions{SecretKey: "local-key"}, StateCookie: CookieOptions{SecretKey: "state-key"},
	}
	browser, err := app.NewBrowserClient(options)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "https://orders.example.com/", nil)
	local, err := browser.shared.Sessions.Create(req.Context(), SessionCreate{
		LoginID: "alice", ClientID: app.ClientID,
		Grant: &SessionGrant{Independent: true, ClientID: app.ClientID, CenterID: "alice", CenterSessionID: "center-session"},
	})
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(sharedTestCookie(CookieOptions{Domain: "example.com", SecretKey: "center-key"}, "center-token"))
	req.AddCookie(sharedTestCookie(browser.shared.Cookie, local.Token))

	// Another instance using the same storage must select the same application cookie. 共用存储的另一实例应选中同一个应用 Cookie。
	replica, err := app.NewBrowserClient(options)
	if err != nil {
		t.Fatal(err)
	}
	info, err := replica.ResolveSession(req)
	if err != nil || info == nil || info.Token != local.Token {
		t.Fatalf("failed to resolve the application session: %v", err)
	}
}

// TestApplicationStartupErrors checks that missing dependencies never switch deployment modes. TestApplicationStartupErrors 检查依赖缺失时不会切换部署模式。
func TestApplicationStartupErrors(t *testing.T) {
	store := NewMemoryStorage()
	if _, err := NewCenterOptions(SessionBackendOptions{}, CookieOptions{SecretKey: "cookie"}); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("missing center storage: %v", err)
	}
	if _, err := NewCenterOptions(SessionBackendOptions{Storage: store}, CookieOptions{}); !errors.Is(err, ErrSignSecretRequired) {
		t.Fatalf("missing center cookie key: %v", err)
	}
	app := Application{Deployment: DeploymentHTTP, ClientID: "app", SecretKey: "key", CallbackURL: "https://app.test/callback", LogoutCallbackURL: "https://app.test/notify"}
	options := ApplicationOptions{
		ServerURL: "https://center.test", Storage: store,
		Cookie: CookieOptions{SecretKey: "cookie"}, StateCookie: CookieOptions{SecretKey: "state"},
	}
	for _, tc := range []struct {
		change func(*Application)
		want   error
	}{
		{func(a *Application) { a.Deployment = "" }, ErrModeUnsupported},
		{func(a *Application) { a.SecretKey = "" }, ErrSignSecretRequired},
		{func(a *Application) { a.CallbackURL += "?x=1" }, ErrInvalidRedirectURI},
		{func(a *Application) { a.LogoutCallbackURL = "" }, ErrInvalidCallbackURL},
		{func(a *Application) { a.LogoutCallbackURL += "?" }, ErrInvalidCallbackURL},
		{func(a *Application) { a.LogoutCallbackURL += "?source=center" }, ErrInvalidCallbackURL},
		{func(a *Application) { a.Deployment = DeploymentSharedStore }, ErrInvalidCallbackURL},
	} {
		invalid := app
		tc.change(&invalid)
		_, regErr := invalid.Registration()
		_, appErr := invalid.NewBrowserClient(options)
		if !errors.Is(regErr, tc.want) || !errors.Is(appErr, tc.want) {
			t.Fatalf("want %v, got %v and %v", tc.want, regErr, appErr)
		}
	}
	missing := options
	missing.Storage = nil
	if _, err := app.NewBrowserClient(missing); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("missing browser storage: %v", err)
	}
	conflict := options
	conflict.ExchangeService = &ExchangeService{}
	if _, err := app.NewBrowserClient(conflict); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("HTTP application with local exchange: %v", err)
	}
	app.Deployment, app.LogoutCallbackURL = DeploymentSharedCookie, ""
	missing = options
	missing.Cookie.Domain = "example.com"
	missing.ServerURL = "https://center.example.com"
	app.Origin, app.CallbackURL = "https://app.example.com", ""
	if _, err := app.NewBrowserClient(missing); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("missing shared sessions: %v", err)
	}
	app.Deployment = DeploymentSharedStore
	app.Origin, app.CallbackURL = "", "https://app.example.com/callback"
	options.Sessions = testSessionBackend(t, store, "company")
	if _, err := app.NewBrowserClient(options); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("missing local exchange: %v", err)
	}
}
