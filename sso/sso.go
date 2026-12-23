// @Author daixk 2025/12/22 15:56:00
package sso

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/internal/utils"
)

var (
	// ErrStorageUnavailable indicates storage access failed. ErrStorageUnavailable 表示存储访问失败。
	ErrStorageUnavailable = errors.New("storage unavailable")
	// ErrSerializeFailed indicates codec encode or decode failed. ErrSerializeFailed 表示编解码失败。
	ErrSerializeFailed = errors.New("serialize failed")
	// ErrTypeConvert indicates stored payload cannot be converted to bytes. ErrTypeConvert 表示存储载荷无法转换为字节。
	ErrTypeConvert = errors.New("type conversion failed")
	// ErrStorageCapabilityUnsupported is kept for compatibility; one-time credentials now fall back to ordinary Storage. ErrStorageCapabilityUnsupported 为兼容保留；一次性凭证现已支持普通 Storage 回退。
	//
	// Deprecated: consumption no longer requires AtomicStorage. Deprecated：消费流程不再强制要求 AtomicStorage。
	ErrStorageCapabilityUnsupported = errors.New("storage capability unsupported")
	// ErrServerNotInitialized indicates the SSO server is not initialized. ErrServerNotInitialized 表示 SSO 服务端未初始化。
	ErrServerNotInitialized = errors.New("SSO server not initialized")
	// ErrClientOrClientIDEmpty indicates empty client or client id. ErrClientOrClientIDEmpty 表示客户端或客户端 ID 为空。
	ErrClientOrClientIDEmpty = errors.New("client or client ID cannot be empty")
	// ErrClientNotFound indicates client not found. ErrClientNotFound 表示客户端不存在。
	ErrClientNotFound = errors.New("client not found")
	// ErrInvalidClientCredentials indicates invalid client credentials. ErrInvalidClientCredentials 表示客户端凭证无效。
	ErrInvalidClientCredentials = errors.New("invalid client credentials")
	// ErrInvalidRedirectURI indicates invalid redirect uri. ErrInvalidRedirectURI 表示回调 URI 无效。
	ErrInvalidRedirectURI = errors.New("invalid redirect URI")
	// ErrRedirectURIMismatch indicates redirect uri mismatch. ErrRedirectURIMismatch 表示回调 URI 不匹配。
	ErrRedirectURIMismatch = errors.New("redirect URI mismatch")
	// ErrInvalidScope indicates invalid scope. ErrInvalidScope 表示权限范围无效。
	ErrInvalidScope = errors.New("invalid scope")
	// ErrUserIDEmpty indicates empty user id. ErrUserIDEmpty 表示用户 ID 为空。
	ErrUserIDEmpty = errors.New("user ID cannot be empty")
	// ErrClientMismatch indicates client mismatch. ErrClientMismatch 表示客户端不匹配。
	ErrClientMismatch = errors.New("client mismatch")
	// ErrInvalidTicket indicates an invalid, missing, or already removed SSO ticket. ErrInvalidTicket 表示 SSO Ticket 无效、不存在或已被移除。
	ErrInvalidTicket = errors.New("invalid SSO ticket")
	// ErrTicketUsed indicates a consumed SSO ticket payload. ErrTicketUsed 表示 SSO Ticket 载荷已被消费。
	ErrTicketUsed = errors.New("SSO ticket has been used")
	// ErrTicketExpired indicates an expired SSO ticket. ErrTicketExpired 表示 SSO Ticket 已过期。
	ErrTicketExpired = errors.New("SSO ticket has expired")
	// ErrModeUnsupported indicates that the client does not allow the requested SSO mode. ErrModeUnsupported 表示客户端不允许当前 SSO 模式。
	ErrModeUnsupported = errors.New("SSO mode unsupported")
	// ErrInvalidSharedToken indicates an invalid or missing SSO shared token. ErrInvalidSharedToken 表示 SSO 共享 Token 无效或不存在。
	ErrInvalidSharedToken = errors.New("invalid SSO shared token")
	// ErrSharedTokenExpired indicates an expired SSO shared token. ErrSharedTokenExpired 表示 SSO 共享 Token 已过期。
	ErrSharedTokenExpired = errors.New("SSO shared token has expired")
	// ErrInvalidRemoteSession indicates an invalid or missing SSO remote session. ErrInvalidRemoteSession 表示 SSO 远程会话无效或不存在。
	ErrInvalidRemoteSession = errors.New("invalid SSO remote session")
	// ErrRemoteSessionExpired indicates an expired SSO remote session. ErrRemoteSessionExpired 表示 SSO 远程会话已过期。
	ErrRemoteSessionExpired = errors.New("SSO remote session has expired")
	// ErrInvalidOAuth2Code indicates an invalid or missing SSO OAuth2 code. ErrInvalidOAuth2Code 表示 SSO OAuth2 授权码无效或不存在。
	ErrInvalidOAuth2Code = errors.New("invalid SSO OAuth2 code")
	// ErrOAuth2CodeUsed indicates a consumed SSO OAuth2 code. ErrOAuth2CodeUsed 表示 SSO OAuth2 授权码已被消费。
	ErrOAuth2CodeUsed = errors.New("SSO OAuth2 code has been used")
	// ErrOAuth2CodeExpired indicates an expired SSO OAuth2 code. ErrOAuth2CodeExpired 表示 SSO OAuth2 授权码已过期。
	ErrOAuth2CodeExpired = errors.New("SSO OAuth2 code has expired")
	// ErrClientSessionNotFound indicates there is no SSO client session record. ErrClientSessionNotFound 表示 SSO 客户端会话记录不存在。
	ErrClientSessionNotFound = errors.New("client session not found")
	// ErrClientSessionLimit indicates the account has reached its registered-client limit. ErrClientSessionLimit 表示账号已达到客户端会话注册上限。
	ErrClientSessionLimit = errors.New("registered client session limit reached")
	// ErrInvalidSign indicates the request signature is invalid. ErrInvalidSign 表示请求签名无效。
	ErrInvalidSign = errors.New("invalid sign")
	// ErrInvalidRequest indicates conflicting or ambiguous protocol parameters. ErrInvalidRequest 表示协议参数冲突或存在歧义。
	ErrInvalidRequest = errors.New("invalid SSO request parameters")
	// ErrSignSecretRequired indicates signing is enabled without a secret. ErrSignSecretRequired 表示已启用签名但未配置密钥。
	ErrSignSecretRequired = errors.New("signing secret is required")
	// ErrMethodNotAllowed indicates the request method is not allowed. ErrMethodNotAllowed 表示请求方法不允许。
	ErrMethodNotAllowed = errors.New("method not allowed")
	// ErrInvalidCallbackURL indicates logout callback URL is not allowed. ErrInvalidCallbackURL 表示注销回调地址不被允许。
	ErrInvalidCallbackURL = errors.New("invalid callback URL")
	// ErrCallbackExpired indicates logout callback timestamp is outside allowed window. ErrCallbackExpired 表示注销回调时间戳超过允许窗口。
	ErrCallbackExpired = errors.New("logout callback expired")
)

// Config defines SSO server config. Config 定义 SSO 服务端配置。
type Config struct {
	// TicketExpiration stores the default lifetime for generated tickets. TicketExpiration 存储生成 Ticket 的默认有效期。
	TicketExpiration time.Duration
	// SharedTokenExpiration stores the default lifetime for shared tokens. SharedTokenExpiration 存储共享 Token 的默认有效期。
	SharedTokenExpiration time.Duration
	// RemoteSessionExpiration stores the default lifetime for remote sessions. RemoteSessionExpiration 存储远程会话的默认有效期。
	RemoteSessionExpiration time.Duration
	// OAuth2CodeExpiration stores the default lifetime for OAuth2 codes. OAuth2CodeExpiration 存储 OAuth2 授权码的默认有效期。
	OAuth2CodeExpiration time.Duration
}

// DefaultConfig returns default SSO config. DefaultConfig 返回默认 SSO 配置。
func DefaultConfig() *Config {
	return &Config{
		TicketExpiration:        DefaultTicketExpiration,
		SharedTokenExpiration:   DefaultSharedTokenExpiration,
		RemoteSessionExpiration: DefaultRemoteSessionExpiration,
		OAuth2CodeExpiration:    DefaultOAuth2CodeExpiration,
	}
}

// Validate validates SSO config. Validate 校验 SSO 配置。
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	if c.TicketExpiration <= 0 {
		return fmt.Errorf("SSOConfig.TicketExpiration must be a positive duration")
	}
	if c.SharedTokenExpiration <= 0 {
		return fmt.Errorf("SSOConfig.SharedTokenExpiration must be a positive duration")
	}
	if c.RemoteSessionExpiration <= 0 {
		return fmt.Errorf("SSOConfig.RemoteSessionExpiration must be a positive duration")
	}
	if c.OAuth2CodeExpiration <= 0 {
		return fmt.Errorf("SSOConfig.OAuth2CodeExpiration must be a positive duration")
	}
	return nil
}

// Clone returns a deep copy of SSO config. Clone 返回 SSO 配置副本。
func (c *Config) Clone() *Config {
	if c == nil {
		return nil
	}
	copyCfg := *c
	return &copyCfg
}

