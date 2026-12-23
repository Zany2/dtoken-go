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
	// LogoutScopeApplication clears the host cookie in lightweight pattern two and revokes the local terminal for full sessions. LogoutScopeApplication 在轻量模式二清除本域 Cookie，在完整会话模式撤销当前应用终端。
	LogoutScopeApplication LogoutScope = "application"
	// LogoutScopeBrowser revokes one center login and all its linked terminals. LogoutScopeBrowser 撤销一次中心登录及其全部关联终端。
	LogoutScopeBrowser LogoutScope = "browser"
	// LogoutScopeAccount revokes every login for the authenticated center subject. LogoutScopeAccount 撤销已认证中心账号的全部登录。
	LogoutScopeAccount LogoutScope = "account"
)

// ErrLogoutScopeUnsupported prevents silently widening the requested logout. ErrLogoutScopeUnsupported 表示不支持请求的退出范围，禁止自动扩大范围。
var ErrLogoutScopeUnsupported = errors.New("unsupported SSO logout scope")

// ErrLogoutTargetsChanged reports a new or renewed binding after target selection. ErrLogoutTargetsChanged 表示选定注销目标后出现新增或更新的绑定。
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

// checkLogoutTargets rejects new or renewed bindings without widening browser scope. checkLogoutTargets 拒绝新增或更新的绑定，不扩大浏览器退出范围。
func checkLogoutTargets(bindings, targets []ClientSession, link string) error {
	// Compare persisted snapshots by instant, independent of the decoder's time zone. 按实际时间比较登记快照，避免解码时区差异造成误判。
	confirmed := make(map[ClientSession]struct{}, len(targets))
	for _, target := range targets {
		target.GrantExpiresAt = target.GrantExpiresAt.UTC()
		confirmed[target] = struct{}{}
	}
	for _, binding := range bindings {
		if link != "" && binding.CenterSessionID != "" && binding.CenterSessionID != link {
			continue
		}
		binding.GrantExpiresAt = binding.GrantExpiresAt.UTC()
		if _, ok := confirmed[binding]; !ok {
			return ErrLogoutTargetsChanged
		}
	}
	return nil
}

// clearLogoutTargets revalidates the delivered snapshot on every conditional write attempt. clearLogoutTargets 每次条件写入前复核已投递快照。
func (s *Server) clearLogoutTargets(ctx context.Context, loginID, link string, targets []ClientSession) error {
	return s.updateClientSessions(ctx, loginID, func(bindings []ClientSession) ([]ClientSession, bool, error) {
		if err := checkLogoutTargets(bindings, targets, link); err != nil {
			return nil, false, err
		}
		if link == "" {
			return nil, true, nil
		}

		// Another replica may already have removed every selected binding. 其他副本可能已清理全部目标绑定。
		kept := slices.DeleteFunc(bindings, func(b ClientSession) bool { return b.CenterSessionID == link })
		return kept, len(kept) != len(bindings), nil
	})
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

// logoutRetryKey isolates incomplete logout from Ticket revocation and other applications. logoutRetryKey 将未完成退出与 Ticket 撤销及其他应用隔离。
func (s *Server) logoutRetryKey(loginID, link, clientID string) string {
	return s.browserLogoutKey(loginID, link) + ":retry:" + sessionDigest(clientID)
}

// recordLogoutRetry preserves the confirmed scope even if a delivered acknowledgement was lost. recordLogoutRetry 在回执丢失时也保留用户已确认的退出范围。
func (h *HTTPServer) recordLogoutRetry(ctx context.Context, targets []ClientSession, result *LogoutResult) {
	if result.Scope == "" || result.CenterRevoked || result.Notifications == nil {
		return
	}
	cleanup, cancel := loginCleanupContext(ctx)
	defer cancel()
	for i, target := range targets {
		if target.CenterSessionID == "" || result.Notifications.Clients[i].Attempts == 0 {
			continue
		}
		var ttl time.Duration
		if !target.GrantExpiresAt.IsZero() {
			ttl = time.Until(target.GrantExpiresAt)
			if ttl <= 0 {
				continue
			}
		}
		key := h.server.logoutRetryKey(target.LoginID, target.CenterSessionID, target.ClientID)
		if err := h.server.storage.Set(cleanup, key, string(result.Scope), ttl); err != nil {
			result.Cause = errors.Join(result.Cause, fmt.Errorf("%w: %w", ErrStorageUnavailable, err))
		}
	}
}

// finishLogout coordinates notifications and revocation after authenticating the browser. finishLogout 在确认浏览器身份后协调通知与撤销。
func (h *HTTPServer) finishLogout(c *gin.Context, session *SessionInfo, scope LogoutScope, redirect string) {
	r := c.Request
	result := LogoutResult{LoginID: session.LoginID, Scope: scope, Stage: "notifications"}
	var targets []ClientSession
	if h.options.EnableSLO && !usesSharedTokens(h.options.Sessions) {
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
			h.recordLogoutRetry(r.Context(), targets, &result)
			h.writeLogoutResult(c, result)
			return
		}
	}
	if err := h.revokeLogout(r, session, targets, &result); err != nil {
		result.Cause = err
		h.recordLogoutRetry(r.Context(), targets, &result)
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
	// UUID backends revoke one shared token per browser login. UUID 后端按浏览器登录撤销共享令牌。
	if mode := sharedTokenMode(h.options.Sessions); mode != "" {
		if !browser {
			return ErrLogoutScopeUnsupported
		}
		result.Stage = "center_logout"
		if err := h.options.Sessions.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: session.Token}); err != nil {
			return err
		}
		result.CenterRevoked = true
		if mode == DeploymentSharedStore {
			result.Stage = "credentials"
			return h.server.revokeBrowserTickets(ctx, session)
		}
		return nil
	}
	link := ""
	if browser {
		link = session.CenterSessionID
	}
	if result.Scope != "" {
		// Serialize the final check with this center's exchanges, never with network delivery. 仅在最终复查时与本中心的兑换互斥，网络投递期间不持锁。
		unlock := h.clientSessionMu.Lock(session.LoginID)
		defer unlock()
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
		if err := checkLogoutTargets(bindings, targets, link); err != nil {
			return err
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
	if h.options.EnableSLO {
		// Only unbounded custom grants lack automatic retry key expiry. 仅无期限的自定义授权需要主动清理不会过期的重试键。
		for _, target := range targets {
			if result.Scope != "" && target.CenterSessionID != "" && target.GrantExpiresAt.IsZero() {
				key := h.server.logoutRetryKey(target.LoginID, target.CenterSessionID, target.ClientID)
				if err := h.server.storage.Delete(ctx, key); err != nil {
					return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
				}
			}
		}
		err = h.server.clearLogoutTargets(ctx, session.LoginID, link, targets)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}
