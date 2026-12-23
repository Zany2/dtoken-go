// @Author daixk 2026/05/28
package sso

import "strings"

const (
	// MessageTicketExchange stores ticket-exchange message type. MessageTicketExchange 存储 Ticket 交换消息类型。
	MessageTicketExchange = "ticket.exchange"
	// MessageSignout stores server-side signout message type. MessageSignout 存储服务端单点注销消息类型。
	MessageSignout = "session.signout"
	// MessageLogoutCallback stores client logout callback message type. MessageLogoutCallback 存储客户端注销回调消息类型。
	MessageLogoutCallback = "session.logout_callback"
)

const (
	// ResultOK stores the conventional success value. ResultOK 存储约定成功值。
	ResultOK = "ok"
	// ClientWildcard allows a trusted caller to target all clients. ClientWildcard 允许可信调用方匹配全部客户端。
	ClientWildcard = "*"
	// ClientAnonymous stores anonymous client id. ClientAnonymous 存储匿名客户端标识。
	ClientAnonymous = "anonymous"
)

// Endpoints stores DToken-Go SSO HTTP paths. Endpoints 存储 DToken-Go SSO HTTP 路径。
type Endpoints struct {
	// Authorize stores login-center authorization path. Authorize 存储登录中心授权路径。
	Authorize string
	// Token stores ticket/code exchange path. Token 存储 Ticket/授权码交换路径。
	Token string
	// Introspect stores credential introspection path. Introspect 存储凭证检查路径。
	Introspect string
	// UserInfo stores user info path. UserInfo 存储用户信息路径。
	UserInfo string
	// Revoke stores credential revoke path. Revoke 存储凭证撤销路径。
	Revoke string
	// Logout stores center logout path. Logout 存储中心注销路径。
	Logout string
	// Message stores message receiving path. Message 存储消息接收路径。
	Message string
	// ClientLogin stores client login entry path. ClientLogin 存储子应用登录入口路径。
	ClientLogin string
	// ClientCallback stores client callback path. ClientCallback 存储子应用回调路径。
	ClientCallback string
	// ClientLogout stores client logout path. ClientLogout 存储子应用注销路径。
	ClientLogout string
	// ClientMessage stores client message receiving path. ClientMessage 存储子应用消息接收路径。
	ClientMessage string
}

// DefaultEndpoints returns default DToken-Go SSO HTTP paths. DefaultEndpoints 返回默认 DToken-Go SSO HTTP 路径。
func DefaultEndpoints() Endpoints {
	return Endpoints{
		Authorize:      "/sso/authorize",
		Token:          "/sso/token",
		Introspect:     "/sso/introspect",
		UserInfo:       "/sso/userinfo",
		Revoke:         "/sso/revoke",
		Logout:         "/sso/logout",
		Message:        "/sso/messages",
		ClientLogin:    "/sso/login",
		ClientCallback: "/sso/callback",
		ClientLogout:   "/sso/logout",
		ClientMessage:  "/sso/messages",
	}
}

// AddPrefix returns a copy with prefix prepended to every path. AddPrefix 返回给全部路径追加前缀后的副本。
func (e Endpoints) AddPrefix(prefix string) Endpoints {
	e.Authorize = joinPath(prefix, e.Authorize)
	e.Token = joinPath(prefix, e.Token)
	e.Introspect = joinPath(prefix, e.Introspect)
	e.UserInfo = joinPath(prefix, e.UserInfo)
	e.Revoke = joinPath(prefix, e.Revoke)
	e.Logout = joinPath(prefix, e.Logout)
	e.Message = joinPath(prefix, e.Message)
	e.ClientLogin = joinPath(prefix, e.ClientLogin)
	e.ClientCallback = joinPath(prefix, e.ClientCallback)
	e.ClientLogout = joinPath(prefix, e.ClientLogout)
	e.ClientMessage = joinPath(prefix, e.ClientMessage)
	return e
}