// Client defines an SSO client application registered by the login center. Client 定义统一登录中心注册的 SSO 子应用客户端。
type Client struct {
	// MessageURL pins the optional center-to-application message endpoint. MessageURL 固定可选的中心到应用消息端点。
	MessageURL string `json:"messageUrl,omitempty"`
	// BrowserLogout declares support for signed, login-specific notifications at IndependentCallbackURL. BrowserLogout 声明独立应用支持按中心登录关联处理签名注销通知。
	BrowserLogout bool `json:"browserLogout,omitempty"`
	// LogoutRedirectURI pins the optional application landing page after confirmed logout. LogoutRedirectURI 固定确认退出后可选的应用落地页。
	LogoutRedirectURI string `json:"logoutRedirectUri,omitempty"`
	// IndependentCallbackURL selects HTTP session exchange and pins the query-free logout endpoint. IndependentCallbackURL 启用独立会话 HTTP 兑换并固定不含查询串的注销回调地址。
	IndependentCallbackURL string `json:"independentCallbackUrl,omitempty"`
	// SharedStore requires a session-bound Ticket and local exchange. SharedStore 要求关联中心会话的 Ticket 和本地兑换。
	SharedStore bool `json:"sharedStore,omitempty"`
	// SharedCookie selects shared-session authorization without issuing credentials. SharedCookie 选择共享会话授权流程，不签发凭证。
	SharedCookie bool `json:"sharedCookie,omitempty"`
	// RequirePKCE requires S256 for issuing and using tickets/codes, including legacy records. RequirePKCE 要求签发和使用 Ticket/授权码时具备 S256 证明，包括旧记录。
	RequirePKCE bool `json:"requirePkce,omitempty"`
	// ClientID stores the unique application id. ClientID 存储唯一应用 ID。
	ClientID string `json:"clientId"`
	// ClientSecret stores the optional application secret. ClientSecret 存储可选的应用密钥。
	ClientSecret string `json:"clientSecret,omitempty"`
	// SecretKey overrides the server signing secret for this client's requests and logout callbacks. SecretKey 覆盖此客户端请求与注销回调使用的服务端默认签名密钥。
	SecretKey string `json:"secretKey,omitempty"`
	// VerificationKey accepts one additional incoming signing key during rotation; requires this client's SecretKey and is never used to sign. VerificationKey 在轮换期额外接受一把入站签名密钥；要求本客户端配置 SecretKey，且不用于出站签名。
	VerificationKey string `json:"verificationKey,omitempty"`
	// Name stores the display name for operators. Name 存储面向管理者的展示名称。
	Name string `json:"name,omitempty"`
	// RedirectURIs stores allowed callback URIs. RedirectURIs 存储允许的回调地址。
	RedirectURIs []string `json:"redirectUris,omitempty"`
	// AllowOrigins lists trusted application origins, including shared-cookie return destinations. AllowOrigins 列出可信应用来源，包括模式一的直跳目标。
	AllowOrigins []string `json:"allowOrigins,omitempty"`
	// Modes stores allowed SSO modes; empty means ticket mode only. Modes 存储允许的 SSO 模式，空值表示仅允许 Ticket 模式。
	Modes []Mode `json:"modes,omitempty"`
	// Scopes stores allowed scopes; empty means all requested scopes are accepted. Scopes 存储允许的权限范围，空值表示接受所有请求范围。
	Scopes []string `json:"scopes,omitempty"`
	// Extra stores custom application metadata. Extra 存储自定义应用元数据。
	Extra map[string]any `json:"extra,omitempty"`
}

// Ticket defines an SSO one-time ticket exchanged between the login center and a client app. Ticket 定义统一登录中心和子应用之间交换的一次性 SSO 票据。
type Ticket struct {
	// Grant binds a shared-store Ticket to one center login. Grant 将模式二 Ticket 绑定到一次中心登录。
	Grant *SessionGrant `json:"grant,omitempty"`
	// CodeChallenge binds redemption to the initiating flow. CodeChallenge 将兑换绑定到发起流程。
	CodeChallenge string `json:"codeChallenge,omitempty"`
	// CodeChallengeMethod records the S256 method for proof validation. CodeChallengeMethod 记录用于证明校验的 S256 算法。
	CodeChallengeMethod string `json:"codeChallengeMethod,omitempty"`
	// LogoutVersion binds this credential to an account logout generation; empty supports legacy records. LogoutVersion 将凭证绑定到账号注销版本；空值兼容旧记录。
	LogoutVersion string `json:"logoutVersion,omitempty"`
	// Ticket stores the random ticket value. Ticket 存储随机票据值。
	Ticket string `json:"ticket"`
	// Mode stores SSO mode. Mode 存储 SSO 模式。
	Mode Mode `json:"mode"`
	// LoginID stores logged-in subject id at the SSO center. LoginID 存储统一登录中心的登录主体 ID。
	LoginID string `json:"loginId"`
	// ClientID stores target client id. ClientID 存储目标客户端 ID。
	ClientID string `json:"clientId"`
	// RedirectURI stores callback URI. RedirectURI 存储回调地址。
	RedirectURI string `json:"redirectUri"`
	// Scopes stores requested scopes. Scopes 存储请求范围。
	Scopes []string `json:"scopes,omitempty"`
	// CreateTime stores creation unix time. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// ExpiresIn stores ttl seconds. ExpiresIn 存储有效秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// Used stores consume state after successful exchange. Used 存储成功换票后的消费状态。
	Used bool `json:"used"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`

	// ExpiresAt stores the precise deadline; zero supports legacy records. ExpiresAt 存储精确截止时间；零值兼容旧记录。
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

// SharedToken defines a reusable SSO token shared by trusted apps. SharedToken 定义可信应用间共享复用的 SSO Token。
type SharedToken struct {
	// LogoutVersion binds this credential to an account logout generation; empty supports legacy records. LogoutVersion 将凭证绑定到账号注销版本；空值兼容旧记录。
	LogoutVersion string `json:"logoutVersion,omitempty"`
	// Token stores the random shared token value. Token 存储随机共享 Token 值。
	Token string `json:"token"`
	// Mode stores SSO mode. Mode 存储 SSO 模式。
	Mode Mode `json:"mode"`
	// LoginID stores logged-in subject id at the SSO center. LoginID 存储统一登录中心的登录主体 ID。
	LoginID string `json:"loginId"`
	// ClientID stores the client receiving the shared token. ClientID 存储接收共享 Token 的客户端 ID。
	ClientID string `json:"clientId"`
	// Scopes stores granted scopes. Scopes 存储授权范围。
	Scopes []string `json:"scopes,omitempty"`
	// CreateTime stores creation unix time. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// ExpiresIn stores ttl seconds. ExpiresIn 存储有效秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`

	// ExpiresAt stores the precise deadline; zero supports legacy records. ExpiresAt 存储精确截止时间；零值兼容旧记录。
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

// RemoteSession defines a centralized SSO session checked by client apps remotely. RemoteSession 定义由子应用远程校验的中心化 SSO 会话。
type RemoteSession struct {
	// LogoutVersion binds this credential to an account logout generation; empty supports legacy records. LogoutVersion 将凭证绑定到账号注销版本；空值兼容旧记录。
	LogoutVersion string `json:"logoutVersion,omitempty"`
	// SessionID stores the random remote session id. SessionID 存储随机远程会话 ID。
	SessionID string `json:"sessionId"`
	// Mode stores SSO mode. Mode 存储 SSO 模式。
	Mode Mode `json:"mode"`
	// LoginID stores logged-in subject id at the SSO center. LoginID 存储统一登录中心的登录主体 ID。
	LoginID string `json:"loginId"`
	// ClientID stores the client that owns this remote view. ClientID 存储拥有该远程视图的客户端 ID。
	ClientID string `json:"clientId"`
	// Scopes stores granted scopes. Scopes 存储授权范围。
	Scopes []string `json:"scopes,omitempty"`
	// CreateTime stores creation unix time. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// ExpiresIn stores ttl seconds. ExpiresIn 存储有效秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`

	// ExpiresAt stores the precise deadline; zero supports legacy records. ExpiresAt 存储精确截止时间；零值兼容旧记录。
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

// OAuth2Code defines an SSO OAuth2 authorization code. OAuth2Code 定义 SSO OAuth2 授权码。
type OAuth2Code struct {
	// CodeChallenge binds redemption to the initiating flow. CodeChallenge 将兑换绑定到发起流程。
	CodeChallenge string `json:"codeChallenge,omitempty"`
	// CodeChallengeMethod records the S256 method for proof validation. CodeChallengeMethod 记录用于证明校验的 S256 算法。
	CodeChallengeMethod string `json:"codeChallengeMethod,omitempty"`
	// LogoutVersion binds this credential to an account logout generation; empty supports legacy records. LogoutVersion 将凭证绑定到账号注销版本；空值兼容旧记录。
	LogoutVersion string `json:"logoutVersion,omitempty"`
	// Code stores the random authorization code. Code 存储随机授权码。
	Code string `json:"code"`
	// Mode stores SSO mode. Mode 存储 SSO 模式。
	Mode Mode `json:"mode"`
	// LoginID stores logged-in subject id at the SSO center. LoginID 存储统一登录中心的登录主体 ID。
	LoginID string `json:"loginId"`
	// ClientID stores target client id. ClientID 存储目标客户端 ID。
	ClientID string `json:"clientId"`
	// RedirectURI stores callback URI. RedirectURI 存储回调地址。
	RedirectURI string `json:"redirectUri"`
	// Scopes stores requested scopes. Scopes 存储请求范围。
	Scopes []string `json:"scopes,omitempty"`
	// CreateTime stores creation unix time. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// ExpiresIn stores ttl seconds. ExpiresIn 存储有效秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// Used stores consume state after exchange. Used 存储换取后的消费状态。
	Used bool `json:"used"`
	// Extra stores extension data. Extra 存储扩展数据。
	Extra map[string]any `json:"extra,omitempty"`

	// ExpiresAt stores the precise deadline; zero supports legacy records. ExpiresAt 存储精确截止时间；零值兼容旧记录。
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
}

// ClientSession stores one client login binding for single logout. ClientSession 存储用于单点注销的客户端登录绑定。
type ClientSession struct {
	// Revision distinguishes registrations with identical timestamps and callback data. Revision 区分时间戳与回调数据相同的多次登记。
	Revision string `json:"revision,omitempty"`
	// BrowserLogout snapshots the capability at registration to protect older bindings. BrowserLogout 保存登记时的能力，防止将旧绑定当作支持按浏览器注销。
	BrowserLogout bool `json:"browserLogout,omitempty"`
	// CenterSessionID scopes independent logout to one center login. CenterSessionID 将独立应用注销限定在一次中心登录。
	CenterSessionID string `json:"centerSessionId,omitempty"`
	// GrantExpiresAt covers all grants issued to this application for the same login. GrantExpiresAt 覆盖本应用同次登录的全部授权。
	GrantExpiresAt time.Time `json:"grantExpiresAt,omitzero"`
	// LoginID stores subject id at the login center. LoginID 存储认证中心登录主体 ID。
	LoginID string `json:"loginId"`
	// ClientID stores client application id. ClientID 存储客户端应用 ID。
	ClientID string `json:"clientId"`
	// LogoutCallbackURL stores client logout callback URL. LogoutCallbackURL 存储客户端注销回调地址。
	LogoutCallbackURL string `json:"logoutCallbackUrl,omitempty"`
	// CreateTime stores creation unix time. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// UpdateTime stores update unix time. UpdateTime 存储更新时间戳。
	UpdateTime int64 `json:"updateTime"`
}

// Server handles SSO client registration and ticket operations. Server 处理 SSO 客户端注册与 Ticket 操作。
type Server struct {
	authType                string          // authType stores auth namespace for key isolation. authType 存储用于键隔离的认证命名空间。
	keyPrefix               string          // keyPrefix stores storage prefix shared by the manager. keyPrefix 存储 Manager 共享的存储键前缀。
	ticketExpiration        time.Duration   // ticketExpiration stores default ticket ttl. ticketExpiration 存储默认 Ticket 有效期。
	sharedTokenExpiration   time.Duration   // sharedTokenExpiration stores default shared token ttl. sharedTokenExpiration 存储默认共享 Token 有效期。
	remoteSessionExpiration time.Duration   // remoteSessionExpiration stores default remote session ttl. remoteSessionExpiration 存储默认远程会话有效期。
	oauth2CodeExpiration    time.Duration   // oauth2CodeExpiration stores default OAuth2 code ttl. oauth2CodeExpiration 存储默认 OAuth2 授权码有效期。
	storage                 adapter.Storage // storage stores clients and SSO credentials. storage 存储客户端和 SSO 凭证。
	storageOwned            bool            // storageOwned controls whether Server closes storage. storageOwned 控制 Server 是否关闭存储。
	serializer              adapter.Codec   // serializer encodes clients and credentials before storage. serializer 在存储前编解码客户端和凭证。
	// credentialConsumeMu serializes non-atomic one-time credential consumption. credentialConsumeMu 串行化非原子存储的一次性凭证消费。
	credentialConsumeMu sync.Mutex
	clientSessionMu     utils.KeyedMutex // Serialize local client-session index updates per account. 按账号串行更新本实例的客户端会话索引。
	closeOnce           sync.Once        // closeOnce makes Server.Close idempotent. closeOnce 确保 Server.Close 幂等。
	closeErr            error            // closeErr stores the first storage close error. closeErr 存储首次关闭存储时的错误。
}

// NewDefaultServer creates SSO server with default config. NewDefaultServer 使用默认配置创建 SSO 服务端。
func NewDefaultServer(authType, prefix string, storage adapter.Storage, serializer adapter.Codec) *Server {
	return NewServerWithConfig(authType, prefix, storage, serializer, DefaultConfig())
}

// NewServerWithConfig creates SSO server with config and falls back to defaults for invalid ttl. NewServerWithConfig 使用配置创建 SSO 服务端，并在有效期无效时回退默认值。
func NewServerWithConfig(authType, prefix string, storage adapter.Storage, serializer adapter.Codec, cfg *Config) *Server {
	return newServerWithConfig(authType, prefix, storage, serializer, cfg, storage == nil)
}

// newServerWithConfig creates a server with an explicit storage ownership policy. newServerWithConfig 使用明确的存储所有权策略创建 Server。
func newServerWithConfig(authType, prefix string, storage adapter.Storage, serializer adapter.Codec, cfg *Config, storageOwned bool) *Server {
	if cfg == nil {
		cfg = DefaultConfig()
	}
	if storage == nil {
		storage = NewMemoryStorage()
		storageOwned = true
	}
	if utils.IsNil(serializer) {
		serializer = JSONCodec{}
	}
	ticketExpiration := cfg.TicketExpiration
	if ticketExpiration <= 0 {
		ticketExpiration = DefaultTicketExpiration
	}
	sharedTokenExpiration := cfg.SharedTokenExpiration
	if sharedTokenExpiration <= 0 {
		sharedTokenExpiration = DefaultSharedTokenExpiration
	}
	remoteSessionExpiration := cfg.RemoteSessionExpiration
	if remoteSessionExpiration <= 0 {
		remoteSessionExpiration = DefaultRemoteSessionExpiration
	}
	oauth2CodeExpiration := cfg.OAuth2CodeExpiration
	if oauth2CodeExpiration <= 0 {
		oauth2CodeExpiration = DefaultOAuth2CodeExpiration
	}
	return &Server{
		authType:                authType,
		keyPrefix:               prefix,
		ticketExpiration:        ticketExpiration,
		sharedTokenExpiration:   sharedTokenExpiration,
		remoteSessionExpiration: remoteSessionExpiration,
		oauth2CodeExpiration:    oauth2CodeExpiration,
		storage:                 storage,
		storageOwned:            storageOwned,
		serializer:              serializer,
	}
}

// Close releases the server-owned storage adapter once. Close 仅关闭 Server 持有的存储适配器，并且保证幂等。
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if !s.storageOwned || s.storage == nil {
			return
		}
		if closer, ok := s.storage.(interface{ Close() error }); ok {
			s.closeErr = closer.Close()
		}
	})
	return s.closeErr
}

