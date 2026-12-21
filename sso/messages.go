package sso

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// Distinct actions bind the direction of signed messages. 独立的操作名称绑定签名消息方向。
const (
	actionToCenter     = "sso.message.center"
	actionToClient     = "sso.message.client"
	messageCurrentUser = "user.current"
	messageSyncUser    = "user.sync"
)

// MessageHandler handles JSON for an authenticated application and returns optional response data. MessageHandler 处理已认证应用的 JSON 消息，可返回响应数据。
type MessageHandler func(ctx context.Context, clientID string, data json.RawMessage) (any, error)

// ClientMessages selects the messages an application accepts from the center. ClientMessages 指定应用接收的中心消息。
type ClientMessages struct {
	// Handlers dispatches business messages by exact name. Handlers 按精确名称分派业务消息。
	Handlers map[string]MessageHandler
	// SyncUser acknowledges a profile only after the application has applied it. SyncUser 在应用完成资料更新后确认同步。
	SyncUser func(context.Context, UserProfile) error
}

// businessMessage excludes protocol operations from custom dispatch. businessMessage 排除不可由业务分派的协议操作。
func businessMessage(name string) bool {
	switch name {
	case "", MessageTicketExchange, MessageSignout, MessageLogoutCallback, messageCurrentUser, messageSyncUser:
		return false
	}
	return utf8.ValidString(name) && !hasConfigWhitespace(name)
}

// validateMessaging checks only the optional message transport. validateMessaging 仅检查可选的消息传输配置。
func validateMessaging(signed bool, replay *ReplayProtection, p ParamNames, handlers map[string]MessageHandler) error {
	if !signed || replay == nil {
		return configError("Messages", "requires signing and replay protection", ErrReplayProtectionConfig)
	}
	if err := replay.validateConfig(signed, p); err != nil {
		return configError("Messages", "requires valid replay protection and parameter names", err)
	}
	if p.Message == "" || hasConfigWhitespace(p.Message) || slices.Contains(protocolParamNames(p), p.Message) {
		return configError("Params.Message", "requires a distinct message field", ErrInvalidRequest)
	}
	for name, handler := range handlers {
		if !businessMessage(name) || handler == nil {
			return configError("Messages", "requires a business name and non-nil handler", ErrInvalidRequest)
		}
	}
	return nil
}

// receivesMessages leaves the six original routes unchanged by default. receivesMessages 默认保留原有六个路由。
func (o HTTPOptions) receivesMessages() bool {
	return len(o.Messages) > 0 || o.LoadUser != nil
}

// validateMessages checks inbound routes separately from outbound-only registration. validateMessages 分别检查接收路由和仅发送消息的登记配置。
func (o HTTPOptions) validateMessages() error {
	enabled := o.receivesMessages()
	if err := o.Endpoints.validateCenter(enabled); err != nil {
		return err
	}
	if !enabled {
		for _, client := range o.Clients {
			if client.MessageURL != "" {
				return validateMessaging(o.CheckSign, o.ReplayProtection, normalizeParamNames(o.Params), nil)
			}
		}
		return nil
	}
	if _, ok := o.Sessions.(CenterSessionResolver); o.LoadUser != nil && !ok {
		return configError("LoadUser", "requires a center session resolver", nil)
	}
	return validateMessaging(o.CheckSign, o.ReplayProtection, normalizeParamNames(o.Params), o.Messages)
}

// validateMessageTarget also protects sends to dynamically registered applications. validateMessageTarget 同时检查动态登记应用的推送目标。
func (c *Client) validateMessageTarget() error {
	if c.ClientID == "" || c.ClientID == ClientAnonymous || c.ClientID == ClientWildcard || c.SecretKey == "" {
		return configError("Client.MessageURL", "requires a named application with its own signing key", ErrInvalidClientCredentials)
	}
	target, err := url.Parse(c.MessageURL)
	if err != nil || !trustedLogoutCallback(c, c.MessageURL) {
		return configError("Client.MessageURL", "requires a trusted application URL without a query", ErrInvalidCallbackURL)
	}
	logout, _ := url.Parse(c.IndependentCallbackURL)
	if _, ok := literalRoutePath(target.EscapedPath()); !ok || logout != nil && sameURLOrigin(target, logout) && target.Path == logout.Path {
		return configError("Client.MessageURL", "requires a literal path distinct from logout notifications", ErrInvalidCallbackURL)
	}
	return nil
}

