package sso

import (
	"context"
	"net/http"
	"net/url"
)

// Deployment describes session topology independently of the credential Mode. Deployment 描述会话部署结构，与凭证 Mode 相互独立。
type Deployment string

const (
	// DeploymentSharedCookie shares both browser cookies and authentication storage. DeploymentSharedCookie 同时共享浏览器 Cookie 与认证存储。
	DeploymentSharedCookie Deployment = "shared-cookie"
	// DeploymentSharedStore uses separate cookies with shared authentication and protocol storage. DeploymentSharedStore 使用独立 Cookie，共享认证及协议存储。
	DeploymentSharedStore Deployment = "shared-store"
	// DeploymentHTTP exchanges over HTTP and maintains independent local authentication sessions. DeploymentHTTP 通过 HTTP 兑换并维护独立本地认证会话。
	DeploymentHTTP Deployment = "http"
)

// DeploymentConfig selects the browser deployment and its session backend. DeploymentConfig 选择浏览器部署方式和会话后端。
type DeploymentConfig struct {
	// Deployment selects one of the three standard session topologies. Deployment 选择三种标准会话部署结构之一。
	Deployment Deployment
	// Client supplies application identity and exchange dependencies. Client 提供应用身份及兑换依赖。
	Client ClientConfig
	// Sessions supplies the application's session backend, borrowed without ownership. Sessions 提供应用会话后端，仅借用且不接管所有权。
	Sessions SessionBackend
	// Cookie holds the shared token in pattern one or the host-only terminal token in patterns two and three. Cookie 在模式一承载共享令牌，在模式二、三承载本域终端令牌。
	Cookie CookieOptions
	// MapLoginID optionally maps a verified center subject to a local account in HTTP deployments. MapLoginID 可在 HTTP 部署中将已核实的中心主体映射为本地账号。
	MapLoginID func(context.Context, string) (string, error)
}

// Validate checks visible wiring only; it cannot prove shared storage, cookies, or a remote center's capabilities. Validate 仅检查可见装配，无法证明存储或 Cookie 共享及远端中心能力。
func (c DeploymentConfig) Validate() error {
	client := NewClientApp(c.Client).config
	if c.MapLoginID != nil && c.Deployment != DeploymentHTTP {
		return configError("Deployment.MapLoginID", "only HTTP deployments can map identities", nil)
	}
	if c.Deployment == DeploymentSharedStore || c.Deployment == DeploymentHTTP {
		if c.Cookie.SecretKey == "" || c.Cookie.Domain != "" || c.Cookie.MaxAge < 0 || c.Cookie.SameSite == http.SameSiteStrictMode {
			return configError("Deployment.Cookie", "requires a signed host-only cookie usable on cross-site returns", nil)
		}
		if err := validateCookieAttributes(normalizeCookieOptions(c.Cookie)); err != nil {
			return err
		}
	}
	switch c.Deployment {
	case DeploymentSharedCookie:
		if client.RegisterCallback || client.ClientID == ClientAnonymous {
			return configError("Deployment.Client", "shared-cookie requires a named application without logout callbacks", nil)
		}
		if c.Cookie.SecretKey == "" {
			return configError("Deployment.Cookie.SecretKey", "a session cookie signing key is required", ErrSignSecretRequired)
		}
		if err := validateCookieAttributes(normalizeCookieOptions(c.Cookie)); err != nil {
			return err
		}
		for _, path := range []string{client.Endpoints.Authorize, client.Endpoints.Logout} {
			target, err := joinURL(client.ServerURL, path)
			if err != nil || !sharedCookieCovers(c.Cookie, target.String()) {
				return configError("Deployment.Cookie", "must cover the center authorization and logout URLs", nil)
			}
		}
		if client.ExchangeService != nil || client.SharedStoreServer != nil || client.UseHTTPCheck {
			return configError("Deployment", "shared-cookie does not exchange credentials", nil)
		}
	case DeploymentSharedStore:
		if client.ClientID == ClientAnonymous || client.RegisterCallback {
			return configError("Deployment.Client", "shared-store requires a named application without logout callbacks", nil)
		}
		if _, ok := c.Sessions.(CenterSessionResolver); !ok {
			return configError("Deployment.Sessions", "shared-store requires CenterSessionResolver", nil)
		}
		if client.UseHTTPCheck || client.ExchangeService == nil && client.SharedStoreServer == nil {
			return configError("Deployment", "shared-store requires local exchange without UseHTTPCheck", nil)
		}
	case DeploymentHTTP:
		if client.ClientID == ClientAnonymous || !client.CheckSign || !client.RegisterCallback {
			return configError("Deployment.Client", "HTTP requires a named, signed client with a logout callback", nil)
		}
		if _, ok := c.Sessions.(GrantRevoker); !ok {
			return configError("Deployment.Sessions", "HTTP requires GrantRevoker", nil)
		}
		if client.ExchangeService != nil || client.SharedStoreServer != nil {
			return configError("Deployment", "HTTP deployment cannot configure local exchange", nil)
		}
	default:
		return configError("Deployment", "select a supported deployment explicitly", ErrModeUnsupported)
	}
	if client.Mode != ModeTicket {
		return configError("Deployment.Client.Mode", "standard deployment requires Ticket mode", ErrModeUnsupported)
	}
	if c.Sessions == nil {
		return configError("Deployment.Sessions", "a session backend is required", nil)
	}
	return client.Validate()
}

// NewBrowserClient manages login and logout in all three deployments. NewBrowserClient 托管三种部署的登录与退出。
func (c DeploymentConfig) NewBrowserClient(options BrowserClientOptions) (*BrowserClient, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	browser, err := NewBrowserClient(NewClientApp(c.Client), options)
	if err != nil {
		return nil, err
	}
	if c.Deployment == DeploymentSharedCookie {
		if options.PKCE || !sharedCookieCovers(c.Cookie, options.CallbackURL) {
			return nil, ErrBrowserConfig
		}
	}
	if c.Deployment != DeploymentSharedCookie {
		target, _ := url.Parse(options.CallbackURL)
		c.Cookie = normalizeCookieOptions(c.Cookie)
		if c.Cookie.Secure && target.Scheme != "https" || !browserCookiePathMatches(target.EscapedPath(), c.Cookie.Path) {
			return nil, ErrBrowserConfig
		}
		c.Cookie.Secure = target.Scheme == "https"
		c.Cookie.HTTPOnly = true
		if c.Deployment == DeploymentSharedStore {
			browser.app.centers = c.Sessions.(CenterSessionResolver)
		}
	}
	browser.options.KeyPrefix += string(c.Deployment) + ":"
	browser.shared = &c
	return browser, nil
}
