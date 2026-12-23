package sso

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	"github.com/gin-gonic/gin"
)

var (
	// ErrBrowserConfig reports incomplete browser integration settings. ErrBrowserConfig 表示浏览器接入配置不完整。
	ErrBrowserConfig = errors.New("invalid sso browser client configuration")
	// ErrInvalidLoginState reports missing, expired, consumed, or unbound login state. ErrInvalidLoginState 表示登录状态缺失、过期、已消费或浏览器绑定无效。
	ErrInvalidLoginState = errors.New("invalid login state; restart login")
	// ErrInvalidReturnTo reports an unsafe application return path. ErrInvalidReturnTo 表示应用返回路径不安全。
	ErrInvalidReturnTo = errors.New("invalid application return path")
	// ErrBrowserExchange reports a failed center credential exchange or lookup. ErrBrowserExchange 表示中心凭证兑换或查询失败。
	ErrBrowserExchange = errors.New("sso browser credential exchange failed")
)

// BrowserClientOptions configures direct returns or credential callbacks. BrowserClientOptions 配置原页面直跳或凭证回调。
type BrowserClientOptions struct {
	// PKCE enables automatic S256 binding for Ticket and OAuth2 code login flows. PKCE 为 Ticket 与 OAuth2 授权码登录流程启用自动 S256 绑定。
	PKCE bool
	// Storage retains pending credential flows and is owned by the caller. Storage 保存待完成的凭证登录流程，由调用方管理，模式一无需设置。
	Storage contract.Storage
	// KeyPrefix isolates deployments; empty derives a namespace from client ID and callback URL. KeyPrefix 隔离部署，空值按客户端 ID 和回调地址生成命名空间。
	KeyPrefix string
	// Origin is the public application origin for shared-cookie login only. Origin 仅用于模式一的应用公开来源。
	Origin string
	// CallbackURL is the registered callback for credential-based login. CallbackURL 是凭证登录的已登记回调地址。
	CallbackURL string
	// StateCookie supplies the signing key and cookie prefix; MaxAge defaults to five minutes. StateCookie 提供签名密钥及 Cookie 名前缀，MaxAge 默认五分钟。
	StateCookie CookieOptions
	// SessionMaxAge caps local sessions; zero defaults to two hours and negative is invalid. SessionMaxAge 限制本地会话时长，零值默认两小时，负值无效。
	SessionMaxAge time.Duration
}

// BrowserLoginResult provides verified identity, safe navigation, and a bounded session deadline. BrowserLoginResult 提供已验证身份、安全返回路径及受限会话截止时间。
type BrowserLoginResult struct {
	// Identity retains CenterID when HTTP login maps LoginID to a local account. Identity 在 HTTP 登录映射本地 LoginID 时保留 CenterID。
	Identity TicketExchangeResult
	// ReturnTo is a validated application-local path retained during login. ReturnTo 是登录期间保存且已校验的应用内路径。
	ReturnTo string
	// ExpiresAt bounds the application session, including center request latency. ExpiresAt 限制应用会话截止时间，并计入中心请求耗时。
	ExpiresAt time.Time
}

// BrowserLoginFunc establishes a local session before returning, retiring the previous session only after success. BrowserLoginFunc 返回前建立本地会话，成功后才撤销旧会话。
type BrowserLoginFunc func(*gin.Context, *BrowserLoginResult) error

// BrowserLogoutFunc revokes the current local session and clears its cookie, tolerating repeated calls. BrowserLogoutFunc 撤销当前本地会话并清除 Cookie，应允许重复调用。
type BrowserLogoutFunc func(*gin.Context) error

// BrowserClient composes browser login and logout on top of ClientApp; share an instance for ordinary storage. BrowserClient 基于 ClientApp 组装浏览器登录与退出，普通存储应共用同一实例。
type BrowserClient struct {
	app     *ClientApp
	shared  *DeploymentConfig // Session settings for managed deployments. 托管模式的会话配置。
	options BrowserClientOptions
	origin  string
	mu      sync.Mutex
}

