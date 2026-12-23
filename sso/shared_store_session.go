package sso

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// validateStoreAuthorization requires an explicit Ticket request with browser state and no logout callback. validateStoreAuthorization 要求携带浏览器状态的显式 Ticket 请求且不登记注销回调。
func validateStoreAuthorization(values url.Values, p ParamNames) error {
	if values.Get(p.Deployment) != string(DeploymentSharedStore) || Mode(values.Get(p.Mode)) != ModeTicket {
		return ErrModeUnsupported
	}
	if !validBrowserStateID(values.Get(p.Back)) || values.Has(p.Callback) {
		return ErrInvalidRequest
	}
	return nil
}

// canResolveCenter accepts the engine's account lookup or a custom reference resolver. canResolveCenter 接受引擎账号查询或自定义关联查询。
func canResolveCenter(sessions SessionBackend) bool {
	_, auth := sessions.(*authBackend)
	_, resolver := sessions.(CenterSessionResolver)
	return auth || resolver
}

// sharedStoreClient identifies the local recipient allowed to receive the shared UUID. sharedStoreClient 标识可以接收共享 UUID 的本地应用。
func sharedStoreClient(sessions SessionBackend) string {
	switch backend := sessions.(type) {
	case *authBackend:
		return backend.clientID
	case *uuidSessionBackend:
		return backend.clientID
	}
	return ""
}

