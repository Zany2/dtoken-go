package sso

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// UserProfile contains only the center subject and fields selected for this application. UserProfile 仅包含中心主体和为当前应用选取的资料字段。
type UserProfile struct {
	// CenterID is independent of any local account mapping. CenterID 不受本地账号映射影响。
	CenterID string `json:"centerId"`
	// Attributes contains application-visible JSON fields. Attributes 包含应用可见的 JSON 字段。
	Attributes map[string]any `json:"attributes"`
}

// profileQuery carries a non-bearer login reference, never a session token. profileQuery 仅携带非登录凭据的会话关联标识，不传递会话令牌。
type profileQuery struct {
	// CenterID identifies the original subject. CenterID 标识原始中心主体。
	CenterID string `json:"centerId"`
	// CenterSessionID links this query to a single login. CenterSessionID 关联本次登录。
	CenterSessionID string `json:"centerSessionId"`
}

// CurrentUser fetches the current managed user's profile on demand without consuming a Ticket. CurrentUser 按需查询当前托管用户资料，不消费 Ticket。
func (b *BrowserClient) CurrentUser(c *gin.Context) (*UserProfile, error) {
	if c == nil || c.Request == nil {
		return nil, ErrInvalidRequest
	}
	info, err := b.ResolveSession(c.Request)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, ErrSessionRevoked
	}
	query := profileQuery{CenterID: info.LoginID, CenterSessionID: info.CenterSessionID}
	if g := info.Grant; g != nil {
		query.CenterID, query.CenterSessionID = g.CenterID, g.CenterSessionID
	}
	if query.CenterSessionID == "" || query.CenterSessionID == info.Token {
		return nil, ErrSharedSession
	}
	var profile UserProfile
	if err := b.app.sendMessage(c.Request.Context(), messageCurrentUser, query, &profile); err != nil {
		return nil, err
	}
	if profile.CenterID != query.CenterID {
		return nil, ErrSharedSession
	}
	return &profile, nil
}

// currentUser validates the original login and any independent application binding before loading data. currentUser 加载资料前检查原始登录和独立应用关联。
func (h *HTTPServer) currentUser(ctx context.Context, client *Client, data json.RawMessage) (*UserProfile, error) {
	var query profileQuery
	if json.Unmarshal(data, &query) != nil || query.CenterID == "" || query.CenterSessionID == "" {
		return nil, ErrInvalidRequest
	}
	if !acceptsSessionClient(h.options.Sessions, client) {
		return nil, ErrModeUnsupported
	}
	grant := &SessionGrant{ClientID: client.ClientID, CenterID: query.CenterID, CenterSessionID: query.CenterSessionID}
	if err := checkCenterGrant(ctx, h.options.Sessions, grant, client.ClientID, query.CenterID); err != nil {
		// Only a direct identity mismatch is a denial. Keep wrapped backend failures intact. 仅将直接的身份不匹配视为拒绝，保留包装后的后端故障。
		if err == ErrSharedSession {
			return nil, ErrAuthorizationDenied
		}
		return nil, err
	}
	if client.IndependentCallbackURL != "" {
		bindings, err := h.server.GetClientSessions(ctx, query.CenterID)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(bindings, func(b ClientSession) bool {
			return b.LoginID == query.CenterID && b.ClientID == client.ClientID && b.CenterSessionID == query.CenterSessionID &&
				b.LogoutCallbackURL == client.IndependentCallbackURL
		}) {
			return nil, ErrAuthorizationDenied
		}
	} else if !client.SharedCookie && !client.SharedStore {
		return nil, ErrModeUnsupported
	}
	return h.userProfile(ctx, client, query.CenterID)
}

// userProfile applies the same application policy to active lookups and trusted center pushes. userProfile 对当前用户查询和可信中心推送应用同一访问策略。
func (h *HTTPServer) userProfile(ctx context.Context, client *Client, centerID string) (*UserProfile, error) {
	if h.options.LoadUser == nil {
		return nil, configError("LoadUser", "a profile provider is required", nil)
	}
	request := AuthorizationRequest{Phase: AuthorizationInspect, ClientID: client.ClientID, LoginID: centerID}
	switch {
	case client.SharedCookie:
		request.Deployment = DeploymentSharedCookie
	case client.SharedStore:
		request.Deployment, request.Mode = DeploymentSharedStore, ModeTicket
	case client.IndependentCallbackURL != "":
		request.Deployment, request.Mode = DeploymentHTTP, ModeTicket
	}
	if _, err := h.evaluateAuthorization(ctx, request); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fields, err := h.options.LoadUser(ctx, client.ClientID, centerID)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &UserProfile{CenterID: centerID, Attributes: fields}, nil
}

// PushUser sends one profile snapshot to a registered application, even when the user is offline. PushUser 向已登记应用推送一份用户资料快照，允许用户离线。
func (h *HTTPServer) PushUser(ctx context.Context, clientID, centerID string) error {
	if centerID == "" || !utf8.ValidString(centerID) {
		return ErrUserIDEmpty
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := h.messageTarget(ctx, clientID)
	if err != nil {
		return err
	}
	profile, err := h.userProfile(ctx, client, centerID)
	if err != nil {
		return err
	}
	return h.postMessage(ctx, client, messageSyncUser, profile, nil)
}

// syncProfile preserves large numeric attributes for business storage. syncProfile 为业务存储保留大数字字段精度。
func (m ClientMessages) syncProfile(ctx context.Context, data json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var profile UserProfile
	if decoder.Decode(&profile) != nil || profile.CenterID == "" {
		return ErrInvalidRequest
	}
	return m.SyncUser(ctx, profile)
}