// ReplacePrefix returns a copy with the /sso prefix replaced. ReplacePrefix 返回替换 /sso 前缀后的副本。
func (e Endpoints) ReplacePrefix(prefix string) Endpoints {
	e.Authorize = replacePathPrefix(e.Authorize, prefix)
	e.Token = replacePathPrefix(e.Token, prefix)
	e.Introspect = replacePathPrefix(e.Introspect, prefix)
	e.UserInfo = replacePathPrefix(e.UserInfo, prefix)
	e.Revoke = replacePathPrefix(e.Revoke, prefix)
	e.Logout = replacePathPrefix(e.Logout, prefix)
	e.Message = replacePathPrefix(e.Message, prefix)
	e.ClientLogin = replacePathPrefix(e.ClientLogin, prefix)
	e.ClientCallback = replacePathPrefix(e.ClientCallback, prefix)
	e.ClientLogout = replacePathPrefix(e.ClientLogout, prefix)
	e.ClientMessage = replacePathPrefix(e.ClientMessage, prefix)
	return e
}

// ParamNames stores conventional SSO parameter names. ParamNames 存储 SSO 约定参数名。
type ParamNames struct {
	// Message carries JSON data only on message routes. Message 仅在消息路由中承载 JSON 数据。
	Message string
	// LogoutScope identifies the signed logout scope separately from authorization scopes. LogoutScope 指定独立于授权范围的签名注销范围参数。
	LogoutScope string
	// GrantExpiresAt names the absolute deadline in independent logout notifications. GrantExpiresAt 指定独立注销通知中的授权截止时间参数。
	GrantExpiresAt string
	// Deployment selects a managed authorization flow. Deployment 选择托管授权流程。
	Deployment string
	// SharedCookieMiss signals automatic login without a usable shared session. SharedCookieMiss 标识应用缺少有效共享会话时发起的自动登录。
	SharedCookieMiss string
	// CodeChallenge names the PKCE challenge parameter. CodeChallenge 指定 PKCE 挑战参数名。
	CodeChallenge string
	// CodeChallengeMethod names the PKCE method parameter. CodeChallengeMethod 指定 PKCE 算法参数名。
	CodeChallengeMethod string
	// CodeVerifier names the PKCE exchange proof parameter. CodeVerifier 指定 PKCE 兑换证明参数名。
	CodeVerifier string
	// Redirect stores callback parameter name. Redirect 存储回调地址参数名。
	Redirect string
	// Ticket stores ticket parameter name. Ticket 存储 Ticket 参数名。
	Ticket string
	// Code stores OAuth2 authorization code parameter name. Code 存储 OAuth2 授权码参数名。
	Code string
	// SessionID stores remote session id parameter name. SessionID 存储远程会话 ID 参数名。
	SessionID string
	// Back stores back-url parameter name. Back 存储返回地址参数名。
	Back string
	// Mode stores mode parameter name. Mode 存储模式参数名。
	Mode string
	// Scope stores requested scope parameter name. Scope 存储请求授权范围参数名。
	Scope string
	// LoginID stores login id parameter name. LoginID 存储登录 ID 参数名。
	LoginID string
	// Client stores client id parameter name. Client 存储客户端 ID 参数名。
	Client string
	// TokenName stores token name parameter name. TokenName 存储 Token 名称参数名。
	TokenName string
	// TokenValue stores token value parameter name. TokenValue 存储 Token 值参数名。
	TokenValue string
	// DeviceID stores device id parameter name. DeviceID 存储设备 ID 参数名。
	DeviceID string
	// ClientSecret stores client secret parameter name. ClientSecret 存储客户端密钥参数名。
	ClientSecret string
	// Callback stores logout callback parameter name. Callback 存储注销回调参数名。
	Callback string
	// AutoLogout stores auto logout marker parameter name. AutoLogout 存储自动注销标记参数名。
	AutoLogout string
	// Name stores username parameter name. Name 存储用户名参数名。
	Name string
	// Password stores password parameter name. Password 存储密码参数名。
	Password string
	// Timestamp stores timestamp parameter name. Timestamp 存储时间戳参数名。
	Timestamp string
	// Nonce stores nonce parameter name. Nonce 存储随机值参数名。
	Nonce string
	// Action stores the signed protocol operation parameter name. Action 存储签名协议操作的参数名。
	Action string
	// Sign stores sign parameter name. Sign 存储签名参数名。
	Sign string
	// RemainSessionTimeout stores session ttl parameter name. RemainSessionTimeout 存储会话剩余有效期参数名。
	RemainSessionTimeout string
	// RemainTokenTimeout stores token ttl parameter name. RemainTokenTimeout 存储 Token 剩余有效期参数名。
	RemainTokenTimeout string
	// SingleDeviceIDLogout stores single device logout marker. SingleDeviceIDLogout 存储单设备注销标记。
	SingleDeviceIDLogout string
}

