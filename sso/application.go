package sso

import (
	"context"
	"net/http"
	"net/url"

	"github.com/Zany2/dtoken-go/contract"
)

// NewCenterOptions uses browser tokens for a parent domain without cookie keys, and signed cookies otherwise. NewCenterOptions 对未配置 Cookie 密钥的父域使用模式一随机令牌，其余部署使用签名 Cookie。
func NewCenterOptions(sessions SessionBackendOptions, cookie CookieOptions) (HTTPOptions, error) {
	newBackend := NewSessionBackend
	if cookie.Domain != "" && cookie.SecretKey == "" {
		newBackend = NewSharedCookieBackend
	}
	backend, err := newBackend(sessions)
	if err != nil {
		return HTTPOptions{}, err
	}
	return newCenterOptions(sessions.Storage, backend, cookie)
}

// NewSharedStoreCenterOptions configures a standalone pattern-two center with host-only UUID cookies. NewSharedStoreCenterOptions 为纯模式二配置使用本域 UUID Cookie 的认证中心。
func NewSharedStoreCenterOptions(sessions SessionBackendOptions, cookie CookieOptions) (HTTPOptions, error) {
	backend, err := NewSharedStoreBackend(sessions)
	if err != nil {
		return HTTPOptions{}, err
	}
	return newCenterOptions(sessions.Storage, backend, cookie)
}

// NewIndependentCenterOptions uses a host-only UUID and preserves account logout for HTTP applications. NewIndependentCenterOptions 为模式三中心使用本域 UUID 并保留账号注销能力。
func NewIndependentCenterOptions(sessions SessionBackendOptions, cookie CookieOptions) (HTTPOptions, error) {
	if err := sessions.prepare(); err != nil {
		return HTTPOptions{}, err
	}
	opts, err := newCenterOptions(sessions.Storage, &sessionBackend{options: sessions, independentCenter: true}, cookie)
	if err != nil {
		return HTTPOptions{}, err
	}
	// Retry one transient notification failure while the user is still confirming logout. 用户确认注销时允许一次临时通知失败重试。
	opts.LogoutCallbackMaxAttempts = 2
	return opts, nil
}

// newCenterOptions shares replay protection and validation across center backends. newCenterOptions 为不同中心后端统一配置防重放并校验配置。
func newCenterOptions(store contract.Storage, backend SessionBackend, cookie CookieOptions) (HTTPOptions, error) {
	replay, err := NewReplayProtection(ReplayProtectionOptions{Storage: store})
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
	// Origin is the public application origin for shared-cookie returns. Origin 是模式一登录后直接返回的应用来源。
	Origin string
	// CallbackURL is the exact public login callback for patterns two and three. CallbackURL 是模式二、三精确登记的登录回调地址。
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
	}
	switch a.Deployment {
	case DeploymentSharedCookie:
		if a.Origin == "" || a.CallbackURL != "" {
			return Client{}, configError("Application.Origin", "shared cookies require Origin without CallbackURL", ErrInvalidRedirectURI)
		}
		client.SharedCookie = true
		client.AllowOrigins = []string{a.Origin}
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
	if !client.SharedCookie {
		if a.Origin != "" {
			return Client{}, configError("Application.Origin", "only shared cookies use Origin", ErrInvalidRedirectURI)
		}
		client.RedirectURIs, client.RequirePKCE = []string{a.CallbackURL}, true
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
	// Storage holds replay data, browser state in patterns two and three and default local HTTP sessions. Storage 保存防重放数据、模式二和三的浏览器状态以及模式三默认本地会话。
	Storage contract.Storage
	// Cookie selects a local UUID in pattern three when both Sessions and SecretKey are omitted. Cookie 在模式三省略 Sessions 和 SecretKey 时使用本域 UUID。
	Cookie CookieOptions
	// StateCookie signs pending browser login state in patterns two and three. StateCookie 签名模式二和三待完成的浏览器登录状态。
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
		return nil, configError("Application.Storage", "replay protection requires storage", nil)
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
			local := SessionBackendOptions{Storage: options.Storage, Namespace: a.ClientID}
			if options.Cookie.SecretKey == "" {
				options.Sessions, err = NewIndependentBackend(local, a.ClientID)
			} else {
				options.Sessions, err = NewSessionBackend(local)
			}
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
		Storage: options.Storage, Origin: a.Origin, CallbackURL: a.CallbackURL, StateCookie: options.StateCookie, PKCE: registration.RequirePKCE,
	})
}
