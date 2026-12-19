package sso

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
)

// LogoutScope selects the terminals affected by an explicit logout. LogoutScope 选择显式注销影响的终端范围。
type LogoutScope string

const (
	// LogoutScopeApplication revokes only the current application terminal. LogoutScopeApplication 仅撤销当前应用终端。
	LogoutScopeApplication LogoutScope = "application"
	// LogoutScopeBrowser revokes one center login and all its linked terminals. LogoutScopeBrowser 撤销一次中心登录及其全部关联终端。
	LogoutScopeBrowser LogoutScope = "browser"
	// LogoutScopeAccount revokes every login for the authenticated center subject. LogoutScopeAccount 撤销已认证中心账号的全部登录。
	LogoutScopeAccount LogoutScope = "account"
)

// ErrLogoutScopeUnsupported prevents silently widening the requested logout. ErrLogoutScopeUnsupported 表示不支持请求的退出范围，禁止自动扩大范围。
var ErrLogoutScopeUnsupported = errors.New("unsupported SSO logout scope")

// ErrLogoutTargetsChanged requires a fresh confirmation after new bindings appear during delivery. ErrLogoutTargetsChanged 表示投递期间出现新绑定，须重新确认。
var ErrLogoutTargetsChanged = errors.New("SSO logout targets changed during delivery")

// browserTargets rejects ambiguous account-only bindings before any delivery. browserTargets 在投递前拒绝无法定位浏览器的账号级绑定。
func (h *HTTPServer) browserTargets(ctx context.Context, session *SessionInfo) ([]ClientSession, error) {
	bindings, err := h.server.GetClientSessions(ctx, session.LoginID)
	if err != nil {
		return nil, err
	}
	var targets []ClientSession
	for _, binding := range bindings {
		if binding.CenterSessionID == "" || binding.LoginID != session.LoginID {
			return nil, ErrLogoutScopeUnsupported
		}
		if binding.CenterSessionID != session.CenterSessionID {
			continue
		}
		if !binding.BrowserLogout {
			return nil, ErrLogoutScopeUnsupported
		}
		registered, err := h.server.getClient(ctx, binding.ClientID)
		if err != nil {
			return nil, err
		}
		if !registered.BrowserLogout || registered.IndependentCallbackURL == "" || !h.server.isValidLogoutCallbackURL(registered, binding.LogoutCallbackURL) {
			return nil, ErrLogoutScopeUnsupported
		}
		targets = append(targets, binding)
	}
	return targets, nil
}

// clearBrowserSessions keeps other logins and unrelated applications registered. clearBrowserSessions 保留其他中心登录和无关应用的登记。
func (s *Server) clearBrowserSessions(ctx context.Context, loginID, link string) error {
	s.clientSessionMu.Lock()
	defer s.clientSessionMu.Unlock()
	bindings, err := s.GetClientSessions(ctx, loginID)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(bindings, func(b ClientSession) bool { return b.CenterSessionID == link })
	if len(kept) == len(bindings) {
		return nil
	}
	if len(kept) == 0 {
		return s.deleteClientSessionIndex(ctx, loginID)
	}
	return s.writeClientSessions(ctx, loginID, kept)
}

// browserLogoutKey isolates protocol invalidation from the account generation. browserLogoutKey 将浏览器凭证撤销与账号版本隔离。
func (s *Server) browserLogoutKey(loginID, link string) string {
	return s.keyPrefix + s.authType + "sso:browser-logout:v1:" + sessionDigest(loginID) + ":" + sessionDigest(link)
}

// revokeBrowserTickets covers the remaining redemption window of all managed Tickets. revokeBrowserTickets 覆盖托管 Ticket 剩余的兑换窗口。
func (s *Server) revokeBrowserTickets(ctx context.Context, session *SessionInfo) error {
	ttl := max(s.ticketExpiration, time.Until(session.deadline()))
	if err := s.storage.Set(ctx, s.browserLogoutKey(session.LoginID, session.CenterSessionID), "1", ttl); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return nil
}

// checkTicketLogout validates both account and individual center login revocations. checkTicketLogout 同时检查账号和单次中心登录撤销。
func (s *Server) checkTicketLogout(ctx context.Context, ticket *Ticket) error {
	if err := s.checkLogoutVersion(ctx, ticket.LoginID, ticket.LogoutVersion, ErrInvalidTicket); err != nil {
		return err
	}
	g := ticket.Grant
	if g == nil {
		return nil
	}
	if g.CenterID != ticket.LoginID || g.ClientID != ticket.ClientID || g.CenterSessionID == "" || !g.ExpiresAt.IsZero() && !time.Now().Before(g.ExpiresAt) {
		return ErrInvalidTicket
	}
	marker, err := s.storage.Get(ctx, s.browserLogoutKey(ticket.LoginID, g.CenterSessionID))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if marker != nil {
		return ErrInvalidTicket
	}
	return nil
}