// DefaultParamNames returns default SSO parameter names. DefaultParamNames 返回默认 SSO 参数名。
func DefaultParamNames() ParamNames {
	return ParamNames{
		Message:              "message",
		LogoutScope:          "logoutScope",
		GrantExpiresAt:       "grantExpiresAt",
		Deployment:           "deployment",
		SharedCookieMiss:     "sharedCookieMiss",
		CodeChallenge:        "code_challenge",
		CodeChallengeMethod:  "code_challenge_method",
		CodeVerifier:         "code_verifier",
		Redirect:             "redirect",
		Ticket:               "ticket",
		Code:                 "code",
		SessionID:            "sessionId",
		Back:                 "back",
		Mode:                 "mode",
		Scope:                "scope",
		LoginID:              "loginId",
		Client:               "client",
		TokenName:            "tokenName",
		TokenValue:           "tokenValue",
		DeviceID:             "deviceId",
		ClientSecret:         "clientSecret",
		Callback:             "callback",
		AutoLogout:           "autoLogout",
		Name:                 "name",
		Password:             "pwd",
		Timestamp:            "timestamp",
		Nonce:                "nonce",
		Action:               "action",
		Sign:                 "sign",
		RemainSessionTimeout: "remainSessionTimeout",
		RemainTokenTimeout:   "remainTokenTimeout",
		SingleDeviceIDLogout: "singleDeviceIdLogout",
	}
}

// TicketExchangeResult stores a client-facing ticket exchange result. TicketExchangeResult 存储面向客户端的 Ticket 交换结果。
type TicketExchangeResult struct {
	// Grant holds the verified center link outside ordinary JSON responses. Grant 保存核实后的中心关联，不进入普通 JSON 响应。
	Grant *SessionGrant `json:"-"`
	// LoginID stores the subject id. LoginID 存储登录主体 ID。
	LoginID string `json:"loginId"`
	// TokenValue stores optional center token. TokenValue 存储可选中心 Token。
	TokenValue string `json:"tokenValue,omitempty"`
	// DeviceID stores login device id. DeviceID 存储登录设备 ID。
	DeviceID string `json:"deviceId,omitempty"`
	// RemainTokenTimeout stores center token TTL seconds; zero is unspecified and -1 means no expiry. RemainTokenTimeout 存储中心 Token 剩余秒数；零表示未指定，-1 表示永不过期。
	RemainTokenTimeout int64 `json:"remainTokenTimeout,omitempty"`
	// RemainSessionTimeout stores center session TTL seconds; zero is unspecified and -1 means no expiry. RemainSessionTimeout 存储中心会话剩余秒数；零表示未指定，-1 表示永不过期。
	RemainSessionTimeout int64 `json:"remainSessionTimeout,omitempty"`
	// CenterID stores center-side subject id. CenterID 存储认证中心主体 ID。
	CenterID string `json:"centerId,omitempty"`
	// Scopes stores granted scopes. Scopes 存储授权范围。
	Scopes []string `json:"scopes,omitempty"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`
}

