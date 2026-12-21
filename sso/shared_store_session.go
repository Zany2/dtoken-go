package sso

import (
	"context"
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

// checkCenterGrant verifies the original center login and only shortens its authorization deadline. checkCenterGrant 核实原中心登录，仅允许缩短授权期限。
func checkCenterGrant(ctx context.Context, centers CenterSessionResolver, grant *SessionGrant, clientID, loginID string) error {
	if centers == nil || grant == nil || grant.ClientID != clientID || grant.CenterID != loginID || grant.CenterSessionID == "" || loginID == "" {
		return ErrInvalidTicket
	}
	center, err := centers.ResolveCenterSession(ctx, grant.CenterSessionID)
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

// ResolveLoginID returns the current subject or an empty string without redirecting. Lightweight pattern two reads only the application mapping. ResolveLoginID 返回当前登录 ID 或空字符串，不触发跳转，轻量模式二仅读取本应用映射。
func (b *BrowserClient) ResolveLoginID(r *http.Request) (string, error) {
	if b == nil || b.shared == nil || r == nil {
		return "", ErrBrowserConfig
	}
	backend, ok := b.shared.Sessions.(*uuidSessionBackend)
	if !ok || backend.clientID == "" {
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

	// Lightweight application tokens are revoked through the browser index. 轻量应用令牌通过浏览器索引统一撤销。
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

// ownsTerminal keeps center tokens and other applications outside local logout. ownsTerminal 排除中心令牌和其他应用终端，限制本地退出范围。
func (b *BrowserClient) ownsTerminal(info *SessionInfo) bool {
	if info == nil || info.Grant == nil || info.Grant.ClientID != b.app.config.ClientID || info.Grant.CenterID == "" || info.Grant.CenterSessionID == "" {
		return false
	}
	if b.shared.Deployment == DeploymentHTTP {
		return info.Grant.Independent
	}
	return !info.Grant.Independent && info.Grant.CenterID == info.LoginID
}

// establishTerminal creates one application session after exchange and retires only the previous local terminal. establishTerminal 在兑换后创建应用会话，仅替换本应用旧终端。
func (b *BrowserClient) establishTerminal(c *gin.Context, result *BrowserLoginResult) error {
	ctx := c.Request.Context()
	cfg := b.shared
	cookie := cfg.Cookie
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
	if err == ErrSessionRevoked {
		return err
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !b.ownsTerminal(local) || local.LoginID != id || local.Grant.CenterSessionID != grant.CenterSessionID ||
		local.Grant.CenterID != grant.CenterID || !local.Grant.ExpiresAt.Equal(grant.ExpiresAt) ||
		local.Token == "" || !utf8.ValidString(local.Token) || local.ExpiresAt.IsZero() || local.ExpiresAt.After(deadline) {
		return ErrSharedSession
	}

	// Recheck after creation so a concurrent center logout cannot publish a stale cookie. 创建后复查中心登录，避免并发退出后写入失效 Cookie。
	if cfg.Deployment == DeploymentHTTP {
		current, err := cfg.Sessions.Resolve(ctx, local.Token)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if current == nil {
			return ErrSessionRevoked
		}
		if !b.ownsTerminal(current) || current.LoginID != id || current.Grant.CenterID != grant.CenterID || current.Grant.CenterSessionID != grant.CenterSessionID {
			return ErrSharedSession
		}
	} else if err := checkCenterGrant(ctx, b.app.centers, grant, clientID, id); err != nil {
		return err
	}
	deadline = local.deadline()
	if !grant.ExpiresAt.IsZero() && grant.ExpiresAt.Before(deadline) {
		deadline = grant.ExpiresAt
	}
	if !time.Now().Before(deadline) {
		return ErrSessionRevoked
	}

	if previous != nil && previous.Token != local.Token {
		if err := cfg.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: previous.Token}); err != nil {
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
	if usesSharedTokens(cfg.Sessions) {
		writeSessionCookie(c.Writer, cookie, local.Token, deadline)
	} else {
		setLoginCookieUntil(c.Writer, cookie, local.Token, deadline)
	}
	result.Identity.LoginID = id
	result.ExpiresAt = deadline
	return nil
}

// logoutTerminal revokes only this application's terminal. logoutTerminal 仅撤销本应用终端。
func (b *BrowserClient) logoutTerminal(c *gin.Context) error {
	cfg := b.shared
	// Outside the cookie path, a missing token cannot confirm that the terminal is logged out. 路径未覆盖时，缺少令牌不能说明终端已退出。
	if !browserCookiePathMatches(c.Request.URL.EscapedPath(), cfg.Cookie.Path) {
		return ErrBrowserConfig
	}

	info, err := ResolveSessionCookie(c.Request, cfg.Cookie, cfg.Sessions)
	if err != nil {
		return err
	}
	if info != nil {
		if !b.ownsTerminal(info) {
			return ErrSharedSession
		}
		if err := cfg.Sessions.Revoke(c.Request.Context(), SessionRevoke{Scope: RevokeSessionToken, Token: info.Token}); err != nil {
			return err
		}
	}
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	ClearLoginIDCookie(c.Writer, cfg.Cookie)
	return nil
}