// RegisterClient registers an SSO client. RegisterClient 注册 SSO 客户端。
func (s *Server) RegisterClient(client *Client) error {
	if client == nil || client.ClientID == "" {
		return ErrClientOrClientIDEmpty
	}

	// Store client metadata before any ticket can be issued. 先保存客户端元数据，后续签发 Ticket 时依赖它做校验。
	return s.saveClient(context.Background(), client)
}

// UnregisterClient unregisters an SSO client. UnregisterClient 注销 SSO 客户端。
func (s *Server) UnregisterClient(clientID string) error {
	if clientID == "" {
		return ErrClientOrClientIDEmpty
	}
	return s.deleteClient(context.Background(), clientID)
}

// GetClient gets an SSO client by id. GetClient 根据 ID 获取 SSO 客户端。
func (s *Server) GetClient(clientID string) (*Client, error) {
	if clientID == "" {
		return nil, ErrClientOrClientIDEmpty
	}
	return s.getClient(context.Background(), clientID)
}

// GenerateTicket generates an SSO ticket with default ttl. GenerateTicket 使用默认有效期生成 SSO Ticket。
func (s *Server) GenerateTicket(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any) (*Ticket, error) {
	return s.GenerateTicketWithTimeout(ctx, clientID, loginID, redirectURI, scopes, extra, s.ticketExpiration)
}

// GenerateTicketWithTimeout generates an SSO ticket with timeout. GenerateTicketWithTimeout 使用指定有效期生成 SSO Ticket。
func (s *Server) GenerateTicketWithTimeout(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any, timeout time.Duration) (*Ticket, error) {
	return s.GenerateTicketWithOptions(ctx, clientID, loginID, redirectURI, scopes, extra, OneTimeCredentialOptions{Timeout: timeout})
}

// GenerateTicketWithOptions issues a one-time credential with lifetime and PKCE policy. GenerateTicketWithOptions 按有效期与 PKCE 策略签发一次性凭证。
func (s *Server) GenerateTicketWithOptions(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any, options OneTimeCredentialOptions) (*Ticket, error) {
	return s.generateTicket(ctx, clientID, loginID, redirectURI, scopes, extra, options, nil, "")
}

