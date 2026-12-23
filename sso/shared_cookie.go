package sso

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

// ErrSharedSession indicates a missing or changed shared session. ErrSharedSession 表示共享会话缺失或已变化。
var ErrSharedSession = errors.New("shared SSO session unavailable")

// ErrSharedLoginLoop reports repeated automatic redirects for the same active center session and page. ErrSharedLoginLoop 表示同一有效中心会话反复自动跳回同一页面。
var ErrSharedLoginLoop = errors.New("repeated SSO redirect, check shared cookie and session configuration")

// ResolveSessionCookie resolves an opaque or signed token using its configured backend. ResolveSessionCookie 按会话后端读取随机令牌或签名令牌并查询当前会话。
func ResolveSessionCookie(r *http.Request, cookie CookieOptions, sessions SessionBackend) (*SessionInfo, error) {
	cookie = normalizeCookieOptions(cookie)
	raw := usesUUIDCookie(sessions)
	if sessions == nil || !raw && cookie.SecretKey == "" {
		return nil, ErrSSOConfig
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	cookies := r.CookiesNamed(cookie.Name)
	if len(cookies) != 1 {
		return nil, nil
	}
	token := cookies[0].Value
	if !raw {
		var ok bool
		token, ok = decodeLoginIDCookie(token, cookie.SecretKey, cookie.VerificationKey)
		if !ok {
			return nil, nil
		}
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
	return err == nil && validConfigURL(raw) && sharedCookieSite(cookie, u) &&
		browserCookiePathMatches(u.EscapedPath(), defaultCookiePath(cookie.Path))
}

// sharedCookieSite checks the host and transport separately from the destination path. sharedCookieSite 单独校验主机和传输协议，实际返回路径另行检查。
func sharedCookieSite(cookie CookieOptions, u *url.URL) bool {
	domain := strings.ToLower(strings.TrimPrefix(cookie.Domain, "."))
	host := strings.ToLower(u.Hostname())
	return (!cookie.Secure || u.Scheme == "https") && domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// sharedCookieOrigin validates an application origin even when the cookie covers only part of its site. sharedCookieOrigin 校验应用来源，允许 Cookie 仅覆盖部分业务路径。
func sharedCookieOrigin(cookie CookieOptions, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || normalizedHTTPOrigin(u) == "" || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || !sharedCookieSite(cookie, u) {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// sharedCookieDestination accepts local page paths and their original queries within the cookie scope. sharedCookieDestination 接受共享 Cookie 范围内的业务路径和原查询串。
func sharedCookieDestination(cookie CookieOptions, raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || normalizedHTTPOrigin(u) == "" || strings.Contains(raw, "#") || hasConfigWhitespace(raw) ||
		!sharedCookieSite(cookie, u) || !browserCookiePathMatches(u.EscapedPath(), defaultCookiePath(cookie.Path)) ||
		!validBrowserReturnTo(u.RequestURI()) {
		return nil
	}

	// Browsers resolve dot segments before deciding which cookies to send. 浏览器会先解析点路径段，再决定发送哪些 Cookie。
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return nil
		}
	}
	return u
}

// validateSharedAuthorization restricts direct returns to the application's registered origins. validateSharedAuthorization 只允许直接返回当前应用登记的来源。
func (h *HTTPServer) validateSharedAuthorization(client *Client, values url.Values) error {
	p := h.options.Params
	if values.Get(p.Deployment) != string(DeploymentSharedCookie) {
		return ErrModeUnsupported
	}
	if h.options.Sessions == nil || !client.SharedCookie || client.ClientID == ClientAnonymous {
		return ErrInvalidRequest
	}
	if values.Has(p.SharedCookieMiss) && values.Get(p.SharedCookieMiss) != "1" {
		return ErrInvalidRequest
	}
	for _, key := range protocolParamNames(p) {
		switch key {
		case p.Client, p.Redirect, p.Deployment, p.SharedCookieMiss, p.Sign, p.Timestamp, p.Nonce, p.Action:
			continue
		}
		if values.Has(key) {
			return ErrInvalidRequest
		}
	}
	target := sharedCookieDestination(h.options.Cookie, values.Get(p.Redirect))
	if target == nil {
		return ErrInvalidRedirectURI
	}
	for _, origin := range client.AllowOrigins {
		if originMatchesURL(origin, target) {
			return nil
		}
	}
	return ErrInvalidRedirectURI
}

// authorizeSharedReturn checks access before returning directly to the requested page. authorizeSharedReturn 在直跳原业务页面前检查授权。
func (h *HTTPServer) authorizeSharedReturn(r *http.Request, client *Client, values url.Values, info *SessionInfo) error {
	if err := h.validateSharedAuthorization(client, values); err != nil {
		return err
	}
	if err := h.options.ReplayProtection.claim(r.Context(), values, h.options.Params, ActionAuthorize); err != nil {
		return err
	}
	_, err := h.evaluateAuthorization(r.Context(), AuthorizationRequest{
		Phase: AuthorizationIssue, ClientID: client.ClientID, LoginID: info.LoginID, Deployment: DeploymentSharedCookie,
	})
	if err != nil {
		return err
	}
	if values.Has(h.options.Params.SharedCookieMiss) {
		if err := h.guardSharedReturn(r, client.ClientID, info.Token, values.Get(h.options.Params.Redirect)); err != nil {
			return err
		}
	}
	return r.Context().Err()
}

// guardSharedReturn allows one automatic return per active session, application and destination in a short window. guardSharedReturn 在短时间内仅允许同一有效会话自动返回同一应用页面一次。
func (h *HTTPServer) guardSharedReturn(r *http.Request, clientID, token, destination string) error {
	const window = 5 * time.Second
	ctx, s := r.Context(), h.server

	// Use the center's shared replay store across replicas when configured. 已配置防重放时，中心各副本共用其存储。
	store, prefix := s.storage, s.keyPrefix+s.authType
	if replay := h.options.ReplayProtection; replay != nil {
		store, prefix = replay.storage, replay.prefix
	}
	key := prefix + "sso:shared-return:v1:" + sessionDigest(clientID) + ":" + sessionDigest(token) + ":" + sessionDigest(destination)
	if atomic, ok := store.(contract.AtomicStorage); ok {
		added, err := atomic.SetIfAbsent(ctx, key, "1", window)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if !added {
			return ErrSharedLoginLoop
		}
		return nil
	}

	seen, err := store.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if seen != nil {
		return ErrSharedLoginLoop
	}
	if err := store.Set(ctx, key, "1", window); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return nil
}

// validateSharedTokenCookie keeps UUID cookies within the selected deployment's scope. validateSharedTokenCookie 校验 UUID Cookie 的部署范围。
func validateSharedTokenCookie(cookie CookieOptions, mode Deployment) error {
	if cookie.SecretKey != "" || cookie.VerificationKey != "" {
		return configError("Cookie", "UUID session cookies cannot use cookie signing keys", nil)
	}
	if mode == DeploymentSharedCookie && cookie.Domain == "" {
		return configError("Cookie.Domain", "shared cookies require a parent domain", nil)
	}
	if mode != DeploymentSharedCookie && (cookie.Domain != "" || cookie.SameSite == http.SameSiteStrictMode) {
		return configError("Cookie", "cross-site login requires a host-only cookie usable across sites", nil)
	}
	return nil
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
		if usesUUIDCookie(o.Sessions) {
			mode := sharedTokenMode(o.Sessions)
			if mode == "" {
				mode = DeploymentHTTP
			}
			switch backend := o.Sessions.(type) {
			case *independentBackend:
				return configError("Sessions", "an application backend cannot serve center logins", nil)
			case *authBackend:
				if backend.clientID != "" {
					return configError("Sessions", "an application backend cannot serve center logins", nil)
				}
			case *uuidSessionBackend:
				if backend.clientID != "" {
					return configError("Sessions", "an application backend cannot serve center logins", nil)
				}
			}
			if err := validateSharedTokenCookie(o.Cookie, mode); err != nil {
				return err
			}
			if o.AllowAnonymousClient || !o.CheckSign || o.ReplayProtection == nil {
				return configError("Sessions", "UUID cookies require named clients, signing and replay protection", nil)
			}
		} else if o.Cookie.SecretKey == "" {
			return configError("Cookie.SecretKey", "a session cookie signing key is required", ErrSignSecretRequired)
		}
	}
	for _, key := range keys {
		client := o.Clients[key]
		if !acceptsSessionClient(o.Sessions, &client) {
			return configError("Sessions", "UUID sessions require matching deployments and PKCE for Ticket clients", ErrModeUnsupported)
		}
		if client.IndependentCallbackURL != "" {
			if !canResolveCenter(o.Sessions) || !o.CheckSign || !o.EnableSLO {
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
		if len(client.AllowOrigins) == 0 || len(client.RedirectURIs) != 0 {
			return configError("Client.AllowOrigins", "shared cookies require application origins without login callbacks", ErrInvalidRedirectURI)
		}
		for _, origin := range client.AllowOrigins {
			if sharedCookieOrigin(o.Cookie, origin) == "" {
				return configError("Client.AllowOrigins", "requires an application origin covered by the shared cookie", ErrInvalidRedirectURI)
			}
		}
	}
	return nil
}