// CredentialInfo stores a normalized SSO credential inspection result. CredentialInfo 存储标准化 SSO 凭证检查结果。
type CredentialInfo struct {
	// Active stores whether credential is valid. Active 存储凭证是否有效。
	Active bool `json:"active"`
	// Mode stores SSO mode. Mode 存储 SSO 模式。
	Mode Mode `json:"mode,omitempty"`
	// LoginID stores subject id. LoginID 存储登录主体 ID。
	LoginID string `json:"loginId,omitempty"`
	// ClientID stores client id. ClientID 存储客户端 ID。
	ClientID string `json:"clientId,omitempty"`
	// Scopes stores granted scopes. Scopes 存储授权范围。
	Scopes []string `json:"scopes,omitempty"`
	// ExpiresIn stores ttl seconds. ExpiresIn 存储有效秒数。
	ExpiresIn int64 `json:"expiresIn,omitempty"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`
}

// Response is the conventional SSO transport response. Response 是 SSO 传输层约定响应。
type Response struct {
	// Code stores business status code. Code 存储业务状态码。
	Code int `json:"code"`
	// Message stores status message. Message 存储状态消息。
	Message string `json:"message"`
	// Data stores response payload. Data 存储响应数据。
	Data any `json:"data,omitempty"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`
}

// OKResponse creates a success response. OKResponse 创建成功响应。
func OKResponse(data any) Response {
	return Response{Code: 0, Message: ResultOK, Data: data}
}

// ErrorResponse creates an error response. ErrorResponse 创建错误响应。
func ErrorResponse(code int, message string) Response {
	return Response{Code: code, Message: message}
}

// normalizeEndpoints fills omitted fields while preserving explicit values. normalizeEndpoints 补齐未设置的协议路径并保留显式配置。
func normalizeEndpoints(value Endpoints) Endpoints {
	defaults := DefaultEndpoints()
	if value.Authorize == "" {
		value.Authorize = defaults.Authorize
	}
	if value.Token == "" {
		value.Token = defaults.Token
	}
	if value.Introspect == "" {
		value.Introspect = defaults.Introspect
	}
	if value.UserInfo == "" {
		value.UserInfo = defaults.UserInfo
	}
	if value.Revoke == "" {
		value.Revoke = defaults.Revoke
	}
	if value.Logout == "" {
		value.Logout = defaults.Logout
	}
	if value.Message == "" {
		value.Message = defaults.Message
	}
	if value.ClientLogin == "" {
		value.ClientLogin = defaults.ClientLogin
	}
	if value.ClientCallback == "" {
		value.ClientCallback = defaults.ClientCallback
	}
	if value.ClientLogout == "" {
		value.ClientLogout = defaults.ClientLogout
	}
	if value.ClientMessage == "" {
		value.ClientMessage = defaults.ClientMessage
	}
	return value
}