// generateTicket accepts a session grant only from the authenticated center. generateTicket 仅从已认证中心接受会话授权。
func (s *Server) generateTicket(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any, options OneTimeCredentialOptions, grant *SessionGrant, sharedToken string) (*Ticket, error) {
	timeout := options.Timeout
	if loginID == "" {
		return nil, ErrUserIDEmpty
	}
	if timeout <= 0 {
		timeout = s.ticketExpiration
	}

	// Resolve registered client first because redirect URI, scope, and mode are client-scoped policies. 先解析已注册客户端，因为回调地址、权限范围和模式都是客户端级策略。
	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}

	// Enforce the per-client mode allow-list before issuing a ticket. 签发 Ticket 前先校验客户端允许的模式。
	independent := client.IndependentCallbackURL != ""
	if !s.isModeAllowed(client, ModeTicket) || (client.SharedStore || independent) != (grant != nil) ||
		grant != nil && grant.Independent != independent {
		return nil, ErrModeUnsupported
	}

	// Prevent tickets from being delivered to unregistered callback addresses. 防止 Ticket 被投递到未登记的回调地址。
	if !s.isValidRedirectURI(client, redirectURI) {
		return nil, ErrInvalidRedirectURI
	}

	// Keep requested scopes within the client allow-list when one is configured. 配置客户端权限范围时，限制请求范围不能越权。
	if !s.isValidScopes(client, scopes) {
		return nil, ErrInvalidScope
	}

	if err := validatePKCEChallenge(options.CodeChallenge, options.CodeChallengeMethod, client.RequirePKCE); err != nil {
		return nil, err
	}

	// Capture the account generation so a later logout invalidates this credential even if persistence finishes afterward. 记录账号版本，使后续注销能够作废此凭证，即使凭证写入晚于注销完成。
	logoutVersion, err := s.getLogoutVersion(ctx, loginID)
	if err != nil {
		return nil, err
	}

	// Generate an opaque random ticket instead of exposing login data in the URL. 生成不透明随机 Ticket，避免在 URL 中暴露登录数据。
	ticketValue, err := s.generateTicketValue()
	if err != nil {
		return nil, err
	}
	var sealedToken []byte
	if sharedToken != "" {
		if !client.SharedStore || !client.RequirePKCE || grant == nil || !validSharedToken(sharedToken) || sessionDigest(sharedToken) != grant.CenterSessionID {
			return nil, ErrInvalidTicket
		}
		ticketValue = storeTicketPrefix + ticketValue
		aead, err := storeTicketCipher(ticketValue)
		if err != nil {
			return nil, err
		}
		sealedToken = aead.Seal(nil, nil, []byte(sharedToken), []byte(clientID))
	}
	now := time.Now()
	ticket := &Ticket{
		Grant:               grant,
		CodeChallenge:       options.CodeChallenge,
		CodeChallengeMethod: options.CodeChallengeMethod,
		LogoutVersion:       logoutVersion,
		Ticket:              ticketValue,
		Mode:                ModeTicket,
		LoginID:             loginID,
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		Scopes:              scopes,
		CreateTime:          now.Unix(),
		ExpiresIn:           durationSeconds(timeout),
		ExpiresAt:           now.Add(timeout),
		Used:                false,
		Extra:               extra,
	}

	// Persist the ticket with TTL so storage can expire unused callbacks automatically. 写入带 TTL 的 Ticket，让未使用回调自动过期。
	if err = s.saveTicketRecord(ctx, ticket, sealedToken); err != nil {
		return nil, err
	}
	return ticket, nil
}

// ValidateTicket checks protocol state without consuming the Ticket. Managed inspection and exchange also resolve the live center session. ValidateTicket 只读校验票据协议状态，托管查询和兑换还会核对中心会话。
func (s *Server) ValidateTicket(ctx context.Context, ticketValue string) (*Ticket, error) {
	// Read-only validation is useful for inspection pages and diagnostics. 只读校验适用于状态检查和诊断场景。
	ticket, err := s.getTicket(ctx, ticketValue)
	if err != nil {
		return nil, err
	}
	if err = s.checkTicketAlive(ticket); err != nil {
		return nil, err
	}
	return ticket, nil
}

// ConsumeTicket validates and consumes a one-time ticket. ConsumeTicket 校验并消费一次性 Ticket。
func (s *Server) ConsumeTicket(ctx context.Context, ticketValue, clientID, clientSecret, redirectURI string) (*Ticket, error) {
	return s.ConsumeTicketWithVerifier(ctx, ticketValue, clientID, clientSecret, redirectURI, "")
}

// ConsumeTicketWithVerifier verifies PKCE before one-time consumption; invalid proof leaves the credential intact. ConsumeTicketWithVerifier 在一次性消费前验证 PKCE，证明无效时保留凭证。
func (s *Server) ConsumeTicketWithVerifier(ctx context.Context, ticketValue, clientID, clientSecret, redirectURI, verifier string) (*Ticket, error) {
	record, err := s.consumeTicket(ctx, ticketValue, clientID, clientSecret, redirectURI, verifier, nil, nil)
	if err != nil {
		return nil, err
	}
	return &record.Credential, nil
}

// consumeTicket selects the resolver allowed by the client's registered exchange channel. consumeTicket 按客户端登记的兑换通道选择中心会话查询。
func (s *Server) consumeTicket(ctx context.Context, ticketValue, clientID, clientSecret, redirectURI, verifier string, centers, httpCenters SessionBackend) (*storeTicketRecord, error) {
	// Authenticate the target client before touching ticket state. 先认证目标客户端，避免无效客户端影响 Ticket 状态。
	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if !clientSecretMatches(client.ClientSecret, clientSecret) {
		return nil, ErrInvalidClientCredentials
	}
	if !s.isModeAllowed(client, ModeTicket) || client.SharedStore != (centers != nil) {
		return nil, ErrModeUnsupported
	}
	independent := client.IndependentCallbackURL != ""
	if independent {
		if httpCenters == nil || client.SharedStore {
			return nil, ErrModeUnsupported
		}
		centers = httpCenters
	}
	if !acceptsSessionClient(centers, client) {
		return nil, ErrModeUnsupported
	}

	// Validate the binding before deleting anything so a bad request cannot destroy a valid ticket. 删除前先校验绑定关系，避免错误请求销毁有效 Ticket。
	ticket, err := s.getTicket(ctx, ticketValue)
	if err != nil {
		return nil, err
	}
	if err = s.validateTicketExchange(ticket, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
		return nil, err
	}

	key := s.getTicketKey(ticketValue)
	var record *storeTicketRecord
	if atomicStorage, ok := s.storage.(adapter.AtomicStorage); ok {
		// Atomically take the validated ticket and revalidate the consumed payload. 原子获取已校验 Ticket，并再次校验实际消费载荷。
		value, takeErr := atomicStorage.GetAndDelete(ctx, key)
		if takeErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, takeErr)
		}
		if value == nil {
			return nil, ErrInvalidTicket
		}
		record, err = s.decodeTicket(value, ticketValue)
		if err != nil {
			return nil, err
		}
		ticket = &record.Credential
		if err = s.checkTicketLogout(ctx, ticket); err != nil {
			return nil, err
		}
		if err = s.validateTicketExchange(ticket, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
			return nil, err
		}
	} else {
		// Serialize the ordinary Get/Delete fallback within this Server instance. 在当前 Server 实例内串行化普通 Get/Delete 回退流程。
		s.credentialConsumeMu.Lock()
		defer s.credentialConsumeMu.Unlock()
		record, err = s.getTicketRecord(ctx, ticketValue)
		if err != nil {
			return nil, err
		}
		ticket = &record.Credential
		if err = s.validateTicketExchange(ticket, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
			return nil, err
		}
		if err = s.storage.Delete(ctx, key); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
		}
	}

	if (centers != nil) != (ticket.Grant != nil) || ticket.Grant != nil && ticket.Grant.Independent != independent {
		return nil, ErrInvalidTicket
	}
	if centers != nil {
		if err := checkCenterGrant(ctx, centers, ticket.Grant, clientID, ticket.LoginID); err != nil {
			return nil, err
		}
	}

	// Mark the returned payload as consumed for callers; the stored copy has already been removed. 返回给调用方时标记已消费，存储中的副本已经被删除。
	ticket.Used = true
	return record, nil
}

// validateTicketExchange validates ticket state and client binding before consumption. validateTicketExchange 在消费前校验 Ticket 状态和客户端绑定。
func (s *Server) validateTicketExchange(ticket *Ticket, clientID, redirectURI, verifier string, requirePKCE bool) error {
	if err := s.checkTicketAlive(ticket); err != nil {
		return err
	}
	if ticket.ClientID != clientID {
		return ErrClientMismatch
	}
	if ticket.RedirectURI != redirectURI {
		return ErrRedirectURIMismatch
	}
	return verifyPKCE(ticket.CodeChallenge, ticket.CodeChallengeMethod, verifier, requirePKCE)
}

