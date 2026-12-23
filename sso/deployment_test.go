package sso

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type deploymentTestBackend struct{} // Deployment validation must never invoke session operations. 部署校验不得调用会话操作。

// Resolve rejects unexpected backend access during static validation. Resolve 拒绝静态校验期间意外访问后端。
func (deploymentTestBackend) Resolve(context.Context, string) (*SessionInfo, error) {
	panic("unexpected session lookup")
}

// Create rejects unexpected session creation during static validation. Create 拒绝静态校验期间意外创建会话。
func (deploymentTestBackend) Create(context.Context, SessionCreate) (*SessionInfo, error) {
	panic("unexpected session creation")
}

// Revoke rejects unexpected session changes during static validation. Revoke 拒绝静态校验期间意外变更会话。
func (deploymentTestBackend) Revoke(context.Context, SessionRevoke) error {
	panic("unexpected session revocation")
}

// TestDeploymentConfig validates topologies independently of low-level credential modes. TestDeploymentConfig 独立于底层凭证模式校验部署结构。
func TestDeploymentConfig(t *testing.T) {
	_, app, _ := directExchangeTestClient(t, ModeTicket, false)
	for _, mode := range []Deployment{DeploymentSharedCookie, DeploymentSharedStore, DeploymentHTTP} {
		t.Run(string(mode), func(t *testing.T) {
			cfg := DeploymentConfig{Deployment: mode, Client: app.config, Sessions: deploymentTestBackend{}}
			if mode == DeploymentSharedStore {
				cfg.Client.RegisterCallback = false
				cfg.Sessions = testSessionBackend(t, NewMemoryStorage(), "company")
				cfg.Cookie = CookieOptions{SecretKey: "local-key"}
			}
			if mode == DeploymentHTTP {
				cfg.Cookie.SecretKey = "local-key"
				cfg.Sessions = testSessionBackend(t, NewMemoryStorage(), "app")
			}
			if mode == DeploymentSharedCookie {
				cfg.Client.RegisterCallback = false
				cfg.Client.ServerURL = "https://center.example.com"
				cfg.Cookie = CookieOptions{Domain: "example.com", SecretKey: "shared-cookie-key"}
			}
			if mode != DeploymentSharedStore {
				cfg.Client.ExchangeService = nil
			}
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			// Both entry points complete omitted defaults without modifying the caller. 两个入口均应补齐默认值，且不修改调用方配置。
			cfg.Client.Mode, cfg.Client.Params, cfg.Client.Endpoints = "", ParamNames{}, Endpoints{}
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			options := BrowserClientOptions{
				CallbackURL: "https://app.example.com/callback", Storage: NewMemoryStorage(),
				StateCookie: CookieOptions{SecretKey: "state-key"},
			}
			if mode == DeploymentSharedCookie {
				options = BrowserClientOptions{Origin: "https://app.example.com"}
			}
			browser, err := cfg.NewBrowserClient(options)
			if err != nil {
				t.Fatal(err)
			}
			effective := browser.app.Config()
			if effective.Mode != ModeTicket || effective.Params != DefaultParamNames() || effective.Endpoints != DefaultEndpoints() || browser.shared.Cookie.Path != "/" {
				t.Fatal("browser did not use normalized configuration")
			}
			if cfg.Client.Mode != "" || cfg.Client.Params != (ParamNames{}) || cfg.Client.Endpoints != (Endpoints{}) || cfg.Cookie.Path != "" || cfg.Cookie.Name != "" {
				t.Fatal("caller configuration changed")
			}
			name := browser.shared.Cookie.Name
			if (name == DefaultCookieOptions().Name) != (mode == DeploymentSharedCookie) {
				t.Fatal("only shared-cookie deployments should reuse the center cookie name")
			}
			if mode != DeploymentSharedCookie {
				other := cfg
				other.Client.ClientID += "-other"
				second, err := other.NewBrowserClient(options)
				if err != nil || second.shared.Cookie.Name == name {
					t.Fatalf("terminal cookie names must differ by application: %v", err)
				}
			}
			custom := cfg
			custom.Cookie.Name = "custom_session"
			named, err := custom.NewBrowserClient(options)
			if err != nil || named.shared.Cookie.Name != custom.Cookie.Name {
				t.Fatalf("explicit cookie name lost: %v", err)
			}

			missing := cfg
			missing.Sessions = nil
			if err := missing.Validate(); !errors.Is(err, ErrSSOConfig) {
				t.Fatalf("missing backend: %v", err)
			}
			wrong := cfg
			wrong.Client.Mode = ModeOAuth2
			if err := wrong.Validate(); !errors.Is(err, ErrModeUnsupported) {
				t.Fatalf("credential mode: %v", err)
			}
			if mode == DeploymentSharedStore {
				cfg.Client.UseHTTPCheck = true
			} else {
				cfg.Client.ExchangeService = app.config.ExchangeService
			}
			if err := cfg.Validate(); !errors.Is(err, ErrSSOConfig) {
				t.Fatalf("conflict: %v", err)
			}
		})
	}
	missingLocal := DeploymentConfig{Deployment: DeploymentSharedStore, Client: app.config, Sessions: deploymentTestBackend{}}
	missingLocal.Client.ExchangeService = nil
	if err := missingLocal.Validate(); !errors.Is(err, ErrSSOConfig) {
		t.Fatalf("missing local exchange: %v", err)
	}
	if err := (DeploymentConfig{}).Validate(); !errors.Is(err, ErrModeUnsupported) {
		t.Fatalf("zero deployment: %v", err)
	}
}