// SendMessage posts a business message to the center and optionally decodes its reply. SendMessage 向中心发送业务消息，可选解码回复。
func (c *ClientApp) SendMessage(ctx context.Context, name string, data, out any) error {
	if !businessMessage(name) {
		return ErrInvalidRequest
	}
	return c.sendMessage(ctx, name, data, out)
}

// SendMessage uses the configured application identity independently of browser login. SendMessage 使用配置的应用身份发送消息，与浏览器登录无关。
func (b *BrowserClient) SendMessage(ctx context.Context, name string, data, out any) error {
	if b == nil {
		return ErrBrowserConfig
	}
	return b.app.SendMessage(ctx, name, data, out)
}

// sendMessage always uses the center even when Ticket exchange is local. sendMessage 即使在本地兑换 Ticket 时也向中心发消息。
func (c *ClientApp) sendMessage(ctx context.Context, name string, data, out any) error {
	if c == nil {
		return ErrServerNotInitialized
	}
	cfg := c.config
	if err := validateMessaging(cfg.CheckSign, cfg.ReplayProtection, cfg.Params, nil); err != nil {
		return err
	}
	if cfg.ClientID == "" || cfg.ClientID == ClientAnonymous || cfg.ClientID == ClientWildcard {
		return ErrInvalidClientCredentials
	}
	if err := cfg.Endpoints.validateCenter(true); err != nil {
		return err
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	p := cfg.Params
	values := url.Values{p.Client: {cfg.ClientID}, p.Name: {name}, p.Message: {string(raw)}}
	if cfg.ClientSecret != "" {
		values.Set(p.ClientSecret, cfg.ClientSecret)
	}
	return c.postForm(ctx, cfg.Endpoints.Message, actionToCenter, values, out)
}

// SendMessage posts to the registered application endpoint and optionally decodes its reply. SendMessage 向登记的应用端点发送消息，可选解码回复。
func (h *HTTPServer) SendMessage(ctx context.Context, clientID, name string, data, out any) error {
	if !businessMessage(name) {
		return ErrInvalidRequest
	}
	if ctx == nil {
		ctx = context.Background()
	}
	client, err := h.messageTarget(ctx, clientID)
	if err != nil {
		return err
	}
	return h.postMessage(ctx, client, name, data, out)
}

// messageTarget resolves the application before loading or sending any business data. messageTarget 在加载或发送业务数据前确认目标应用。
func (h *HTTPServer) messageTarget(ctx context.Context, clientID string) (*Client, error) {
	if err := h.initializationError(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	o := h.options
	if err := validateMessaging(o.CheckSign, o.ReplayProtection, o.Params, nil); err != nil {
		return nil, err
	}
	client, err := h.server.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if client.ClientID != clientID {
		return nil, ErrClientMismatch
	}
	if err := client.validateMessageTarget(); err != nil {
		return nil, err
	}
	return client, nil
}

// postMessage signs for the resolved application without forwarding its client secret. postMessage 使用目标应用密钥签名，不转发客户端凭据。
func (h *HTTPServer) postMessage(ctx context.Context, client *Client, name string, data, out any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	o, p := h.options, h.options.Params
	values := url.Values{p.Client: {client.ClientID}, p.Name: {name}, p.Message: {string(raw)}}
	values = o.ReplayProtection.stamp(values, p, actionToClient)
	values = NewSignerWithParams(client.SecretKey, p).AttachSign(values)
	return postSignedForm(ctx, client.MessageURL, actionToClient, values, o.MessageHTTPClient, DefaultClientMaxResponseBytes, out)
}

// messageForm accepts only a single POST form with one JSON payload. messageForm 仅接受携带单份 JSON 数据的 POST 表单。
func messageForm(r *http.Request, limits RequestLimits, p ParamNames) (url.Values, error) {
	if r.Method != http.MethodPost {
		return nil, ErrMethodNotAllowed
	}
	if r.URL == nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		return nil, ErrInvalidRequest
	}
	if err := parseRequestForm(r, limits); err != nil {
		return nil, err
	}
	v := r.PostForm
	if validateScalarParameters(v, p) != nil || len(v[p.Message]) != 1 || !json.Valid([]byte(v.Get(p.Message))) {
		return nil, ErrInvalidRequest
	}
	if id := v.Get(p.Client); id == "" || id == ClientAnonymous || id == ClientWildcard {
		return nil, ErrInvalidClientCredentials
	}
	return v, r.Context().Err()
}

// handleMessage keeps center diagnostics out of public responses. handleMessage 将中心诊断信息与公开响应分离。
func (h *HTTPServer) handleMessage(c *gin.Context) {
	if err := h.initializationError(); err != nil {
		h.writeHTTPError(c, http.StatusInternalServerError, err)
		return
	}
	data, err := h.receiveMessage(c.Request)
	// A handler may finish successfully after the request was canceled. 处理器可能在请求取消后才返回成功。
	if err == nil {
		err = c.Request.Context().Err()
	}
	if err != nil {
		response := messageErrorResponse(err)
		h.observeHTTPError(c.Request, response.Code, err)
		writeJSON(c, response.Code, response)
		return
	}
	h.writeHTTPResponse(c, http.StatusOK, OKResponse(data))
}

// receiveMessage authenticates against the current registration before dispatch. receiveMessage 在分派前使用当前登记信息认证。
func (h *HTTPServer) receiveMessage(r *http.Request) (any, error) {
	ctx, p := r.Context(), h.options.Params
	v, err := messageForm(r, h.options.RequestLimits, p)
	if err != nil {
		return nil, err
	}
	client, err := h.server.getClient(ctx, v.Get(p.Client))
	if err != nil {
		return nil, err
	}
	if client.ClientID != v.Get(p.Client) || !clientSecretMatches(client.ClientSecret, v.Get(p.ClientSecret)) {
		return nil, ErrInvalidClientCredentials
	}
	if !verifyProtocolSignature(v, p, client.SecretKey, client.VerificationKey) {
		return nil, ErrInvalidSign
	}
	if err := h.options.ReplayProtection.claim(ctx, v, p, actionToCenter); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, data := v.Get(p.Name), json.RawMessage(v.Get(p.Message))
	if name == messageCurrentUser && h.options.LoadUser != nil {
		return h.currentUser(ctx, client, data)
	}
	handler := h.options.Messages[name]
	if handler == nil {
		return nil, ErrInvalidRequest
	}
	return handler(ctx, client.ClientID, data)
}

// MessageHandler creates a Gin POST receiver with a snapshot of the application's handlers. MessageHandler 使用应用处理器快照创建 Gin POST 接收器。
func (c *ClientApp) MessageHandler(options ClientMessages) (gin.HandlerFunc, error) {
	if c == nil {
		return nil, ErrServerNotInitialized
	}
	cfg := c.config
	if cfg.ClientID == "" || cfg.ClientID == ClientAnonymous || cfg.ClientID == ClientWildcard || cfg.SecretKey == "" {
		return nil, ErrInvalidClientCredentials
	}
	if len(options.Handlers) == 0 && options.SyncUser == nil {
		return nil, configError("ClientMessages", "requires at least one receiver", nil)
	}
	if err := validateMessaging(cfg.CheckSign, cfg.ReplayProtection, cfg.Params, options.Handlers); err != nil {
		return nil, err
	}
	options.Handlers = maps.Clone(options.Handlers)
	return func(g *gin.Context) {
		data, err := options.receive(g.Request, cfg)
		if err == nil {
			err = g.Request.Context().Err()
		}
		if err != nil {
			response := messageErrorResponse(err)
			writeJSON(g, response.Code, response)
			return
		}
		writeJSON(g, http.StatusOK, OKResponse(data))
	}, nil
}

// receive verifies the application and direction before invoking a receiver. receive 调用处理器前校验应用及消息方向。
func (m ClientMessages) receive(r *http.Request, cfg ClientConfig) (any, error) {
	ctx, p := r.Context(), cfg.Params
	v, err := messageForm(r, cfg.RequestLimits, p)
	if err != nil {
		return nil, err
	}
	if v.Get(p.Client) != cfg.ClientID {
		return nil, ErrClientMismatch
	}
	if !verifyProtocolSignature(v, p, cfg.SecretKey, cfg.VerificationKey) {
		return nil, ErrInvalidSign
	}
	if err := cfg.ReplayProtection.claim(ctx, v, p, actionToClient); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, data := v.Get(p.Name), json.RawMessage(v.Get(p.Message))
	if name == messageSyncUser && m.SyncUser != nil {
		return nil, m.syncProfile(ctx, data)
	}
	handler := m.Handlers[name]
	if handler == nil {
		return nil, ErrInvalidRequest
	}
	return handler(ctx, cfg.ClientID, data)
}
