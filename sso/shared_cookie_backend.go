package sso

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// uuidSessionBackend stores plaintext identities under scoped token digests. uuidSessionBackend 按作用域和令牌摘要保存纯文本身份。
type uuidSessionBackend struct {
	options     SessionBackendOptions
	deployment  Deployment
	tokenPrefix string
	clientID    string // Empty for a center or shared cookie. 中心或共享 Cookie 不绑定应用。
}

// NewSharedCookieBackend creates a browser-only backend for pattern one. Storage must expire keys on read. NewSharedCookieBackend 创建模式一专用的浏览器会话后端，存储必须保证过期键不可读。
func NewSharedCookieBackend(options SessionBackendOptions) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	prefix := "dtoken:sso:shared:v1:" + options.Namespace + ":token:"
	return &uuidSessionBackend{options: options, deployment: DeploymentSharedCookie, tokenPrefix: prefix}, nil
}

// NewSharedStoreBackend shares one browser token across mutually trusted sites in pattern two. NewSharedStoreBackend 为模式二的互信站点共享同一次浏览器登录的令牌。
func NewSharedStoreBackend(options SessionBackendOptions) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	prefix := "dtoken:sso:store:v3:" + options.Namespace + ":token:"
	return &uuidSessionBackend{options: options, deployment: DeploymentSharedStore, tokenPrefix: prefix}, nil
}

// forClient binds a read-only application view to the same token mapping. forClient 为应用绑定共享令牌映射的只读视图。
func (b uuidSessionBackend) forClient(clientID string) *uuidSessionBackend {
	b.clientID = clientID
	return &b
}

// usesUUIDCookie selects the cookie encoding independently of logout scope. usesUUIDCookie 选择 Cookie 格式，不改变注销范围。
func usesUUIDCookie(sessions SessionBackend) bool {
	switch b := sessions.(type) {
	case *independentBackend, *uuidSessionBackend, *authBackend:
		return true
	case *sessionBackend:
		return b.independentCenter
	}
	return false
}

// sharedTokenMode identifies the deployment sharing a single browser token across sites. sharedTokenMode 识别跨站点共用一个浏览器令牌的部署模式。
func sharedTokenMode(sessions SessionBackend) Deployment {
	switch b := sessions.(type) {
	case *uuidSessionBackend:
		return b.deployment
	case *authBackend:
		if b.deployment != DeploymentHTTP {
			return b.deployment
		}
	}
	return ""
}

// usesSharedTokens identifies one browser token shared by all sites. usesSharedTokens 识别所有站点共用一个浏览器令牌的后端。
func usesSharedTokens(sessions SessionBackend) bool {
	return sharedTokenMode(sessions) != ""
}

// acceptsSessionClient checks both static and dynamically loaded registrations. acceptsSessionClient 检查静态和动态加载的应用登记是否匹配会话后端。
func acceptsSessionClient(sessions SessionBackend, client *Client) bool {
	center, _ := sessions.(*sessionBackend)
	auth, _ := sessions.(*authBackend)
	if center != nil && center.independentCenter || auth != nil && auth.deployment == DeploymentHTTP {
		return client.IndependentCallbackURL != "" && client.RequirePKCE && !client.SharedStore && !client.SharedCookie
	}
	mode := sharedTokenMode(sessions)
	if mode == "" {
		return true
	}
	if client.SharedStore && !client.SharedCookie && client.IndependentCallbackURL == "" {
		return mode == DeploymentSharedStore && client.RequirePKCE
	}
	return mode == DeploymentSharedCookie && client.SharedCookie && !client.SharedStore && client.IndependentCallbackURL == ""
}

// validSharedToken requires the canonical lowercase UUID v4 text used for storage lookup. validSharedToken 仅接受用于存储查询的标准小写带连字符 UUID v4。
func validSharedToken(token string) bool {
	if len(token) != 36 {
		return false
	}
	u, err := uuid.Parse(token)
	return err == nil && u.Version() == 4 && u.Variant() == uuid.RFC4122 && u.String() == token
}

