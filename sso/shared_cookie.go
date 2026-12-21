package sso

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrSharedSession indicates a missing or changed shared session on return from the center. ErrSharedSession 表示中心回调时共享会话缺失或已变化。
var ErrSharedSession = errors.New("shared SSO session unavailable")

// ResolveSessionCookie verifies the signed token and looks up the current session without creating one. ResolveSessionCookie 校验签名令牌并查询当前会话，不创建会话。
func ResolveSessionCookie(r *http.Request, cookie CookieOptions, sessions SessionBackend) (*SessionInfo, error) {
	cookie = normalizeCookieOptions(cookie)
	if sessions == nil || cookie.SecretKey == "" {
		return nil, ErrSSOConfig
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if len(r.CookiesNamed(cookie.Name)) != 1 {
		return nil, nil
	}
	token, ok := LoginIDFromCookie(cookie)(r)
	if !ok {
		return nil, nil
	}

	info, err := sessions.Resolve(r.Context(), token)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if info == nil || info.LoginID == "" {
		return nil, nil
	}
	// A different token is a backend inconsistency. Restarting login cannot repair it. 令牌不一致表示后端结果异常，重新登录无法修复。
	if info.Token != "" && info.Token != token {
		return nil, fmt.Errorf("%w: session token mismatch", ErrStorageUnavailable)
	}
	if deadline := info.deadline(); !deadline.IsZero() && !time.Now().Before(deadline) {
		return nil, nil
	}

	// Backends may omit the token or share the returned record. 后端可省略令牌或共用记录，补充令牌时避免修改原对象。
	current := *info
	current.Token = token
	if info.Grant != nil {
		grant := *info.Grant
		current.Grant = &grant
	}
	return &current, nil
}

// centerSession uses one identity source for authorization and logout. centerSession 为授权和退出使用同一身份来源。
func (h *HTTPServer) centerSession(r *http.Request) (*SessionInfo, error) {
	if h.options.Sessions != nil {
		info, err := ResolveSessionCookie(r, h.options.Cookie, h.options.Sessions)
		// An application grant cannot authenticate the center even on shared storage. 即使共享存储，应用授权也不能用于登录中心。
		if info != nil && info.Grant != nil {
			return nil, nil
		}
		return info, err
	}
	id, ok := h.options.LoginIDResolver(r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if !ok || id == "" {
		return nil, nil
	}
	return &SessionInfo{LoginID: id}, nil
}

// sharedCookieCovers checks the domain, path and transport of a public URL. sharedCookieCovers 检查公开地址的域名、路径和传输协议。
func sharedCookieCovers(cookie CookieOptions, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !validConfigURL(raw) || (cookie.Secure && u.Scheme != "https") ||
		!browserCookiePathMatches(u.EscapedPath(), defaultCookiePath(cookie.Path)) {
		return false
	}
	domain := strings.ToLower(strings.TrimPrefix(cookie.Domain, "."))
	host := strings.ToLower(u.Hostname())
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// sharedReturn binds authorization to the original application, state and live session. sharedReturn 将授权绑定到原应用、状态和有效会话。
func sharedReturn(clientID, redirect, state string, info *SessionInfo) url.Values {
	return url.Values{
		"purpose": {"sso.shared-cookie.v1"}, "client": {clientID}, "redirect": {redirect},
		"state": {state}, "subject": {info.LoginID}, "token": {info.Token},
	}
}

// validateSharedAuthorization checks the shared-cookie request before login and issuance. validateSharedAuthorization 在登录与授权前检查共享 Cookie 请求。
func (h *HTTPServer) validateSharedAuthorization(client *Client, values url.Values) error {
	p := h.options.Params
	redirect, state := values.Get(p.Redirect), values.Get(p.Back)
	if values.Get(p.Deployment) != string(DeploymentSharedCookie) {
		return ErrModeUnsupported
	}
	if h.options.Sessions == nil || !client.SharedCookie || client.ClientID == ClientAnonymous || !validBrowserStateID(state) {
		return ErrInvalidRequest
	}
	for _, key := range protocolParamNames(p) {
		switch key {
		case p.Client, p.Redirect, p.Deployment, p.Back, p.Sign, p.Timestamp, p.Nonce, p.Action:
			continue
		}
		if values.Has(key) {
			return ErrInvalidRequest
		}
	}
	if !sharedCookieCovers(h.options.Cookie, redirect) || strings.Contains(redirect, "?") {
		return ErrInvalidRedirectURI
	}
	return nil
}

// sharedCallback signs only the return proof for transmission, keeping identity and token private. sharedCallback 仅传递返回证明，身份和令牌保留在服务端。
func (h *HTTPServer) sharedCallback(r *http.Request, client *Client, values url.Values, info *SessionInfo) (string, error) {
	p := h.options.Params
	redirect, state := values.Get(p.Redirect), values.Get(p.Back)
	if err := h.validateSharedAuthorization(client, values); err != nil {
		return "", err
	}
	if err := h.options.ReplayProtection.claim(r.Context(), values, p, ActionAuthorize); err != nil {
		return "", err
	}
	_, err := h.evaluateAuthorization(r.Context(), AuthorizationRequest{
		Phase: AuthorizationIssue, ClientID: client.ClientID, LoginID: info.LoginID, Deployment: DeploymentSharedCookie,
	})
	if err != nil {
		return "", err
	}
	if err := r.Context().Err(); err != nil {
		return "", err
	}

	signature := NewSigner(h.options.Cookie.SecretKey).Sign(sharedReturn(client.ClientID, redirect, state, info))
	return redirect + "?" + url.Values{p.Back: {state}, p.Sign: {signature}}.Encode(), nil
}

// verifySharedReturn confirms the center approved this session before consuming state. verifySharedReturn 在消费状态前确认中心已授权当前会话。
func (b *BrowserClient) verifySharedReturn(r *http.Request, values url.Values, state string) (*SessionInfo, error) {
	cfg := b.shared
	p := b.app.config.Params
	if len(values) != 2 || len(values[p.Sign]) != 1 {
		return nil, ErrInvalidRequest
	}
	info, err := ResolveSessionCookie(r, cfg.Cookie, cfg.Sessions)
	if err != nil {
		return nil, err
	}
	if info == nil || info.Grant != nil {
		return nil, ErrSharedSession
	}
	proof := sharedReturn(b.app.config.ClientID, b.options.CallbackURL, state, info)
	proof.Set(DefaultParamNames().Sign, values.Get(p.Sign))
	if !verifyProtocolSignature(proof, DefaultParamNames(), cfg.Cookie.SecretKey, cfg.Cookie.VerificationKey) {
		return nil, ErrSharedSession
	}
	return info, nil
}

// validateSessions rejects competing center identity sources before client registration. validateSessions 在登记应用前拒绝冲突的中心身份来源。
func (o HTTPOptions) validateSessions(keys []string) error {
	if o.LogoutOrigin != "" && (browserRequestOrigin(o.LogoutOrigin) == "" || o.Sessions == nil || !o.CheckSign || !o.EnableSLO || o.ReplayProtection == nil) {
		return configError("LogoutOrigin", "requires a public origin, Sessions, signing, replay protection and SLO", ErrLogoutScopeUnsupported)
	}
	if o.Sessions != nil {
		if o.LoginIDResolver != nil || o.CenterLogout != nil {
			return configError("Sessions", "cannot combine with LoginIDResolver or CenterLogout", nil)
		}
		if o.Cookie.SecretKey == "" {
			return configError("Cookie.SecretKey", "a session cookie signing key is required", ErrSignSecretRequired)
		}
	}
	for _, key := range keys {
		client := o.Clients[key]
		if client.IndependentCallbackURL != "" {
			if _, ok := o.Sessions.(CenterSessionResolver); !ok || !o.CheckSign || !o.EnableSLO {
				return configError("Sessions", "HTTP session exchange requires CenterSessionResolver, signing and SLO", nil)
			}
		}
		if client.SharedStore || client.IndependentCallbackURL != "" {
			if o.Sessions == nil {
				return configError("Sessions", "managed Ticket clients require center sessions", nil)
			}
			if o.Cookie.SameSite == http.SameSiteStrictMode {
				return configError("Cookie.SameSite", "managed Ticket login requires cross-site navigation to the center", nil)
			}
		}
		if !client.SharedCookie {
			continue
		}
		if o.Sessions == nil {
			return configError("Sessions", "shared-cookie clients require a session backend", nil)
		}
		for _, target := range client.RedirectURIs {
			if !sharedCookieCovers(o.Cookie, target) || strings.Contains(target, "?") {
				return configError("Client.RedirectURIs", "requires a query-free callback covered by the shared cookie", ErrInvalidRedirectURI)
			}
		}
	}
	return nil
}