// RevokeTicket revokes an SSO ticket. RevokeTicket 撤销 SSO Ticket。
func (s *Server) RevokeTicket(ctx context.Context, ticketValue string) error {
	if ticketValue == "" {
		return nil
	}

	// Revocation is idempotent: deleting a missing key is treated as success by storage adapters. 撤销保持幂等：删除不存在的键由存储适配器按成功处理。
	if err := s.storage.Delete(ctx, s.getTicketKey(ticketValue)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// GetTicketTTL returns ticket TTL in seconds. GetTicketTTL 获取 Ticket 剩余秒数。
func (s *Server) GetTicketTTL(ctx context.Context, ticketValue string) (int64, error) {
	if ticketValue == "" {
		return -2, nil
	}
	ttl, err := s.storage.TTL(ctx, s.getTicketKey(ticketValue))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}

	// Normalize storage TTL sentinel values to Redis-like seconds. 将存储 TTL 哨兵值统一转换为类似 Redis 的秒级返回值。
	switch {
	case ttl == adapter.TTLNotFound:
		return -2, nil
	case ttl == adapter.TTLNoExpire:
		return -1, nil
	case ttl > 0:
		return int64(ttl.Seconds()), nil
	default:
		return 0, nil
	}
}

// GenerateSharedToken generates an SSO shared token with default ttl. GenerateSharedToken 使用默认有效期生成 SSO 共享 Token。
func (s *Server) GenerateSharedToken(ctx context.Context, clientID, loginID string, scopes []string, extra map[string]any) (*SharedToken, error) {
	return s.GenerateSharedTokenWithTimeout(ctx, clientID, loginID, scopes, extra, s.sharedTokenExpiration)
}

// GenerateSharedTokenWithTimeout generates an SSO shared token with timeout. GenerateSharedTokenWithTimeout 使用指定有效期生成 SSO 共享 Token。
func (s *Server) GenerateSharedTokenWithTimeout(ctx context.Context, clientID, loginID string, scopes []string, extra map[string]any, timeout time.Duration) (*SharedToken, error) {
	if loginID == "" {
		return nil, ErrUserIDEmpty
	}
	if timeout <= 0 {
		timeout = s.sharedTokenExpiration
	}

	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if !s.isModeAllowed(client, ModeSharedToken) {
		return nil, ErrModeUnsupported
	}
	if !s.isValidScopes(client, scopes) {
		return nil, ErrInvalidScope
	}

	logoutVersion, err := s.getLogoutVersion(ctx, loginID)
	if err != nil {
		return nil, err
	}
	tokenValue, err := s.generateRandomValue(SharedTokenLength, "SSO shared token")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	token := &SharedToken{
		LogoutVersion: logoutVersion,
		Token:         tokenValue,
		Mode:          ModeSharedToken,
		LoginID:       loginID,
		ClientID:      clientID,
		Scopes:        scopes,
		CreateTime:    now.Unix(),
		ExpiresIn:     durationSeconds(timeout),
		ExpiresAt:     now.Add(timeout),
		Extra:         extra,
	}
	if err = s.saveSharedToken(ctx, token); err != nil {
		return nil, err
	}
	return token, nil
}

// ValidateSharedToken validates an SSO shared token. ValidateSharedToken 校验 SSO 共享 Token。
func (s *Server) ValidateSharedToken(ctx context.Context, tokenValue, clientID string) (*SharedToken, error) {
	if clientID == "" {
		return nil, ErrClientOrClientIDEmpty
	}
	token, err := s.getSharedToken(ctx, tokenValue)
	if err != nil {
		return nil, err
	}
	if token.ClientID != clientID {
		return nil, ErrClientMismatch
	}
	if err = s.checkSharedTokenAlive(token); err != nil {
		return nil, err
	}
	if err = s.checkClientMode(ctx, clientID, ModeSharedToken); err != nil {
		return nil, err
	}
	return token, nil
}

// RevokeSharedToken revokes an SSO shared token. RevokeSharedToken 撤销 SSO 共享 Token。
func (s *Server) RevokeSharedToken(ctx context.Context, tokenValue string) error {
	if tokenValue == "" {
		return nil
	}
	if err := s.storage.Delete(ctx, s.getSharedTokenKey(tokenValue)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// GetSharedTokenTTL returns shared token TTL in seconds. GetSharedTokenTTL 获取共享 Token 剩余秒数。
func (s *Server) GetSharedTokenTTL(ctx context.Context, tokenValue string) (int64, error) {
	return s.getTTLSeconds(ctx, s.getSharedTokenKey(tokenValue), tokenValue)
}

// CreateRemoteSession creates a centralized SSO session with default ttl. CreateRemoteSession 使用默认有效期创建中心化 SSO 会话。
func (s *Server) CreateRemoteSession(ctx context.Context, clientID, loginID string, scopes []string, extra map[string]any) (*RemoteSession, error) {
	return s.CreateRemoteSessionWithTimeout(ctx, clientID, loginID, scopes, extra, s.remoteSessionExpiration)
}

// CreateRemoteSessionWithTimeout creates a centralized SSO session with timeout. CreateRemoteSessionWithTimeout 使用指定有效期创建中心化 SSO 会话。
func (s *Server) CreateRemoteSessionWithTimeout(ctx context.Context, clientID, loginID string, scopes []string, extra map[string]any, timeout time.Duration) (*RemoteSession, error) {
	if loginID == "" {
		return nil, ErrUserIDEmpty
	}
	if timeout <= 0 {
		timeout = s.remoteSessionExpiration
	}

	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if !s.isModeAllowed(client, ModeRemoteSession) {
		return nil, ErrModeUnsupported
	}
	if !s.isValidScopes(client, scopes) {
		return nil, ErrInvalidScope
	}

	logoutVersion, err := s.getLogoutVersion(ctx, loginID)
	if err != nil {
		return nil, err
	}
	sessionID, err := s.generateRandomValue(RemoteSessionLength, "SSO remote session")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	session := &RemoteSession{
		LogoutVersion: logoutVersion,
		SessionID:     sessionID,
		Mode:          ModeRemoteSession,
		LoginID:       loginID,
		ClientID:      clientID,
		Scopes:        scopes,
		CreateTime:    now.Unix(),
		ExpiresIn:     durationSeconds(timeout),
		ExpiresAt:     now.Add(timeout),
		Extra:         extra,
	}
	if err = s.saveRemoteSession(ctx, session); err != nil {
		return nil, err
	}
	return session, nil
}

// ValidateRemoteSession validates a centralized SSO session. ValidateRemoteSession 校验中心化 SSO 会话。
func (s *Server) ValidateRemoteSession(ctx context.Context, sessionID, clientID string) (*RemoteSession, error) {
	if clientID == "" {
		return nil, ErrClientOrClientIDEmpty
	}
	session, err := s.getRemoteSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session.ClientID != clientID {
		return nil, ErrClientMismatch
	}
	if err = s.checkRemoteSessionAlive(session); err != nil {
		return nil, err
	}
	if err = s.checkClientMode(ctx, clientID, ModeRemoteSession); err != nil {
		return nil, err
	}
	return session, nil
}

// RenewRemoteSession renews a centralized SSO session. RenewRemoteSession 续期中心化 SSO 会话。
func (s *Server) RenewRemoteSession(ctx context.Context, sessionID string, timeout time.Duration) error {
	if sessionID == "" {
		return ErrInvalidRemoteSession
	}
	if timeout <= 0 {
		timeout = s.remoteSessionExpiration
	}
	session, err := s.getRemoteSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if err = s.checkRemoteSessionAlive(session); err != nil {
		return err
	}
	if err = s.checkClientMode(ctx, session.ClientID, ModeRemoteSession); err != nil {
		return err
	}

	// Refresh both metadata and the stored deadline together. 同步更新元数据与存储截止时间。
	now := time.Now()
	session.CreateTime = now.Unix()
	session.ExpiresIn = durationSeconds(timeout)
	session.ExpiresAt = now.Add(timeout)
	return s.saveRemoteSession(ctx, session)
}

// RevokeRemoteSession revokes a centralized SSO session. RevokeRemoteSession 撤销中心化 SSO 会话。
func (s *Server) RevokeRemoteSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	if err := s.storage.Delete(ctx, s.getRemoteSessionKey(sessionID)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// GetRemoteSessionTTL returns remote session TTL in seconds. GetRemoteSessionTTL 获取远程会话剩余秒数。
func (s *Server) GetRemoteSessionTTL(ctx context.Context, sessionID string) (int64, error) {
	return s.getTTLSeconds(ctx, s.getRemoteSessionKey(sessionID), sessionID)
}

// GenerateOAuth2Code generates an SSO OAuth2 authorization code with default ttl. GenerateOAuth2Code 使用默认有效期生成 SSO OAuth2 授权码。
func (s *Server) GenerateOAuth2Code(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any) (*OAuth2Code, error) {
	return s.GenerateOAuth2CodeWithTimeout(ctx, clientID, loginID, redirectURI, scopes, extra, s.oauth2CodeExpiration)
}

// GenerateOAuth2CodeWithTimeout generates an SSO OAuth2 authorization code with timeout. GenerateOAuth2CodeWithTimeout 使用指定有效期生成 SSO OAuth2 授权码。
func (s *Server) GenerateOAuth2CodeWithTimeout(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any, timeout time.Duration) (*OAuth2Code, error) {
	return s.GenerateOAuth2CodeWithOptions(ctx, clientID, loginID, redirectURI, scopes, extra, OneTimeCredentialOptions{Timeout: timeout})
}

// GenerateOAuth2CodeWithOptions issues a one-time credential with lifetime and PKCE policy. GenerateOAuth2CodeWithOptions 按有效期与 PKCE 策略签发一次性凭证。
func (s *Server) GenerateOAuth2CodeWithOptions(ctx context.Context, clientID, loginID, redirectURI string, scopes []string, extra map[string]any, options OneTimeCredentialOptions) (*OAuth2Code, error) {
	timeout := options.Timeout
	if loginID == "" {
		return nil, ErrUserIDEmpty
	}
	if timeout <= 0 {
		timeout = s.oauth2CodeExpiration
	}

	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if !s.isModeAllowed(client, ModeOAuth2) {
		return nil, ErrModeUnsupported
	}
	if !s.isValidRedirectURI(client, redirectURI) {
		return nil, ErrInvalidRedirectURI
	}
	if !s.isValidScopes(client, scopes) {
		return nil, ErrInvalidScope
	}

	if err := validatePKCEChallenge(options.CodeChallenge, options.CodeChallengeMethod, client.RequirePKCE); err != nil {
		return nil, err
	}

	logoutVersion, err := s.getLogoutVersion(ctx, loginID)
	if err != nil {
		return nil, err
	}
	codeValue, err := s.generateRandomValue(OAuth2CodeLength, "SSO OAuth2 code")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	code := &OAuth2Code{
		CodeChallenge:       options.CodeChallenge,
		CodeChallengeMethod: options.CodeChallengeMethod,
		LogoutVersion:       logoutVersion,
		Code:                codeValue,
		Mode:                ModeOAuth2,
		LoginID:             loginID,
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		Scopes:              scopes,
		CreateTime:          now.Unix(),
		ExpiresIn:           durationSeconds(timeout),
		ExpiresAt:           now.Add(timeout),
		Used:                false,
		Extra:               extra,
	}
	if err = s.saveOAuth2Code(ctx, code); err != nil {
		return nil, err
	}
	return code, nil
}

// ConsumeOAuth2Code validates and consumes an SSO OAuth2 authorization code. ConsumeOAuth2Code 校验并消费 SSO OAuth2 授权码。
func (s *Server) ConsumeOAuth2Code(ctx context.Context, codeValue, clientID, clientSecret, redirectURI string) (*OAuth2Code, error) {
	return s.ConsumeOAuth2CodeWithVerifier(ctx, codeValue, clientID, clientSecret, redirectURI, "")
}

// ConsumeOAuth2CodeWithVerifier verifies PKCE before one-time consumption; invalid proof leaves the credential intact. ConsumeOAuth2CodeWithVerifier 在一次性消费前验证 PKCE，证明无效时保留凭证。
func (s *Server) ConsumeOAuth2CodeWithVerifier(ctx context.Context, codeValue, clientID, clientSecret, redirectURI, verifier string) (*OAuth2Code, error) {
	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if !clientSecretMatches(client.ClientSecret, clientSecret) {
		return nil, ErrInvalidClientCredentials
	}
	if !s.isModeAllowed(client, ModeOAuth2) {
		return nil, ErrModeUnsupported
	}

	// Validate the binding before deleting anything so a bad request cannot destroy a valid code. 删除前先校验绑定关系，避免错误请求销毁有效授权码。
	code, err := s.getOAuth2Code(ctx, codeValue)
	if err != nil {
		return nil, err
	}
	if err = s.validateOAuth2CodeExchange(code, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
		return nil, err
	}

	key := s.getOAuth2CodeKey(codeValue)
	if atomicStorage, ok := s.storage.(adapter.AtomicStorage); ok {
		value, takeErr := atomicStorage.GetAndDelete(ctx, key)
		if takeErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, takeErr)
		}
		if value == nil {
			return nil, ErrInvalidOAuth2Code
		}
		code, err = s.decodeOAuth2Code(value)
		if err != nil {
			return nil, err
		}
		if err = s.checkLogoutVersion(ctx, code.LoginID, code.LogoutVersion, ErrInvalidOAuth2Code); err != nil {
			return nil, err
		}
		if err = s.validateOAuth2CodeExchange(code, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
			return nil, err
		}
	} else {
		// Serialize the ordinary Get/Delete fallback within this Server instance. 在当前 Server 实例内串行化普通 Get/Delete 回退流程。
		s.credentialConsumeMu.Lock()
		defer s.credentialConsumeMu.Unlock()
		code, err = s.getOAuth2Code(ctx, codeValue)
		if err != nil {
			return nil, err
		}
		if err = s.validateOAuth2CodeExchange(code, clientID, redirectURI, verifier, client.RequirePKCE); err != nil {
			return nil, err
		}
		if err = s.storage.Delete(ctx, key); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
		}
	}
	code.Used = true
	return code, nil
}

// validateOAuth2CodeExchange validates code state and client binding before consumption. validateOAuth2CodeExchange 在消费前校验授权码状态和客户端绑定。
func (s *Server) validateOAuth2CodeExchange(code *OAuth2Code, clientID, redirectURI, verifier string, requirePKCE bool) error {
	if err := s.checkOAuth2CodeAlive(code); err != nil {
		return err
	}
	if code.ClientID != clientID {
		return ErrClientMismatch
	}
	if code.RedirectURI != redirectURI {
		return ErrRedirectURIMismatch
	}
	return verifyPKCE(code.CodeChallenge, code.CodeChallengeMethod, verifier, requirePKCE)
}

// RevokeOAuth2Code revokes an SSO OAuth2 authorization code. RevokeOAuth2Code 撤销 SSO OAuth2 授权码。
func (s *Server) RevokeOAuth2Code(ctx context.Context, codeValue string) error {
	if codeValue == "" {
		return nil
	}
	if err := s.storage.Delete(ctx, s.getOAuth2CodeKey(codeValue)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// GetOAuth2CodeTTL returns OAuth2 code TTL in seconds. GetOAuth2CodeTTL 获取 OAuth2 授权码剩余秒数。
func (s *Server) GetOAuth2CodeTTL(ctx context.Context, codeValue string) (int64, error) {
	return s.getTTLSeconds(ctx, s.getOAuth2CodeKey(codeValue), codeValue)
}

// RegisterClientSession records a client login binding for single logout. RegisterClientSession 记录用于单点注销的客户端登录绑定。
func (s *Server) RegisterClientSession(ctx context.Context, loginID, clientID, logoutCallbackURL string) (*ClientSession, error) {
	return s.registerClientSession(ctx, loginID, clientID, logoutCallbackURL, nil, 0)
}

// registerClientSession binds an independent application only after a verified exchange. registerClientSession 仅在核实兑换后绑定独立应用。
func (s *Server) registerClientSession(ctx context.Context, loginID, clientID, logoutCallbackURL string, grant *SessionGrant, limit int) (*ClientSession, error) {
	if loginID == "" {
		return nil, ErrUserIDEmpty
	}
	if clientID == "" {
		return nil, ErrClientOrClientIDEmpty
	}
	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if (client.IndependentCallbackURL != "") != (grant != nil) {
		return nil, ErrInvalidTicket
	}
	if grant != nil && (!grant.Independent || grant.CenterID != loginID || grant.ClientID != clientID || grant.CenterSessionID == "") {
		return nil, ErrInvalidTicket
	}
	if !s.isValidLogoutCallbackURL(client, logoutCallbackURL) {
		return nil, ErrInvalidCallbackURL
	}

	now := time.Now().Unix()
	session := &ClientSession{
		Revision:          rand.Text(),
		LoginID:           loginID,
		ClientID:          clientID,
		LogoutCallbackURL: logoutCallbackURL,
		CreateTime:        now,
		UpdateTime:        now,
	}
	if grant != nil {
		session.BrowserLogout = client.BrowserLogout
		session.CenterSessionID = grant.CenterSessionID
		session.GrantExpiresAt = grant.ExpiresAt
	}
	if err := s.saveClientSession(ctx, session, limit); err != nil {
		return nil, err
	}
	return session, nil
}

// GetClientSessions returns recorded client sessions for login id. GetClientSessions 返回指定登录主体的客户端会话记录。
func (s *Server) GetClientSessions(ctx context.Context, loginID string) ([]ClientSession, error) {
	sessions, _, err := s.readClientSessions(ctx, loginID)
	return sessions, err
}

// readClientSessions retains the stored bytes for conditional updates while filtering expired grants. readClientSessions 过滤过期授权并保留原始字节供条件更新。
func (s *Server) readClientSessions(ctx context.Context, loginID string) ([]ClientSession, []byte, error) {
	if loginID == "" {
		return nil, nil, ErrUserIDEmpty
	}
	rawData, err := readBindingBytes(ctx, s.storage, s.getClientSessionIndexKey(loginID))
	if err != nil || rawData == nil {
		return nil, nil, err
	}
	// A codec may reuse its input, while conditional writes need the original stored bytes. 编解码器可能复用输入缓冲区，条件写入需要保留原始字节。
	var sessions []ClientSession
	if err = s.serializer.Decode(slices.Clone(rawData), &sessions); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	now := time.Now()
	return slices.DeleteFunc(sessions, func(session ClientSession) bool {
		return !session.GrantExpiresAt.IsZero() && !now.Before(session.GrantExpiresAt)
	}), rawData, nil
}

// ClearClientSessions removes recorded client sessions for login id. ClearClientSessions 删除指定登录主体的客户端会话记录。
func (s *Server) ClearClientSessions(ctx context.Context, loginID string) error {
	if loginID == "" {
		return ErrUserIDEmpty
	}

	// Keep clear ordered with registrations on this server instance. 保证当前 Server 实例内清理与注册操作有序。
	unlock := s.clientSessionMu.Lock(loginID)
	defer unlock()

	return s.deleteClientSessionIndex(ctx, loginID)
}

// getClientKey builds the storage key for an SSO client. getClientKey 构建 SSO 客户端的存储键。
func (s *Server) getClientKey(clientID string) string {
	return s.keyPrefix + s.authType + ClientKeySuffix + clientID
}

const storeTicketPrefix = "st2." // Distinguish standalone pattern-two Tickets from opaque hex Tickets. 区分轻量模式二票据和原有十六进制票据。

// ticketStorageID keeps raw standalone pattern-two Tickets out of storage keys and payloads. ticketStorageID 避免轻量模式二的票据原文进入存储键和值。
func ticketStorageID(value string) string {
	if strings.HasPrefix(value, storeTicketPrefix) {
		return storeTicketPrefix + sessionDigest(value)
	}
	return value
}

// getTicketKey builds the storage key for an SSO ticket. getTicketKey 构建 SSO Ticket 的存储键。
func (s *Server) getTicketKey(ticket string) string {
	return s.keyPrefix + s.authType + TicketKeySuffix + ticketStorageID(ticket)
}

// getSharedTokenKey builds the storage key for an SSO shared token. getSharedTokenKey 构建 SSO 共享 Token 的存储键。
func (s *Server) getSharedTokenKey(token string) string {
	return s.keyPrefix + s.authType + SharedTokenKeySuffix + token
}

// getRemoteSessionKey builds the storage key for an SSO remote session. getRemoteSessionKey 构建 SSO 远程会话的存储键。
func (s *Server) getRemoteSessionKey(sessionID string) string {
	return s.keyPrefix + s.authType + RemoteSessionKeySuffix + sessionID
}

// getOAuth2CodeKey builds the storage key for an SSO OAuth2 code. getOAuth2CodeKey 构建 SSO OAuth2 授权码的存储键。
func (s *Server) getOAuth2CodeKey(code string) string {
	return s.keyPrefix + s.authType + OAuth2CodeKeySuffix + code
}

// getClientSessionIndexKey builds the storage key for SSO client sessions. getClientSessionIndexKey 构建 SSO 客户端会话索引键。
func (s *Server) getClientSessionIndexKey(loginID string) string {
	return s.keyPrefix + s.authType + ClientSessionKeySuffix + loginID
}

// saveClient serializes and persists a client without expiration. saveClient 序列化并永久保存客户端配置。
func (s *Server) saveClient(ctx context.Context, client *Client) error {
	encodeData, err := s.serializer.Encode(client)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	if err = s.storage.Set(ctx, s.getClientKey(client.ClientID), encodeData, 0); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// deleteClient removes a registered client. deleteClient 删除已注册客户端。
func (s *Server) deleteClient(ctx context.Context, clientID string) error {
	if err := s.storage.Delete(ctx, s.getClientKey(clientID)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// getClient loads and decodes a registered client from storage. getClient 从存储加载并解码已注册客户端。
func (s *Server) getClient(ctx context.Context, clientID string) (*Client, error) {
	if clientID == "" {
		return nil, ErrClientOrClientIDEmpty
	}
	data, err := s.storage.Get(ctx, s.getClientKey(clientID))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, ErrClientNotFound
	}
	rawData, err := toBytes(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	var client Client
	if err = s.serializer.Decode(rawData, &client); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	return &client, nil
}

// saveTicket serializes and persists a ticket until its deadline. saveTicket 按截止时间序列化并保存 Ticket。
func (s *Server) saveTicket(ctx context.Context, ticket *Ticket) error {
	return s.saveTicketRecord(ctx, ticket, nil)
}

// saveTicketRecord preserves the ordinary wire format outside lightweight pattern two. saveTicketRecord 仅轻量模式二使用含密文的票据记录。
func (s *Server) saveTicketRecord(ctx context.Context, ticket *Ticket, sealedToken []byte) error {
	stored := *ticket
	stored.Ticket = ticketStorageID(ticket.Ticket)
	var record any = &stored
	if strings.HasPrefix(ticket.Ticket, storeTicketPrefix) {
		record = &storeTicketRecord{Credential: stored, SealedToken: sealedToken}
	}
	encodeData, err := s.serializer.Encode(record)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}

	// Use the remaining lifetime after encoding; non-positive storage TTL means no expiry. 编码后使用剩余有效期；存储的非正 TTL 表示永不过期。
	timeout := remainingCredentialDuration(ticket.CreateTime, ticket.ExpiresIn, ticket.ExpiresAt)
	if timeout <= 0 {
		return ErrTicketExpired
	}
	if err = s.storage.Set(ctx, s.getTicketKey(ticket.Ticket), encodeData, timeout); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// saveSharedToken serializes and persists a shared token until its deadline. saveSharedToken 按截止时间序列化并保存共享 Token。
func (s *Server) saveSharedToken(ctx context.Context, token *SharedToken) error {
	encodeData, err := s.serializer.Encode(token)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}

	// Use the remaining lifetime after encoding; non-positive storage TTL means no expiry. 编码后使用剩余有效期；存储的非正 TTL 表示永不过期。
	timeout := remainingCredentialDuration(token.CreateTime, token.ExpiresIn, token.ExpiresAt)
	if timeout <= 0 {
		return ErrSharedTokenExpired
	}
	if err = s.storage.Set(ctx, s.getSharedTokenKey(token.Token), encodeData, timeout); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// saveRemoteSession serializes and persists a remote session until its deadline. saveRemoteSession 按截止时间序列化并保存远程会话。
func (s *Server) saveRemoteSession(ctx context.Context, session *RemoteSession) error {
	encodeData, err := s.serializer.Encode(session)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}

	// Use the remaining lifetime after encoding; non-positive storage TTL means no expiry. 编码后使用剩余有效期；存储的非正 TTL 表示永不过期。
	timeout := remainingCredentialDuration(session.CreateTime, session.ExpiresIn, session.ExpiresAt)
	if timeout <= 0 {
		return ErrRemoteSessionExpired
	}
	if err = s.storage.Set(ctx, s.getRemoteSessionKey(session.SessionID), encodeData, timeout); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// saveOAuth2Code serializes and persists an OAuth2 code until its deadline. saveOAuth2Code 按截止时间序列化并保存 OAuth2 授权码。
func (s *Server) saveOAuth2Code(ctx context.Context, code *OAuth2Code) error {
	encodeData, err := s.serializer.Encode(code)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}

	// Use the remaining lifetime after encoding; non-positive storage TTL means no expiry. 编码后使用剩余有效期；存储的非正 TTL 表示永不过期。
	timeout := remainingCredentialDuration(code.CreateTime, code.ExpiresIn, code.ExpiresAt)
	if timeout <= 0 {
		return ErrOAuth2CodeExpired
	}
	if err = s.storage.Set(ctx, s.getOAuth2CodeKey(code.Code), encodeData, timeout); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// writeClientSessions writes the index under the local lock for ordinary storage. writeClientSessions 在本地锁内向普通存储写入索引。
func (s *Server) writeClientSessions(ctx context.Context, loginID string, sessions []ClientSession) error {
	if len(sessions) == 0 {
		return s.deleteClientSessionIndex(ctx, loginID)
	}
	data, ttl, err := s.encodeClientSessions(sessions)
	if err != nil {
		return err
	}
	if err := s.storage.Set(ctx, s.getClientSessionIndexKey(loginID), data, ttl); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return nil
}

// encodeClientSessions retains the index until its last grant expires. encodeClientSessions 将索引保留到最后一个授权过期。
func (s *Server) encodeClientSessions(sessions []ClientSession) ([]byte, time.Duration, error) {
	if len(sessions) == 0 {
		return nil, 0, nil
	}
	encodeData, err := s.serializer.Encode(sessions)
	if err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	// Nil is reserved for deleting an empty index. nil 仅用于删除空索引。
	if encodeData == nil {
		return nil, 0, fmt.Errorf("%w: missing client session index data", ErrSerializeFailed)
	}
	var latest time.Time
	for _, binding := range sessions {
		if binding.GrantExpiresAt.IsZero() {
			latest = time.Time{}
			break
		}
		if binding.GrantExpiresAt.After(latest) {
			latest = binding.GrantExpiresAt
		}
	}
	var ttl time.Duration
	if !latest.IsZero() {
		ttl = time.Until(latest)
		if ttl <= 0 {
			return nil, 0, ErrSessionRevoked
		}
	}
	return encodeData, ttl, nil
}

// deleteClientSessionIndex removes all client session records for a login id. deleteClientSessionIndex 删除指定登录主体的全部客户端会话记录。
func (s *Server) deleteClientSessionIndex(ctx context.Context, loginID string) error {
	if err := s.storage.Delete(ctx, s.getClientSessionIndexKey(loginID)); err != nil {
		return fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	return nil
}

// getTicket loads and decodes a ticket by value. getTicket 根据票据值加载并解码 Ticket。
func (s *Server) getTicket(ctx context.Context, ticketValue string) (*Ticket, error) {
	record, err := s.getTicketRecord(ctx, ticketValue)
	if err != nil {
		return nil, err
	}
	return &record.Credential, nil
}

// getTicketRecord keeps the encrypted token outside the public Ticket type. getTicketRecord 将令牌密文与公开票据类型隔离。
func (s *Server) getTicketRecord(ctx context.Context, ticketValue string) (*storeTicketRecord, error) {
	if ticketValue == "" {
		return nil, ErrInvalidTicket
	}
	data, err := s.storage.Get(ctx, s.getTicketKey(ticketValue))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, ErrInvalidTicket
	}
	record, err := s.decodeTicket(data, ticketValue)
	if err != nil {
		return nil, err
	}
	if err := s.checkTicketLogout(ctx, &record.Credential); err != nil {
		return nil, err
	}
	return record, nil
}

// getSharedToken loads and decodes a shared token by value. getSharedToken 根据 Token 值加载并解码共享 Token。
func (s *Server) getSharedToken(ctx context.Context, tokenValue string) (*SharedToken, error) {
	if tokenValue == "" {
		return nil, ErrInvalidSharedToken
	}
	data, err := s.storage.Get(ctx, s.getSharedTokenKey(tokenValue))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, ErrInvalidSharedToken
	}
	token, err := s.decodeSharedToken(data)
	if err != nil {
		return nil, err
	}
	if err := s.checkLogoutVersion(ctx, token.LoginID, token.LogoutVersion, ErrInvalidSharedToken); err != nil {
		return nil, err
	}
	return token, nil
}

// getRemoteSession loads and decodes a remote session by id. getRemoteSession 根据会话 ID 加载并解码远程会话。
func (s *Server) getRemoteSession(ctx context.Context, sessionID string) (*RemoteSession, error) {
	if sessionID == "" {
		return nil, ErrInvalidRemoteSession
	}
	data, err := s.storage.Get(ctx, s.getRemoteSessionKey(sessionID))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, ErrInvalidRemoteSession
	}
	session, err := s.decodeRemoteSession(data)
	if err != nil {
		return nil, err
	}
	if err := s.checkLogoutVersion(ctx, session.LoginID, session.LogoutVersion, ErrInvalidRemoteSession); err != nil {
		return nil, err
	}
	return session, nil
}

// getOAuth2Code loads and decodes an OAuth2 code by value. getOAuth2Code 根据授权码值加载并解码 OAuth2 授权码。
func (s *Server) getOAuth2Code(ctx context.Context, codeValue string) (*OAuth2Code, error) {
	if codeValue == "" {
		return nil, ErrInvalidOAuth2Code
	}
	data, err := s.storage.Get(ctx, s.getOAuth2CodeKey(codeValue))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, ErrInvalidOAuth2Code
	}
	code, err := s.decodeOAuth2Code(data)
	if err != nil {
		return nil, err
	}
	if err := s.checkLogoutVersion(ctx, code.LoginID, code.LogoutVersion, ErrInvalidOAuth2Code); err != nil {
		return nil, err
	}
	return code, nil
}

// decodeTicket converts a stored payload into a Ticket object. decodeTicket 将存储载荷转换为 Ticket 对象。
func (s *Server) decodeTicket(value any, ticketValue string) (*storeTicketRecord, error) {
	rawData, err := toBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	var record storeTicketRecord
	if strings.HasPrefix(ticketValue, storeTicketPrefix) {
		if err = s.serializer.Decode(rawData, &record); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
		}
		if record.Credential.Ticket != ticketStorageID(ticketValue) || len(record.SealedToken) == 0 {
			return nil, ErrInvalidTicket
		}
		record.Credential.Ticket = ticketValue
	} else if err = s.serializer.Decode(rawData, &record.Credential); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	return &record, nil
}

// decodeSharedToken converts a stored payload into a SharedToken object. decodeSharedToken 将存储载荷转换为 SharedToken 对象。
func (s *Server) decodeSharedToken(value any) (*SharedToken, error) {
	rawData, err := toBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	var token SharedToken
	if err = s.serializer.Decode(rawData, &token); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	return &token, nil
}

// decodeRemoteSession converts a stored payload into a RemoteSession object. decodeRemoteSession 将存储载荷转换为 RemoteSession 对象。
func (s *Server) decodeRemoteSession(value any) (*RemoteSession, error) {
	rawData, err := toBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	var session RemoteSession
	if err = s.serializer.Decode(rawData, &session); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	return &session, nil
}

// decodeOAuth2Code converts a stored payload into an OAuth2Code object. decodeOAuth2Code 将存储载荷转换为 OAuth2Code 对象。
func (s *Server) decodeOAuth2Code(value any) (*OAuth2Code, error) {
	rawData, err := toBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	var code OAuth2Code
	if err = s.serializer.Decode(rawData, &code); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSerializeFailed, err)
	}
	return &code, nil
}