// validSharedDigest checks the lowercase SHA-256 reference used for profile lookups. validSharedDigest 校验资料查询使用的小写十六进制 SHA-256 关联标识。
func validSharedDigest(id string) bool {
	if len(id) != sha256.Size*2 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// newSharedBrowserSession prepares a fresh UUID even if the underlying account allows token sharing. newSharedBrowserSession 为每次浏览器登录准备独立 UUID，即使底层账号允许共享令牌。
func newSharedBrowserSession(request SessionCreate, namespace string, maxAge time.Duration) (*SessionInfo, error) {
	if request.LoginID == "" {
		return nil, ErrUserIDEmpty
	}
	if !utf8.ValidString(request.LoginID) || request.ClientID != "" || request.Grant != nil {
		return nil, ErrInvalidRequest
	}

	random, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("generate shared session UUID: %w", err)
	}
	token := random.String()
	deadline := time.Now().Add(maxAge)
	if !request.ExpiresAt.IsZero() && request.ExpiresAt.Before(deadline) {
		deadline = request.ExpiresAt
	}

	return &SessionInfo{LoginID: request.LoginID, Namespace: namespace, Token: token, CenterSessionID: sessionDigest(token), ExpiresAt: deadline}, nil
}

// Create starts a distinct browser login with a fixed storage TTL. Create 使用固定存储期限创建独立的浏览器登录。
func (b *uuidSessionBackend) Create(ctx context.Context, request SessionCreate) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.clientID != "" {
		return nil, ErrInvalidRequest
	}
	info, err := newSharedBrowserSession(request, b.options.Namespace, b.options.MaxAge)
	if err != nil {
		return nil, err
	}

	// Nonpositive TTLs would create persistent keys. 非正 TTL 会写入永久键。
	ttl := time.Until(info.ExpiresAt)
	if ttl <= 0 {
		return nil, ErrRequestExpired
	}
	if err := b.options.Storage.Set(ctx, b.tokenPrefix+info.CenterSessionID, info.LoginID, ttl); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := checkSessionWrite(ctx, b, info.Token, info.ExpiresAt); err != nil {
		return nil, err
	}
	return info, nil
}

// Resolve includes the private center reference for operations that need a full session. Resolve 为需要完整会话的操作补充私有中心关联。
func (b *uuidSessionBackend) Resolve(ctx context.Context, token string) (*SessionInfo, error) {
	if !validSharedToken(token) {
		return nil, ctx.Err()
	}
	id := sessionDigest(token)
	key := b.tokenPrefix + id
	loginID, err := b.read(ctx, key)
	if err != nil || loginID == "" {
		return nil, err
	}
	info := &SessionInfo{LoginID: loginID, Token: token, Namespace: b.options.Namespace}
	if b.clientID != "" {
		info.Grant = &SessionGrant{ClientID: b.clientID, CenterID: loginID, CenterSessionID: id}
	} else {
		info.CenterSessionID = id
	}
	return info, nil
}

// ResolveCenterSession checks a center reference for exchange and profile requests. ResolveCenterSession 在兑换和资料查询时校验中心会话关联。
func (b *uuidSessionBackend) ResolveCenterSession(ctx context.Context, id string) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil || !validSharedDigest(id) {
		return nil, err
	}
	loginID, err := b.read(ctx, b.tokenPrefix+id)
	if err != nil || loginID == "" {
		return nil, err
	}
	return &SessionInfo{CenterSessionID: id, LoginID: loginID, Namespace: b.options.Namespace}, nil
}

// read distinguishes a missing key from a malformed mapping. read 区分缺失的键与损坏的映射。
func (b *uuidSessionBackend) read(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw, err := b.options.Storage.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := ctx.Err(); err != nil || raw == nil {
		return "", err
	}

	// Expiry is enforced by the store. Reading a separate TTL would require a second round trip. 有效期由存储执行，避免再查询一次 TTL。
	var text string
	switch value := raw.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	}
	if text == "" || !utf8.ValidString(text) {
		return "", ErrSerializeFailed
	}
	return text, nil
}

// Revoke removes one shared browser login at the center. Revoke 由中心删除一次浏览器共享登录。
func (b *uuidSessionBackend) Revoke(ctx context.Context, request SessionRevoke) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.clientID != "" || request.Scope != RevokeSessionToken {
		return ErrLogoutScopeUnsupported
	}
	if request.LoginID != "" || !validSharedToken(request.Token) {
		return ErrInvalidRequest
	}
	id := sessionDigest(request.Token)
	if err := b.options.Storage.Delete(ctx, b.tokenPrefix+id); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return ctx.Err()
}