// TestTerminalLogoutCookiePath distinguishes a misrouted logout from a repeated logout. TestTerminalLogoutCookiePath 区分退出路径配置错误与重复退出。
func TestTerminalLogoutCookiePath(t *testing.T) {
	const origin = "https://app.example.com"
	_, app, _ := directExchangeTestClient(t, ModeTicket, false)
	for _, mode := range []Deployment{DeploymentSharedStore, DeploymentHTTP} {
		cfg := DeploymentConfig{
			Deployment: mode, Client: app.Config(),
			Sessions: testSessionBackend(t, NewMemoryStorage(), "app"),
			Cookie:   CookieOptions{SecretKey: "cookie-key", Path: "/app"},
		}
		if mode == DeploymentSharedStore {
			cfg.Client.RegisterCallback = false
		} else {
			cfg.Client.ExchangeService = nil
		}
		browser, err := cfg.NewBrowserClient(BrowserClientOptions{
			CallbackURL: origin + "/app/callback", Storage: NewMemoryStorage(),
			StateCookie: CookieOptions{SecretKey: "state-key"},
		})
		if err != nil {
			t.Fatal(err)
		}
		logout := ginTestHandler(browser.ScopedLogoutHandler(LogoutScopeApplication, "/"))
		for _, path := range []string{"/logout", "/application/logout", "/app/logout"} {
			r := httptest.NewRequest(http.MethodPost, origin+path, nil)
			r.Header.Set("Origin", origin)
			w := httptest.NewRecorder()
			logout(w, r)
			if path == "/app/logout" {
				if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
					t.Fatalf("%s repeated logout: %d", mode, w.Code)
				}
			} else if w.Code != http.StatusInternalServerError || w.Header().Get("Location") != "" || len(w.Result().Cookies()) != 0 {
				t.Fatalf("%s invalid logout route %s: %d", mode, path, w.Code)
			}
		}
	}
}

// TestSessionPrivateTokensAreNotJSON prevents backend credentials entering protocol serialization. TestSessionPrivateTokensAreNotJSON 防止后端凭据进入协议序列化。
func TestSessionPrivateTokensAreNotJSON(t *testing.T) {
	for _, value := range []any{
		SessionInfo{LoginID: "alice", Token: "private-bearer-token"},
		SessionRevoke{Scope: RevokeSessionToken, Token: "private-bearer-token"},
	} {
		payload, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(payload), "private-bearer-token") {
			t.Fatal("private credential serialized")
		}
	}
}