// checkCenterGrant verifies the original center login and only shortens its authorization deadline. checkCenterGrant 核实原中心登录，仅允许缩短授权期限。
func checkCenterGrant(ctx context.Context, centers SessionBackend, grant *SessionGrant, clientID, loginID string) error {
	if centers == nil || grant == nil || grant.ClientID != clientID || grant.CenterID != loginID || grant.CenterSessionID == "" || loginID == "" {
		return ErrInvalidTicket
	}
	var center *SessionInfo
	var err error
	switch backend := centers.(type) {
	case *authBackend:
		center, err = backend.resolveCenter(ctx, loginID, grant.CenterSessionID)
	case CenterSessionResolver:
		center, err = backend.ResolveCenterSession(ctx, grant.CenterSessionID)
	default:
		return ErrSSOConfig
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if center == nil {
		return ErrSessionRevoked
	}

	// Inconsistent backend data must not restart the login flow. 后端返回的关联数据不一致时禁止反复发起登录。
	if center.Grant != nil || center.LoginID != loginID || center.CenterSessionID != grant.CenterSessionID || center.Token != "" {
		return ErrSharedSession
	}
	if limit := center.deadline(); !limit.IsZero() && (grant.ExpiresAt.IsZero() || limit.Before(grant.ExpiresAt)) {
		grant.ExpiresAt = limit
	}
	if !grant.ExpiresAt.IsZero() && !time.Now().Before(grant.ExpiresAt) {
		return ErrSessionRevoked
	}
	return nil
}

// ResolveLoginID returns the current subject without resolving unused session fields for shared tokens. ResolveLoginID 返回当前登录 ID，共享令牌无需构造额外会话字段。
func (b *BrowserClient) ResolveLoginID(r *http.Request) (string, error) {
	if b == nil || b.shared == nil || r == nil {
		return "", ErrBrowserConfig
	}
	if auth, ok := b.shared.Sessions.(*authBackend); ok {
		cookies := r.CookiesNamed(b.shared.Cookie.Name)
		if len(cookies) != 1 {
			return "", r.Context().Err()
		}
		return auth.resolveLoginID(r.Context(), cookies[0].Value)
	}
	backend, ok := b.shared.Sessions.(*uuidSessionBackend)
	if !ok {
		info, err := b.ResolveSession(r)
		if err != nil || info == nil {
			return "", err
		}
		return info.LoginID, nil
	}

	cookies := r.CookiesNamed(b.shared.Cookie.Name)
	if len(cookies) != 1 || !validSharedToken(cookies[0].Value) {
		return "", r.Context().Err()
	}
	id, err := backend.read(r.Context(), backend.tokenPrefix+sessionDigest(cookies[0].Value))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return id, nil
}

// ResolveSession returns the authenticated session and its center association without redirecting. ResolveSession 查询当前部署与应用的有效会话及中心关联，不触发跳转。
func (b *BrowserClient) ResolveSession(r *http.Request) (*SessionInfo, error) {
	if b == nil || b.shared == nil {
		return nil, ErrBrowserConfig
	}
	info, err := ResolveSessionCookie(r, b.shared.Cookie, b.shared.Sessions)
	if err != nil || info == nil {
		return nil, err
	}
	if b.shared.Deployment == DeploymentSharedCookie {
		if info.Grant != nil {
			return nil, ErrSharedSession
		}
		return info, nil
	}
	if !b.ownsTerminal(info) {
		return nil, ErrSharedSession
	}

	// The UUID lookup already read the live center mapping. UUID 查询已核对共享中心会话。
	if b.shared.Deployment == DeploymentHTTP || usesSharedTokens(b.shared.Sessions) {
		return info, nil
	}

	// A missing center login means a fresh browser flow is required. 中心登录已失效时应重新发起登录。
	if err := checkCenterGrant(r.Context(), b.app.centers, info.Grant, b.app.config.ClientID, info.LoginID); err != nil {
		if err == ErrSessionRevoked {
			return nil, nil
		}
		return nil, err
	}
	return info, nil
}

// ownsTerminal verifies that the resolved session belongs to this application and deployment. ownsTerminal 校验会话是否属于当前应用及部署模式。
func (b *BrowserClient) ownsTerminal(info *SessionInfo) bool {
	if info == nil || info.Grant == nil || info.Grant.ClientID != b.app.config.ClientID || info.Grant.CenterID == "" || info.Grant.CenterSessionID == "" {
		return false
	}
	if b.shared.Deployment == DeploymentHTTP {
		return info.Grant.Independent
	}
	return !info.Grant.Independent && info.Grant.CenterID == info.LoginID
}

// establishTerminal reuses a shared UUID or creates an application session after exchange. establishTerminal 在兑换后复用共享 UUID 或创建应用会话。
func (b *BrowserClient) establishTerminal(c *gin.Context, result *BrowserLoginResult) error {
	ctx := c.Request.Context()
	cfg := b.shared
	cookie := cfg.Cookie
	if sharedTokenMode(cfg.Sessions) == DeploymentSharedStore {
		return b.acceptSharedToken(c, result)
	}
	previous, err := ResolveSessionCookie(c.Request, cookie, cfg.Sessions)
	if err != nil {
		return err
	}
	if previous != nil && !b.ownsTerminal(previous) {
		return ErrSharedSession
	}

	grant := result.Identity.Grant
	clientID, id := b.app.config.ClientID, result.Identity.LoginID
	if cfg.Deployment == DeploymentHTTP {
		if grant == nil || !grant.Independent || grant.ClientID != clientID || grant.CenterID != id || grant.CenterSessionID == "" || result.Identity.CenterID != id {
			return ErrInvalidTicket
		}
		if !grant.ExpiresAt.IsZero() && !time.Now().Before(grant.ExpiresAt) {
			return ErrSessionRevoked
		}
		if cfg.MapLoginID != nil {
			id, err = cfg.MapLoginID(ctx, grant.CenterID)
			if err != nil {
				return err
			}
			if id == "" || !utf8.ValidString(id) {
				return ErrUserIDEmpty
			}
		}
	} else if err := checkCenterGrant(ctx, b.app.centers, grant, clientID, id); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := result.ExpiresAt
	if limit := time.Now().Add(cookie.MaxAge); limit.Before(deadline) {
		deadline = limit
	}
	if !grant.ExpiresAt.IsZero() && grant.ExpiresAt.Before(deadline) {
		deadline = grant.ExpiresAt
	}
	if !time.Now().Before(deadline) {
		return ErrSessionRevoked
	}

	trusted := *grant
	local, err := cfg.Sessions.Create(ctx, SessionCreate{LoginID: id, ClientID: clientID, ExpiresAt: deadline, Grant: &trusted})
	if err == ErrRequestExpired {
		return ErrSessionRevoked
	}
	if err == ErrSessionRevoked || errors.Is(err, ErrAuthorizationDenied) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}

	// Built-in child backends always issue a fresh token. A custom backend may reuse a previous login. 内置子会话后端每次都签发新令牌，自定义后端可能复用已有登录。
	published := false
	switch cfg.Sessions.(type) {
	case *sessionBackend, *independentBackend:
		defer func() {
			if !published {
				cleanup, cancel := loginCleanupContext(ctx)
				defer cancel()
				_ = revokeTerminal(cleanup, cfg.Sessions, local)
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !b.ownsTerminal(local) || local.LoginID != id || local.Grant.CenterSessionID != grant.CenterSessionID ||
		local.Grant.CenterID != grant.CenterID || !local.Grant.ExpiresAt.Equal(grant.ExpiresAt) ||
		local.Token == "" || !utf8.ValidString(local.Token) || local.ExpiresAt.IsZero() || local.ExpiresAt.After(deadline) {
		return ErrSharedSession
	}

	deadline = local.deadline()

	// Recheck after creation so a concurrent center logout cannot publish a stale cookie. 创建后复查中心登录，避免并发退出后写入失效 Cookie。
	if cfg.Deployment == DeploymentHTTP {
		current, err := cfg.Sessions.Resolve(ctx, local.Token)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if current == nil {
			return ErrSessionRevoked
		}
		if !b.ownsTerminal(current) || current.LoginID != id || current.Grant.CenterID != grant.CenterID || current.Grant.CenterSessionID != grant.CenterSessionID ||
			(current.Token != "" && current.Token != local.Token) {
			return ErrSharedSession
		}
		if limit := current.deadline(); !limit.IsZero() && limit.Before(deadline) {
			deadline = limit
		}
	} else if err := checkCenterGrant(ctx, b.app.centers, grant, clientID, id); err != nil {
		return err
	}
	if !grant.ExpiresAt.IsZero() && grant.ExpiresAt.Before(deadline) {
		deadline = grant.ExpiresAt
	}
	if !time.Now().Before(deadline) {
		return ErrSessionRevoked
	}

	if previous != nil && previous.Token != local.Token {
		if err := revokeTerminal(ctx, cfg.Sessions, previous); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cookie.MaxAge = time.Until(deadline)
	if cookie.MaxAge <= 0 {
		return ErrSessionRevoked
	}
	if usesUUIDCookie(cfg.Sessions) {
		writeSessionCookie(c.Writer, cookie, local.Token, deadline)
	} else {
		setLoginCookieUntil(c.Writer, cookie, local.Token, deadline)
	}
	published = true
	result.Identity.LoginID = id
	result.ExpiresAt = deadline
	return nil
}

// acceptSharedToken limits this host's cookie without changing the shared session lifetime. acceptSharedToken 限制本域 Cookie 期限，不改变共享会话寿命。
func (b *BrowserClient) acceptSharedToken(c *gin.Context, result *BrowserLoginResult) error {
	ctx := c.Request.Context()
	identity := &result.Identity
	token := identity.TokenValue
	identity.TokenValue = ""
	grant := identity.Grant
	if !validSharedToken(token) || grant == nil || grant.Independent || grant.CenterSessionID != sessionDigest(token) ||
		grant.ClientID != b.app.config.ClientID || grant.CenterID != identity.LoginID || identity.LoginID == "" {
		return ErrInvalidTicket
	}

	// Engine logout may retain a state marker with a positive TTL. 引擎下线后可能保留有期限的状态标记，须同时核对身份。
	cookie := b.shared.Cookie
	deadline := time.Now().Add(cookie.MaxAge)
	switch backend := b.shared.Sessions.(type) {
	case *authBackend:
		limit, err := backend.tokenDeadline(ctx, token)
		if err != nil {
			return err
		}
		id, err := backend.resolveLoginID(ctx, token)
		if err != nil {
			return err
		}
		if id != identity.LoginID || limit.IsZero() {
			return ErrSessionRevoked
		}
		if limit.Before(deadline) {
			deadline = limit
		}
	case *uuidSessionBackend:
		start := time.Now()
		remaining, err := backend.options.Storage.TTL(ctx, backend.tokenPrefix+grant.CenterSessionID)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if remaining <= 0 {
			return ErrSessionRevoked
		}
		deadline = start.Add(min(remaining, cookie.MaxAge, backend.options.MaxAge))
	default:
		return ErrModeUnsupported
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, limit := range []time.Time{result.ExpiresAt, grant.ExpiresAt} {
		if !limit.IsZero() && limit.Before(deadline) {
			deadline = limit
		}
	}
	cookie.MaxAge = time.Until(deadline)
	if cookie.MaxAge <= 0 {
		return ErrSessionRevoked
	}
	writeSessionCookie(c.Writer, cookie, token, deadline)
	result.ExpiresAt = deadline
	return nil
}

// revokeTerminal reuses the resolved UUID grant when pruning the local index. revokeTerminal 清理本地索引时复用已解析的 UUID 授权。
func revokeTerminal(ctx context.Context, sessions SessionBackend, info *SessionInfo) error {
	if backend, ok := sessions.(*independentBackend); ok {
		return backend.revokeToken(ctx, info.Token, info)
	}
	return sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: info.Token})
}

// logoutTerminal clears this host's cookie and revokes only independent application tokens. logoutTerminal 清除本域 Cookie，仅撤销应用独有的令牌。
func (b *BrowserClient) logoutTerminal(c *gin.Context) error {
	cfg := b.shared
	// Outside the cookie path, a missing token cannot confirm that the terminal is logged out. 路径未覆盖时，缺少令牌不能说明终端已退出。
	if !browserCookiePathMatches(c.Request.URL.EscapedPath(), cfg.Cookie.Path) {
		return ErrBrowserConfig
	}

	// A shared token cannot be revoked for just one site. 共享令牌不能为单个站点独立撤销。
	if usesSharedTokens(cfg.Sessions) {
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
		ClearLoginIDCookie(c.Writer, cfg.Cookie)
		return nil
	}
	info, err := ResolveSessionCookie(c.Request, cfg.Cookie, cfg.Sessions)
	if err != nil {
		return err
	}
	if info != nil {
		if !b.ownsTerminal(info) {
			return ErrSharedSession
		}
		if err := revokeTerminal(c.Request.Context(), cfg.Sessions, info); err != nil {
			return err
		}
	}
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	ClearLoginIDCookie(c.Writer, cfg.Cookie)
	return nil
}