// finishLogout coordinates notifications and revocation after authenticating the browser. finishLogout 在确认浏览器身份后协调通知与撤销。
func (h *HTTPServer) finishLogout(c *gin.Context, session *SessionInfo, scope LogoutScope, redirect string) {
	r := c.Request
	result := LogoutResult{LoginID: session.LoginID, Scope: scope, Stage: "notifications"}
	var targets []ClientSession
	if h.options.EnableSLO {
		var err error
		if scope == LogoutScopeBrowser {
			targets, err = h.browserTargets(r.Context(), session)
		} else {
			targets, err = h.server.GetClientSessions(r.Context(), session.LoginID)
		}
		if err != nil {
			if scope != "" {
				result.Stage = "validation"
			}
			result.Cause = err
			h.writeLogoutResult(c, result)
			return
		}

		result.Notifications, err = h.notifyBindings(r, targets, scope)
		// Explicit scopes require acknowledgement. Keep the previous best-effort policy on the legacy endpoint. 显式范围须收到确认，原入口保留既有尽力策略。
		if err != nil && (scope != "" || !h.options.LogoutCallbackBestEffort || r.Context().Err() != nil) {
			result.Cause = err
			h.writeLogoutResult(c, result)
			return
		}
	}
	if err := h.revokeLogout(r, session, targets, &result); err != nil {
		result.Cause = err
		h.writeLogoutResult(c, result)
		return
	}
	ClearLoginIDCookie(c.Writer, h.options.Cookie)
	result.Result, result.Stage = ResultOK, "complete"
	if redirect != "" {
		h.observeLogoutResult(r, result)
		c.Redirect(http.StatusSeeOther, redirect)
		return
	}
	h.writeLogoutResult(c, result)
}

// revokeLogout rechecks the delivery snapshot before retiring the selected sessions. revokeLogout 在撤销选定会话前复查通知快照。
func (h *HTTPServer) revokeLogout(r *http.Request, session *SessionInfo, targets []ClientSession, result *LogoutResult) error {
	ctx := r.Context()
	if err := ctx.Err(); err != nil {
		return err
	}
	browser := result.Scope == LogoutScopeBrowser
	if result.Scope != "" {
		// Serialize the final check with this center's exchanges, never with network delivery. 仅在最终复查时与本中心的兑换互斥，网络投递期间不持锁。
		h.clientSessionMu.Lock()
		defer h.clientSessionMu.Unlock()
		result.Stage = "validation"
		current, err := h.centerSession(r)
		if err != nil {
			return err
		}
		if current == nil || current.LoginID != session.LoginID || current.CenterSessionID != session.CenterSessionID || current.Token != session.Token {
			return ErrClientMismatch
		}
		bindings, err := h.server.GetClientSessions(ctx, session.LoginID)
		if err != nil {
			return err
		}
		// Compare persisted snapshots by instant, independent of the decoder's time zone. 按实际时间比较登记快照，避免解码时区差异造成误判。
		confirmed := make(map[ClientSession]struct{}, len(targets))
		for _, target := range targets {
			target.GrantExpiresAt = target.GrantExpiresAt.UTC()
			confirmed[target] = struct{}{}
		}
		for _, binding := range bindings {
			if browser && binding.CenterSessionID != "" && binding.CenterSessionID != session.CenterSessionID {
				continue
			}
			binding.GrantExpiresAt = binding.GrantExpiresAt.UTC()
			if _, ok := confirmed[binding]; !ok {
				return ErrLogoutTargetsChanged
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	result.Stage = "center_logout"
	if browser {
		if err := h.options.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: session.Token}); err != nil {
			return err
		}
	} else if h.options.CenterLogout != nil {
		if err := h.options.CenterLogout(r, session.LoginID); err != nil {
			return err
		}
	}
	result.CenterRevoked = browser || h.options.CenterLogout != nil
	if err := ctx.Err(); err != nil {
		return err
	}

	result.Stage = "credentials"
	var err error
	if browser {
		err = h.server.revokeBrowserTickets(ctx, session)
	} else {
		err = h.server.RevokeLoginCredentials(ctx, session.LoginID)
	}
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}

	result.Stage = "cleanup"
	if browser {
		err = h.server.clearBrowserSessions(ctx, session.LoginID, session.CenterSessionID)
	} else if h.options.EnableSLO {
		err = h.server.ClearClientSessions(ctx, session.LoginID)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}