// NewBrowserClient validates integration settings without taking ownership of storage. NewBrowserClient 校验接入配置，不接管存储生命周期。
func NewBrowserClient(app *ClientApp, options BrowserClientOptions) (*BrowserClient, error) {
	if app == nil {
		return nil, ErrBrowserConfig
	}
	if err := app.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBrowserConfig, err)
	}
	return newBrowserClient(app, options)
}

// newBrowserClient binds browser state to a validated client. newBrowserClient 将浏览器状态绑定到已校验的客户端。
func newBrowserClient(app *ClientApp, options BrowserClientOptions) (*BrowserClient, error) {
	if options.Origin != "" || options.Storage == nil || options.StateCookie.SecretKey == "" || options.StateCookie.MaxAge < 0 || options.SessionMaxAge < 0 {
		return nil, ErrBrowserConfig
	}
	if options.PKCE && app.config.Mode != ModeTicket && app.config.Mode != ModeOAuth2 {
		return nil, ErrModeUnsupported
	}
	callback, err := url.Parse(options.CallbackURL)
	if err != nil || !validConfigURL(options.CallbackURL) || callback.RawQuery != "" || callback.ForceQuery {
		return nil, ErrBrowserConfig
	}
	if options.StateCookie.Domain != "" || options.StateCookie.Secure && callback.Scheme != "https" {
		return nil, ErrBrowserConfig
	}
	if options.StateCookie.Name == "" {
		options.StateCookie.Name = "dtoken_sso_state"
	}
	if options.StateCookie.Path == "" {
		options.StateCookie.Path = defaultCookiePath(callback.EscapedPath())
	}
	if options.StateCookie.MaxAge == 0 {
		options.StateCookie.MaxAge = 5 * time.Minute
	}
	options.StateCookie.HTTPOnly = true
	if callback.Scheme == "https" {
		options.StateCookie.Secure = true
	}
	if options.StateCookie.SameSite == 0 {
		options.StateCookie.SameSite = http.SameSiteLaxMode
	}
	if options.StateCookie.SameSite == http.SameSiteStrictMode || validateCookieAttributes(options.StateCookie) != nil {
		return nil, ErrBrowserConfig
	}
	if !browserCookiePathMatches(callback.EscapedPath(), options.StateCookie.Path) {
		return nil, ErrBrowserConfig
	}
	if options.SessionMaxAge == 0 {
		options.SessionMaxAge = 2 * time.Hour
	}
	if options.KeyPrefix == "" {
		digest := sha256.Sum256([]byte(url.Values{"client": {app.config.ClientID}, "callback": {options.CallbackURL}}.Encode()))
		options.KeyPrefix = "dtoken:sso:browser:" + hex.EncodeToString(digest[:]) + ":"
	}

	return &BrowserClient{app: app, options: options, origin: callback.Scheme + "://" + callback.Host}, nil
}

// BeginLogin redirects to the center with a local return path, storing state only for credential flows. BeginLogin 按应用内返回路径跳转中心，仅凭证流程保存浏览器状态。
func (b *BrowserClient) BeginLogin(c *gin.Context, returnTo string, extra url.Values) error {
	return b.beginLogin(c, returnTo, extra, false)
}

