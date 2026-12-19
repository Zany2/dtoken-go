package sso

import (
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
)

// httpExchangeResult carries non-bearer links only on the independent exchange endpoint. httpExchangeResult 仅在独立兑换端点传输非登录凭据的关联信息。
type httpExchangeResult struct {
	TicketExchangeResult
	// ClientID binds the response to the requesting application. ClientID 将响应绑定到请求应用。
	ClientID string `json:"clientId,omitempty"`
	// CenterSessionID identifies a single center login. CenterSessionID 标识一次中心登录。
	CenterSessionID string `json:"centerSessionId,omitempty"`
	// GrantExpiresAt distinguishes an explicit zero deadline from missing metadata. GrantExpiresAt 区分显式零期限与元数据缺失。
	GrantExpiresAt *time.Time `json:"grantExpiresAt,omitempty"`
}

// validateTerminalAuthorization checks managed Ticket requests before login and before issuance. validateTerminalAuthorization 在登录前和签发前校验托管 Ticket 请求。
func (h *HTTPServer) validateTerminalAuthorization(client *Client, values url.Values) error {
	p := h.options.Params
	if client.IndependentCallbackURL == "" {
		return validateStoreAuthorization(values, p)
	}
	if _, ok := h.options.Sessions.(CenterSessionResolver); !ok || !h.options.CheckSign || !h.options.EnableSLO || client.SharedStore || client.SharedCookie {
		return ErrSSOConfig
	}
	if values.Get(p.Deployment) != string(DeploymentHTTP) || Mode(values.Get(p.Mode)) != ModeTicket {
		return ErrModeUnsupported
	}
	if !validBrowserStateID(values.Get(p.Back)) {
		return ErrInvalidRequest
	}
	if !h.server.isValidLogoutCallbackURL(client, values.Get(p.Callback)) {
		return ErrInvalidCallbackURL
	}
	return nil
}

// LogoutCallbackHandler acknowledges a signed HTTP logout only after persisting the exact login revocation. LogoutCallbackHandler 持久化指定登录关联的撤销状态后才确认签名注销通知。
func (b *BrowserClient) LogoutCallbackHandler() gin.HandlerFunc {
	if b == nil || b.shared == nil || b.shared.Deployment != DeploymentHTTP {
		return func(c *gin.Context) { browserWriteError(c, ErrBrowserConfig) }
	}
	p := b.app.config.Params
	return b.app.LogoutCallbackHandler(func(r *http.Request, callback LogoutCallback) error {
		values := callback.Values
		scope := LogoutScope(values.Get(p.LogoutScope))
		if scope != LogoutScopeAccount && scope != LogoutScopeBrowser {
			return ErrLogoutScopeUnsupported
		}
		expires, err := time.Parse(time.RFC3339Nano, values.Get(p.GrantExpiresAt))
		if err != nil || values.Get(p.Action) != ActionLogoutCallback || values.Get(p.SessionID) == "" {
			return ErrInvalidRequest
		}
		return b.shared.Sessions.(GrantRevoker).RevokeGrant(r.Context(), SessionGrant{
			Independent: true, CenterID: callback.LoginID, ClientID: callback.ClientID,
			CenterSessionID: values.Get(p.SessionID), ExpiresAt: expires,
		})
	})
}