// normalizeParamNames fills omitted fields while preserving explicit values. normalizeParamNames 补齐未设置的参数名并保留显式配置。
func normalizeParamNames(value ParamNames) ParamNames {
	defaults := DefaultParamNames()
	if value.Message == "" {
		value.Message = defaults.Message
	}
	if value.LogoutScope == "" {
		value.LogoutScope = defaults.LogoutScope
	}
	if value.GrantExpiresAt == "" {
		value.GrantExpiresAt = defaults.GrantExpiresAt
	}
	if value.Deployment == "" {
		value.Deployment = defaults.Deployment
	}
	if value.SharedCookieMiss == "" {
		value.SharedCookieMiss = defaults.SharedCookieMiss
	}
	if value.CodeChallenge == "" {
		value.CodeChallenge = defaults.CodeChallenge
	}
	if value.CodeChallengeMethod == "" {
		value.CodeChallengeMethod = defaults.CodeChallengeMethod
	}
	if value.CodeVerifier == "" {
		value.CodeVerifier = defaults.CodeVerifier
	}
	if value.Redirect == "" {
		value.Redirect = defaults.Redirect
	}
	if value.Ticket == "" {
		value.Ticket = defaults.Ticket
	}
	if value.Code == "" {
		value.Code = defaults.Code
	}
	if value.SessionID == "" {
		value.SessionID = defaults.SessionID
	}
	if value.Back == "" {
		value.Back = defaults.Back
	}
	if value.Mode == "" {
		value.Mode = defaults.Mode
	}
	if value.Scope == "" {
		value.Scope = defaults.Scope
	}
	if value.LoginID == "" {
		value.LoginID = defaults.LoginID
	}
	if value.Client == "" {
		value.Client = defaults.Client
	}
	if value.TokenName == "" {
		value.TokenName = defaults.TokenName
	}
	if value.TokenValue == "" {
		value.TokenValue = defaults.TokenValue
	}
	if value.DeviceID == "" {
		value.DeviceID = defaults.DeviceID
	}
	if value.ClientSecret == "" {
		value.ClientSecret = defaults.ClientSecret
	}
	if value.Callback == "" {
		value.Callback = defaults.Callback
	}
	if value.AutoLogout == "" {
		value.AutoLogout = defaults.AutoLogout
	}
	if value.Name == "" {
		value.Name = defaults.Name
	}
	if value.Password == "" {
		value.Password = defaults.Password
	}
	if value.Timestamp == "" {
		value.Timestamp = defaults.Timestamp
	}
	if value.Nonce == "" {
		value.Nonce = defaults.Nonce
	}
	if value.Action == "" {
		value.Action = defaults.Action
	}
	if value.Sign == "" {
		value.Sign = defaults.Sign
	}
	if value.RemainSessionTimeout == "" {
		value.RemainSessionTimeout = defaults.RemainSessionTimeout
	}
	if value.RemainTokenTimeout == "" {
		value.RemainTokenTimeout = defaults.RemainTokenTimeout
	}
	if value.SingleDeviceIDLogout == "" {
		value.SingleDeviceIDLogout = defaults.SingleDeviceIDLogout
	}
	return value
}

// distinctParamNames rejects empty or colliding normalized protocol names. distinctParamNames 拒绝规范化协议参数名中的空值与冲突。
func distinctParamNames(names ParamNames) bool {
	seen := make(map[string]bool)
	for _, name := range protocolParamNames(names) {
		if name == "" || seen[name] || hasConfigWhitespace(name) {
			return false
		}
		seen[name] = true
	}
	return true
}

// protocolParamNames enumerates configured scalar fields for configuration and request validation. protocolParamNames 枚举配置中的单值字段，供配置及请求校验使用。
func protocolParamNames(names ParamNames) []string {
	return []string{
		names.CodeChallenge, names.CodeChallengeMethod, names.CodeVerifier,
		names.LogoutScope, names.GrantExpiresAt, names.Deployment, names.SharedCookieMiss, names.Redirect, names.Ticket, names.Code, names.SessionID, names.Back, names.Mode,
		names.Scope, names.LoginID, names.Client, names.TokenName, names.TokenValue,
		names.DeviceID, names.ClientSecret, names.Callback, names.AutoLogout, names.Name,
		names.Password, names.Timestamp, names.Nonce, names.Action, names.Sign,
		names.RemainSessionTimeout, names.RemainTokenTimeout, names.SingleDeviceIDLogout,
	}
}

// joinPath joins a prefix with a protocol path. joinPath 连接前缀与协议路径。
func joinPath(prefix, path string) string {
	prefix = strings.TrimRight(prefix, "/")
	path = "/" + strings.TrimLeft(path, "/")
	if prefix == "" {
		return path
	}
	return prefix + path
}

// replacePathPrefix replaces a protocol path prefix. replacePathPrefix 替换协议路径前缀。
func replacePathPrefix(path, prefix string) string {
	path = "/" + strings.TrimLeft(path, "/")
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	if path == "/sso" {
		return prefix
	}
	if strings.HasPrefix(path, "/sso/") {
		return prefix + strings.TrimPrefix(path, "/sso")
	}
	return path
}