// beginLogin distinguishes automatic page redirects from an explicit login request. beginLogin 区分受保护页面的自动跳转与主动登录。
func (b *BrowserClient) beginLogin(c *gin.Context, returnTo string, extra url.Values, automatic bool) error {
	w, r := c.Writer, c.Request
	browserHeaders(w)
	if err := r.Context().Err(); err != nil {
		return err
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		return ErrMethodNotAllowed
	}
	if returnTo == "" {
		returnTo = "/"
	}
	if !validBrowserReturnTo(returnTo) {
		return ErrInvalidReturnTo
	}
	values := cloneValues(extra)

	// The flow owns its proof; callers cannot substitute challenge parameters. 流程自行管理证明，调用方不能替换挑战参数。
	for _, key := range []string{b.app.config.Params.CodeChallenge, b.app.config.Params.CodeChallengeMethod, b.app.config.Params.CodeVerifier} {
		if _, exists := values[key]; exists {
			return ErrInvalidPKCE
		}
	}

	// Shared sessions return to the registered site directly, without a pending callback. 共享会话直接返回已登记站点，无需等待应用回调。
	if b.shared != nil && b.shared.Deployment == DeploymentSharedCookie {
		p := b.app.config.Params
		for _, name := range protocolParamNames(p) {
			if values.Has(name) {
				return ErrInvalidRequest
			}
		}
		redirect := b.origin + returnTo
		if sharedCookieDestination(b.shared.Cookie, redirect) == nil {
			return ErrInvalidReturnTo
		}
		values.Set(p.Deployment, string(DeploymentSharedCookie))
		values.Set(p.Client, b.app.config.ClientID)
		values.Set(p.Redirect, redirect)

		// The center may have a session even when its cookie never reaches the application. 即使应用未收到共享 Cookie，中心也可能仍有有效会话。
		if automatic {
			values.Set(p.SharedCookieMiss, "1")
		}

		target, err := b.app.buildServerURL(b.app.config.Endpoints.Authorize, ActionAuthorize, values)
		if err != nil {
			return err
		}
		c.Redirect(http.StatusFound, target)
		return nil
	}

	state, binding := rand.Text(), rand.Text()
	values.Set(b.app.config.Params.Back, state)
	if b.shared != nil {
		if values.Has(b.app.config.Params.Deployment) || values.Has(b.app.config.Params.Callback) {
			return ErrInvalidRequest
		}
		values.Set(b.app.config.Params.Deployment, string(b.shared.Deployment))
	}
	var target, verifier string
	var err error
	if b.options.PKCE {
		verifier = NewPKCEVerifier()
		target, err = b.app.AuthURLWithPKCE(b.options.CallbackURL, verifier, values)
	} else {
		target, err = b.app.AuthURL(b.options.CallbackURL, values)
	}
	if err != nil {
		return err
	}
	record := browserLoginState{Binding: browserBindingHash(binding), ReturnTo: returnTo, ExpiresAt: time.Now().Add(b.options.StateCookie.MaxAge), CodeVerifier: verifier}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := b.options.Storage.Set(r.Context(), b.options.KeyPrefix+state, string(payload), b.options.StateCookie.MaxAge); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := r.Context().Err(); err != nil {
		return err
	}
	SetLoginIDCookie(w, b.stateCookie(state), binding)
	c.Redirect(http.StatusFound, target)
	return nil
}