// toBytes converts stored payloads to bytes. toBytes 将存储载荷转换为字节切片。
func toBytes(value any) ([]byte, error) {
	switch v := value.(type) {
	case string:
		return []byte(v), nil
	case []byte:
		return v, nil
	case byte:
		return []byte{v}, nil
	case rune:
		return []byte(string(v)), nil
	default:
		return nil, fmt.Errorf("unsupported type: %T", value)
	}
}

// checkTicketAlive verifies basic ticket state independent of client policy. checkTicketAlive 校验与客户端策略无关的 Ticket 基础状态。
func (s *Server) checkTicketAlive(ticket *Ticket) error {
	if ticket == nil || ticket.Ticket == "" {
		return ErrInvalidTicket
	}
	if ticket.Used {
		return ErrTicketUsed
	}
	if remainingCredentialDuration(ticket.CreateTime, ticket.ExpiresIn, ticket.ExpiresAt) <= 0 {
		return ErrTicketExpired
	}
	return nil
}

// checkSharedTokenAlive verifies basic shared token state. checkSharedTokenAlive 校验共享 Token 基础状态。
func (s *Server) checkSharedTokenAlive(token *SharedToken) error {
	if token == nil || token.Token == "" {
		return ErrInvalidSharedToken
	}
	if remainingCredentialDuration(token.CreateTime, token.ExpiresIn, token.ExpiresAt) <= 0 {
		return ErrSharedTokenExpired
	}
	return nil
}

