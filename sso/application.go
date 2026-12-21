package sso

import (
	"context"
	"net/http"
	"net/url"

	"github.com/Zany2/dtoken-go/contract"
)

// NewCenterOptions prepares signed center defaults with sessions and replay protection on borrowed storage. NewCenterOptions 使用借用的存储创建带签名、会话和防重放的中心默认配置。
func NewCenterOptions(sessions SessionBackendOptions, cookie CookieOptions) (HTTPOptions, error) {
	backend, err := NewSessionBackend(sessions)
	if err != nil {
		return HTTPOptions{}, err
	}
	replay, err := NewReplayProtection(ReplayProtectionOptions{Storage: sessions.Storage})
	if err != nil {
		return HTTPOptions{}, err
	}
	opts := DefaultHTTPOptions()
	opts.Sessions, opts.ReplayProtection = backend, replay
	opts.Cookie = normalizeCookieOptions(cookie)
	if err := opts.Validate(); err != nil {
		return HTTPOptions{}, err
	}
	return opts, nil
}

// Application describes one signed browser application for separate center and application startup. Application 描述中心和应用可分别用于启动的签名浏览器应用。
type Application struct {
	// Deployment selects how this application receives the center identity. Deployment 选择应用接收中心身份的方式。
	Deployment Deployment
	// ClientID identifies the registered application. ClientID 标识已登记应用。
	ClientID string
	// SecretKey signs requests and verifies logout notifications. SecretKey 用于签名请求和校验注销通知。
	SecretKey string
	// ClientSecret optionally authenticates exchange and messages to the center. ClientSecret 是兑换 Ticket 和向中心发送消息时可选的客户端凭据。
	ClientSecret string
	// CallbackURL is the exact public login callback. CallbackURL 是精确登记的公开登录回调地址。
	CallbackURL string
	// MessageURL optionally pins the application's message receiver. MessageURL 可选，用于固定应用接收消息的地址。
	MessageURL string
	// LogoutCallbackURL is a query-free notification URL required only for HTTP deployments. LogoutCallbackURL 仅供独立存储的 HTTP 部署使用且必填，不含查询串。
	LogoutCallbackURL string
}

// Registration builds a validated center record without writing it to storage. Registration 构造已校验的中心登记信息，不写入存储。
func (a Application) Registration() (Client, error) {
	if a.SecretKey == "" {
		return Client{}, configError("Application.SecretKey", "a signing key is required", ErrSignSecretRequired)
	}
	client := Client{
		ClientID: a.ClientID, SecretKey: a.SecretKey, ClientSecret: a.ClientSecret, MessageURL: a.MessageURL,
		RedirectURIs: []string{a.CallbackURL}, RequirePKCE: a.Deployment != DeploymentSharedCookie,
	}
	switch a.Deployment {
	case DeploymentSharedCookie:
		client.SharedCookie = true
	case DeploymentSharedStore:
		client.SharedStore = true
	case DeploymentHTTP:
		if a.LogoutCallbackURL == "" {
			return Client{}, configError("Application.LogoutCallbackURL", "HTTP deployment requires a logout callback", ErrInvalidCallbackURL)
		}
		client.IndependentCallbackURL = a.LogoutCallbackURL
	default:
		return Client{}, configError("Application.Deployment", "select a supported deployment explicitly", ErrModeUnsupported)
	}
	if a.Deployment != DeploymentHTTP && a.LogoutCallbackURL != "" {
		return Client{}, configError("Application.LogoutCallbackURL", "only HTTP deployments register logout callbacks", ErrInvalidCallbackURL)
	}
	if err := client.Validate(); err != nil {
		return Client{}, err
	}
	return client, nil
}

// ApplicationOptions supplies application-side dependencies, all owned by the caller. ApplicationOptions 提供由调用方管理的应用端依赖。
type ApplicationOptions struct {
	// ServerURL is the public center base URL. ServerURL 是中心公开基础地址。
	ServerURL string
	// Storage holds browser state, replay data and any default local HTTP sessions. Storage 保存浏览器状态、防重放数据以及模式三默认本地会话。
	Storage contract.Storage
	// Cookie configures the session cookie, named by ClientID by default in patterns two and three. Cookie 配置会话 Cookie，模式二、三默认按 ClientID 命名。
	Cookie CookieOptions
	// StateCookie signs pending browser login state. StateCookie 签名待完成的浏览器登录状态。
	StateCookie CookieOptions
	// Sessions shares center data in patterns one and two and defaults to local storage in pattern three. Sessions 在模式一、二必须共享中心数据，模式三默认使用本地存储。
	Sessions SessionBackend
	// ExchangeService performs local Ticket exchange in shared-store deployments only. ExchangeService 仅在模式二执行本地 Ticket 兑换。
	ExchangeService *ExchangeService
	// HTTPClient optionally customizes HTTP exchange and messages to the center. HTTPClient 可自定义 HTTP 兑换和向中心发送消息的客户端。
	HTTPClient *http.Client
	// MapLoginID optionally maps a center identity to an independent local account. MapLoginID 可将中心身份映射为独立应用的本地账号。
	MapLoginID func(context.Context, string) (string, error)
}

// NewBrowserClient builds a managed application without registering it or mounting routes. NewBrowserClient 创建托管应用，不执行中心登记或挂载路由。
func (a Application) NewBrowserClient(options ApplicationOptions) (*BrowserClient, error) {
	registration, err := a.Registration()
	if err != nil {
		return nil, err
	}
	if options.Storage == nil {
		return nil, configError("Application.Storage", "browser state and replay protection require storage", nil)
	}
	client := DefaultClientConfig()
	client.ClientID, client.ClientSecret, client.SecretKey = registration.ClientID, registration.ClientSecret, registration.SecretKey
	client.ServerURL, client.HTTPClient = options.ServerURL, options.HTTPClient
	if registration.MessageURL != "" {
		target, _ := url.Parse(registration.MessageURL)
		client.Endpoints.ClientMessage = target.EscapedPath()
	}
	client.ExchangeService = options.ExchangeService
	client.ReplayProtection, err = NewReplayProtection(ReplayProtectionOptions{Storage: options.Storage})
	if err != nil {
		return nil, err
	}

	if a.Deployment == DeploymentHTTP {
		client.RegisterCallback, client.LogoutCallbackURL = true, registration.IndependentCallbackURL
		if options.Sessions == nil {
			options.Sessions, err = NewSessionBackend(SessionBackendOptions{Storage: options.Storage, Namespace: a.ClientID})
			if err != nil {
				return nil, err
			}
		}
	}
	cfg := DeploymentConfig{
		Deployment: a.Deployment, Client: client, Cookie: options.Cookie,
		Sessions: options.Sessions, MapLoginID: options.MapLoginID,
	}
	return cfg.NewBrowserClient(BrowserClientOptions{
		Storage: options.Storage, CallbackURL: a.CallbackURL, StateCookie: options.StateCookie, PKCE: registration.RequirePKCE,
	})
}