// CompleteLogin consumes valid browser state before HTTP or shared-store exchange; failures require a new login flow. CompleteLogin 在 HTTP 或共享存储兑换前消费有效浏览器状态，失败后必须重新发起登录。
func (b *BrowserClient) CompleteLogin(c *gin.Context) (*BrowserLoginResult, error) {
	if b.shared != nil && b.shared.Deployment == DeploymentSharedCookie {
		return nil, ErrModeUnsupported
	}
	w, r := c.Writer, c.Request
	browserHeaders(w)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		return nil, ErrMethodNotAllowed
	}
	values, err := parseRequestQuery(r, b.app.config.RequestLimits)
	if err != nil {
		return nil, err
	}
	params := b.app.config.Params
	state := values.Get(params.Back)
	if len(values[params.Back]) != 1 || !validBrowserStateID(state) {
		return nil, ErrInvalidLoginState
	}
	req := CredentialRequest{Mode: b.app.config.Mode, RedirectURI: b.options.CallbackURL}
	credentialKey := map[Mode]string{ModeTicket: params.Ticket, ModeOAuth2: params.Code, ModeSharedToken: params.TokenValue, ModeRemoteSession: params.SessionID}[req.Mode]
	for _, key := range []string{params.Ticket, params.Code, params.TokenValue, params.SessionID} {
		if key == credentialKey {
			if len(values[key]) != 1 || values.Get(key) == "" {
				return nil, ErrInvalidRequest
			}
		} else if len(values[key]) != 0 {
			return nil, ErrInvalidRequest
		}
	}
	req.Ticket, req.Code = values.Get(params.Ticket), values.Get(params.Code)
	req.TokenValue, req.SessionID = values.Get(params.TokenValue), values.Get(params.SessionID)
	if err := validateScalarParameters(values, params); err != nil {
		return nil, err
	}
	record, err := b.consumeState(r, state)
	if err != nil {
		return nil, err
	}
	ClearLoginIDCookie(w, b.stateCookie(state))
	req.CodeVerifier = record.CodeVerifier

	started := time.Now()
	var identity *TicketExchangeResult
	if req.Mode == ModeTicket || req.Mode == ModeOAuth2 {
		identity, err = b.app.ExchangeCredential(r.Context(), req)
	} else {
		var info *CredentialInfo
		info, err = b.app.UserInfo(r.Context(), req)
		if err == nil {
			if !info.Active || info.ClientID != b.app.config.ClientID || info.Mode != req.Mode || info.ExpiresIn < -1 || info.ExpiresIn == 0 {
				err = ErrInvalidRequest
			} else {
				identity = &TicketExchangeResult{LoginID: info.LoginID, CenterID: info.LoginID, Scopes: info.Scopes, Extra: info.Extra, RemainTokenTimeout: info.ExpiresIn}
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBrowserExchange, err)
	}
	if err := r.Context().Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBrowserExchange, err)
	}
	expiresAt, err := browserSessionDeadline(identity, started, b.options.SessionMaxAge)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBrowserExchange, err)
	}
	result := &BrowserLoginResult{Identity: *identity, ReturnTo: record.ReturnTo, ExpiresAt: expiresAt}
	if b.shared != nil {
		if err := b.establishTerminal(c, result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// CallbackHandler completes credential-based login. Pass nil in patterns two and three. CallbackHandler 完成凭证登录，模式二、三传 nil。
func (b *BrowserClient) CallbackHandler(login BrowserLoginFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		r := c.Request
		if (b.shared != nil && login != nil) || (b.shared == nil && login == nil) {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		result, err := b.CompleteLogin(c)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		if login != nil {
			if err := login(c, result); err != nil {
				browserWriteError(c, err)
				return
			}
		}
		if err := r.Context().Err(); err != nil {
			browserWriteError(c, err)
			return
		}
		c.Redirect(http.StatusSeeOther, result.ReturnTo)
	}
}

// LogoutHandler requires same-origin POST and defaults managed global logout to browser scope except for full shared-store sessions. LogoutHandler 要求同源 POST，除完整共享存储会话外，托管全局退出默认确认当前浏览器范围。
func (b *BrowserClient) LogoutHandler(logout BrowserLogoutFunc, global bool, returnTo string) gin.HandlerFunc {
	if b != nil && b.shared != nil && global && logout == nil {
		scope := LogoutScopeAccount
		if b.shared.Deployment == DeploymentSharedCookie || b.shared.Deployment == DeploymentHTTP || usesUUIDCookie(b.shared.Sessions) {
			scope = LogoutScopeBrowser
		}
		return b.ScopedLogoutHandler(scope, returnTo)
	}
	return func(c *gin.Context) {
		w, r := c.Writer, c.Request
		browserHeaders(w)
		if !b.validLogoutPost(c) {
			return
		}
		if (b.shared != nil && (logout != nil || (!global && b.shared.Deployment == DeploymentSharedCookie))) || (b.shared == nil && logout == nil) {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		target := returnTo
		if target == "" {
			target = "/"
		}
		if !validBrowserReturnTo(target) {
			browserWriteError(c, ErrInvalidReturnTo)
			return
		}
		if global {
			var err error
			target, err = b.app.SignoutURL("", nil)
			if err != nil {
				browserWriteError(c, err)
				return
			}
		}
		if err := r.Context().Err(); err != nil {
			browserWriteError(c, err)
			return
		}
		// Leave the shared cookie intact until the center has resolved the logout subject. 中心确认注销主体前保留共享 Cookie。
		if b.shared != nil && b.shared.Deployment != DeploymentSharedCookie {
			if err := b.logoutTerminal(c); err != nil {
				browserWriteError(c, err)
				return
			}
		} else if logout != nil {
			if err := logout(c); err != nil {
				browserWriteError(c, err)
				return
			}
		}
		if err := r.Context().Err(); err != nil {
			browserWriteError(c, err)
			return
		}
		c.Redirect(http.StatusSeeOther, target)
	}
}

// browserSessionDeadline limits local login without overflowing remote seconds. browserSessionDeadline 限制本地登录期限且避免远端秒数溢出。
func browserSessionDeadline(identity *TicketExchangeResult, started time.Time, maxAge time.Duration) (time.Time, error) {
	if identity == nil || identity.LoginID == "" {
		return time.Time{}, ErrUserIDEmpty
	}
	for _, seconds := range []int64{identity.RemainTokenTimeout, identity.RemainSessionTimeout} {
		if seconds < -1 {
			return time.Time{}, ErrInvalidRequest
		}
		if seconds > 0 && seconds <= int64(maxAge/time.Second) {
			maxAge = min(maxAge, time.Duration(seconds)*time.Second)
		}
	}
	deadline := started.Add(maxAge)
	if !time.Now().Before(deadline) {
		return time.Time{}, ErrRequestExpired
	}
	return deadline, nil
}

// validBrowserReturnTo rejects external, ambiguous, and control-containing redirect targets. validBrowserReturnTo 拒绝外部、歧义及含控制字符的跳转目标。
func validBrowserReturnTo(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.IsAbs() || u.Host != "" || u.Opaque != "" || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.HasPrefix(u.Path, "//") {
		return false
	}
	decoded, err := url.PathUnescape(value)
	if err != nil {
		return false
	}
	for _, ch := range decoded {
		if ch == '\\' || ch < 0x20 || ch == 0x7f {
			return false
		}
	}
	return true
}

// browserCookiePathMatches follows browser cookie path matching. browserCookiePathMatches 遵循浏览器 Cookie 路径匹配规则。
func browserCookiePathMatches(path, cookiePath string) bool {
	path = defaultCookiePath(path)
	return path == cookiePath || (strings.HasPrefix(path, cookiePath) && (strings.HasSuffix(cookiePath, "/") || strings.HasPrefix(strings.TrimPrefix(path, cookiePath), "/")))
}

// browserHeaders prevents caching and callback credential referrer leakage. browserHeaders 防止缓存及回调凭证通过来源地址泄露。
func browserHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

// browserWriteError returns bounded public errors without exposing upstream bodies or credentials. browserWriteError 返回固定公开错误，不泄露上游响应体或凭证。
func browserWriteError(c *gin.Context, err error) {
	browserHeaders(c.Writer)
	status, message := http.StatusInternalServerError, "sso browser operation failed"
	switch {
	case errors.Is(err, ErrRequestTooLarge):
		status, message = http.StatusRequestEntityTooLarge, ErrRequestTooLarge.Error()
	case errors.Is(err, ErrBrowserExchange):
		status, message = http.StatusBadGateway, "sso exchange failed; restart login"
	case errors.Is(err, ErrStorageUnavailable), errors.Is(err, ErrAuthorizationPolicyUnavailable):
		// Backend failures take precedence over a wrapped session error. 后端故障优先于其包装的会话错误。
		status = statusFromError(err)
	case errors.Is(err, ErrAuthorizationDenied):
		status, message = http.StatusForbidden, ErrAuthorizationDenied.Error()
	case errors.Is(err, ErrSharedSession), errors.Is(err, ErrSessionRevoked):
		status, message = http.StatusUnauthorized, ErrSharedSession.Error()
	case errors.Is(err, ErrInvalidLoginState):
		status, message = http.StatusBadRequest, ErrInvalidLoginState.Error()
	case errors.Is(err, ErrInvalidReturnTo), errors.Is(err, ErrInvalidRequest), errors.Is(err, ErrInvalidPKCE):
		status, message = http.StatusBadRequest, "invalid browser request"
	case errors.Is(err, ErrMethodNotAllowed):
		status, message = http.StatusMethodNotAllowed, "method not allowed"
	}
	writeTextError(c, status, message)
}

// writeTextError stops the Gin chain and preserves the plain-text callback error format. writeTextError 终止 Gin 处理链并保留回调的纯文本错误格式。
func writeTextError(c *gin.Context, status int, message string) {
	c.Abort()
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.Header("X-Content-Type-Options", "nosniff")
	c.String(status, "%s\n", message)
}