// checkRemoteSessionAlive verifies basic remote session state. checkRemoteSessionAlive 校验远程会话基础状态。
func (s *Server) checkRemoteSessionAlive(session *RemoteSession) error {
	if session == nil || session.SessionID == "" {
		return ErrInvalidRemoteSession
	}
	if remainingCredentialDuration(session.CreateTime, session.ExpiresIn, session.ExpiresAt) <= 0 {
		return ErrRemoteSessionExpired
	}
	return nil
}

// checkOAuth2CodeAlive verifies basic OAuth2 code state. checkOAuth2CodeAlive 校验 OAuth2 授权码基础状态。
func (s *Server) checkOAuth2CodeAlive(code *OAuth2Code) error {
	if code == nil || code.Code == "" {
		return ErrInvalidOAuth2Code
	}
	if code.Used {
		return ErrOAuth2CodeUsed
	}
	if remainingCredentialDuration(code.CreateTime, code.ExpiresIn, code.ExpiresAt) <= 0 {
		return ErrOAuth2CodeExpired
	}
	return nil
}

// remainingCredentialDuration uses precise deadlines and safely reads legacy second-based records. remainingCredentialDuration 使用精确截止时间并安全读取旧版秒级记录。
func remainingCredentialDuration(createTime, expiresIn int64, expiresAt time.Time) time.Duration {
	if expiresIn <= 0 {
		return 0
	}
	if expiresAt.IsZero() {
		if createTime > math.MaxInt64-expiresIn {
			return 0
		}
		expiresAt = time.Unix(createTime+expiresIn, 0)
	}
	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return 0
	}
	return ttl
}

