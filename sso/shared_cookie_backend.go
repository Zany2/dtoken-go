package sso

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// uuidSessionBackend stores plaintext identities under scoped token digests. uuidSessionBackend 按作用域和令牌摘要保存纯文本身份。
type uuidSessionBackend struct {
	options      SessionBackendOptions
	deployment   Deployment
	centerPrefix string
	tokenPrefix  string
	clientID     string      // Empty for a center or shared cookie. 中心或共享 Cookie 不绑定应用。
	indexMu      *sync.Mutex // Shared by application copies when storage lacks CAS. 存储不支持条件写入时由应用副本共享。
}

// NewSharedCookieBackend creates a browser-only backend for pattern one. Storage must expire keys on read. NewSharedCookieBackend 创建模式一专用的浏览器会话后端，存储必须保证过期键不可读。
func NewSharedCookieBackend(options SessionBackendOptions) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	prefix := "dtoken:sso:shared:v1:" + options.Namespace + ":token:"
	return &uuidSessionBackend{options: options, deployment: DeploymentSharedCookie, centerPrefix: prefix, tokenPrefix: prefix}, nil
}

// NewSharedStoreBackend creates a pattern-two center backend. NewBrowserClient binds its own copy to the application. NewSharedStoreBackend 创建纯模式二中心后端，NewBrowserClient 将独立副本绑定到当前应用。
func NewSharedStoreBackend(options SessionBackendOptions) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	prefix := "dtoken:sso:store:v2:center:" + options.Namespace + ":token:"
	return &uuidSessionBackend{options: options, deployment: DeploymentSharedStore, centerPrefix: prefix, tokenPrefix: prefix, indexMu: new(sync.Mutex)}, nil
}

// forClient isolates application keys without changing the shared center backend. forClient 隔离各应用的键，保留共享中心后端原样。
func (b uuidSessionBackend) forClient(clientID string) *uuidSessionBackend {
	b.clientID = clientID
	b.tokenPrefix = b.appPrefix(sessionDigest(clientID))
	return &b
}

// usesSharedTokens distinguishes UUID cookies from signed cookies. usesSharedTokens 区分 UUID Cookie 和签名 Cookie。
func usesSharedTokens(sessions SessionBackend) bool {
	_, ok := sessions.(*uuidSessionBackend)
	return ok
}

// acceptsSessionClient checks both static and dynamically loaded registrations. acceptsSessionClient 检查静态和动态加载的应用登记是否匹配会话后端。
func acceptsSessionClient(sessions SessionBackend, client *Client) bool {
	b, ok := sessions.(*uuidSessionBackend)
	if !ok {
		return true
	}
	if client.SharedStore && !client.SharedCookie && client.IndependentCallbackURL == "" {
		return b.deployment == DeploymentSharedStore && client.RequirePKCE
	}
	return b.deployment == DeploymentSharedCookie && client.SharedCookie && !client.SharedStore && client.IndependentCallbackURL == ""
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

// Create starts a distinct browser login with a fixed storage TTL. Create 使用固定存储期限创建独立的浏览器登录。
func (b *uuidSessionBackend) Create(ctx context.Context, request SessionCreate) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request.LoginID == "" {
		return nil, ErrUserIDEmpty
	}
	if !utf8.ValidString(request.LoginID) || request.ClientID != b.clientID {
		return nil, ErrInvalidRequest
	}

	info := &SessionInfo{LoginID: request.LoginID, Namespace: b.options.Namespace}
	if b.clientID != "" {
		g := request.Grant
		if g == nil || g.Independent || g.ClientID != b.clientID || g.CenterID != request.LoginID || !validSharedDigest(g.CenterSessionID) {
			return nil, ErrInvalidTicket
		}
		grant := *g
		info.Grant = &grant
		if !grant.ExpiresAt.IsZero() && (request.ExpiresAt.IsZero() || grant.ExpiresAt.Before(request.ExpiresAt)) {
			request.ExpiresAt = grant.ExpiresAt
		}
	} else if request.Grant != nil {
		return nil, ErrInvalidRequest
	}

	random, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("generate shared session UUID: %w", err)
	}
	token := random.String()
	id := sessionDigest(token)
	deadline := time.Now().Add(b.options.MaxAge)
	if !request.ExpiresAt.IsZero() && request.ExpiresAt.Before(deadline) {
		deadline = request.ExpiresAt
	}

	if b.clientID != "" {
		return b.createTerminal(ctx, info, token, id, deadline)
	}

	// Nonpositive TTLs would create persistent keys. 非正 TTL 会写入永久键。
	ttl := time.Until(deadline)
	if ttl <= 0 {
		return nil, ErrRequestExpired
	}
	if err := b.options.Storage.Set(ctx, b.tokenPrefix+id, info.LoginID, ttl); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if b.deployment == DeploymentSharedStore {
		if err := b.options.Storage.Set(ctx, b.centerPrefix+id+":apps", "{}", ttl); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !time.Now().Before(deadline) {
		return nil, ErrRequestExpired
	}
	info.Token, info.ExpiresAt, info.CenterSessionID = token, deadline, id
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
		link, err := b.read(ctx, key+":center")
		if err != nil || link == "" {
			return nil, err
		}
		if !validSharedDigest(link) {
			return nil, ErrSerializeFailed
		}
		info.Grant = &SessionGrant{ClientID: b.clientID, CenterID: loginID, CenterSessionID: link}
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
	loginID, err := b.read(ctx, b.centerPrefix+id)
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

// Revoke removes one application token or the selected browser's linked tokens. Revoke 删除单个应用令牌或当前浏览器关联的全部令牌。
func (b *uuidSessionBackend) Revoke(ctx context.Context, request SessionRevoke) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if request.Scope != RevokeSessionToken {
		return ErrLogoutScopeUnsupported
	}
	if request.LoginID != "" || !validSharedToken(request.Token) {
		return ErrInvalidRequest
	}
	id := sessionDigest(request.Token)
	if b.deployment == DeploymentSharedStore {
		return b.revokeStoreToken(ctx, id)
	}
	if err := b.options.Storage.Delete(ctx, b.tokenPrefix+id); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return ctx.Err()
}