// checkClientMode rejects credentials for unregistered clients or disabled modes. checkClientMode 拒绝已注销客户端或已禁用模式的凭证。
func (s *Server) checkClientMode(ctx context.Context, clientID string, mode Mode) error {
	client, err := s.getClient(ctx, clientID)
	if err != nil {
		return err
	}
	if !s.isModeAllowed(client, mode) {
		return ErrModeUnsupported
	}
	return nil
}

// generateTicketValue creates an opaque random ticket string. generateTicketValue 创建不透明随机 Ticket 字符串。
func (s *Server) generateTicketValue() (string, error) {
	return s.generateRandomValue(TicketLength, "SSO ticket")
}

// generateRandomValue creates an opaque random hex string. generateRandomValue 创建不透明随机十六进制字符串。
func (s *Server) generateRandomValue(length int, label string) (string, error) {
	bytes := make([]byte, length)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("failed to generate %s: %w", label, err)
	}
	return hex.EncodeToString(bytes), nil
}

// durationSeconds rounds a positive duration up to whole seconds. durationSeconds 将正时长向上取整为秒。
func durationSeconds(duration time.Duration) int64 {
	seconds := duration / time.Second
	if duration%time.Second != 0 {
		seconds++
	}
	if seconds <= 0 {
		return 1
	}
	return int64(seconds)
}

// clientSecretMatches compares configured client secrets in constant time. clientSecretMatches 以常量时间比较已配置的客户端密钥。
func clientSecretMatches(expected, actual string) bool {
	if expected == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}

// getTTLSeconds normalizes storage TTL sentinel values to seconds. getTTLSeconds 将存储 TTL 哨兵值统一转换为秒。
func (s *Server) getTTLSeconds(ctx context.Context, key, value string) (int64, error) {
	if value == "" {
		return -2, nil
	}
	ttl, err := s.storage.TTL(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrStorageUnavailable, err)
	}
	switch {
	case ttl == adapter.TTLNotFound:
		return -2, nil
	case ttl == adapter.TTLNoExpire:
		return -1, nil
	case ttl > 0:
		return int64(ttl.Seconds()), nil
	default:
		return 0, nil
	}
}

// isValidRedirectURI checks whether the callback URI is registered for the client. isValidRedirectURI 检查回调地址是否已在客户端中登记。
func (s *Server) isValidRedirectURI(client *Client, redirectURI string) bool {
	if client == nil || redirectURI == "" {
		return false
	}
	for _, uri := range client.RedirectURIs {
		if uri == redirectURI {
			return true
		}
	}
	return false
}

// isValidLogoutCallbackURL checks whether logout callback URL belongs to the registered client. isValidLogoutCallbackURL 检查注销回调地址是否属于已注册客户端。
func (s *Server) isValidLogoutCallbackURL(client *Client, callbackURL string) bool {
	if client == nil || callbackURL == "" || client.IndependentCallbackURL != "" && client.IndependentCallbackURL != callbackURL {
		return false
	}
	return trustedLogoutCallback(client, callbackURL)
}

// trustedLogoutCallback excludes query parameters because only the POST body is signed. trustedLogoutCallback 排除查询参数，因为通知只对 POST 表单签名。
func trustedLogoutCallback(client *Client, callbackURL string) bool {
	return !strings.Contains(callbackURL, "?") && trustedLogoutTarget(client, callbackURL)
}

// trustedLogoutTarget restricts notifications and logout redirects to registered application origins. trustedLogoutTarget 将通知和退出跳转限制在已登记的应用来源。
func trustedLogoutTarget(client *Client, callbackURL string) bool {
	callback, err := url.Parse(callbackURL)
	if err != nil || !validConfigURL(callbackURL) {
		return false
	}
	if slices.Contains(client.RedirectURIs, callbackURL) {
		return true
	}
	for _, origin := range client.AllowOrigins {
		if originMatchesURL(origin, callback) {
			return true
		}
	}
	for _, redirectURI := range client.RedirectURIs {
		redirect, err := url.Parse(redirectURI)
		if err == nil && sameURLOrigin(redirect, callback) {
			return true
		}
	}
	return false
}

// originMatchesURL checks whether an origin matches a target URL. originMatchesURL 检查 Origin 是否匹配目标 URL。
func originMatchesURL(origin string, target *url.URL) bool {
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(origin, "#") {
		return false
	}
	return sameURLOrigin(parsed, target)
}

// sameURLOrigin checks whether two URLs share an origin. sameURLOrigin 检查两个 URL 是否同源。
func sameURLOrigin(a, b *url.URL) bool {
	origin := normalizedHTTPOrigin(a)
	return origin != "" && origin == normalizedHTTPOrigin(b)
}

// isValidScopes checks requested scopes against the client's allow-list. isValidScopes 根据客户端允许范围校验请求 scopes。
func (s *Server) isValidScopes(client *Client, scopes []string) bool {
	if client == nil || len(scopes) == 0 || len(client.Scopes) == 0 {
		return true
	}
	allowedScopes := make(map[string]struct{}, len(client.Scopes))
	for _, scope := range client.Scopes {
		allowedScopes[scope] = struct{}{}
	}
	for _, scope := range scopes {
		if _, ok := allowedScopes[scope]; !ok {
			return false
		}
	}
	return true
}

// isModeAllowed checks whether the client can use the requested SSO mode. isModeAllowed 检查客户端是否允许使用指定 SSO 模式。
func (s *Server) isModeAllowed(client *Client, mode Mode) bool {
	if client == nil || client.SharedCookie {
		return false
	}
	if client.SharedStore || client.IndependentCallbackURL != "" || len(client.Modes) == 0 {
		return mode == ModeTicket
	}
	for _, item := range client.Modes {
		if item == mode {
			return true
		}
	}
	return false
}
