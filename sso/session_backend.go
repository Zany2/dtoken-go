package sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zany2/dtoken-go/contract"
	"github.com/google/uuid"
)

// ErrSessionRevoked indicates that a concurrent logout invalidated the account during login. ErrSessionRevoked 表示登录过程中并发注销使账号版本失效。
var ErrSessionRevoked = errors.New("SSO session revoked during login")

// SessionBackendOptions configures isolated authentication sessions on borrowed storage. SessionBackendOptions 配置借用存储上的独立认证会话。
type SessionBackendOptions struct {
	// Storage holds session records and must honor TTLs. Storage 由调用方管理，保存会话记录并负责过期。
	Storage contract.Storage
	// Namespace separates authentication domains on the same storage, defaulting to "default". Namespace 隔离同一存储上的认证域，默认为 "default"。
	Namespace string
	// MaxAge caps the absolute lifetime without sliding renewal, defaulting to two hours. MaxAge 限制绝对有效期，默认两小时，不滑动续期。
	MaxAge time.Duration
}

// sessionBackend keeps local authentication separate from protocol credentials. sessionBackend 将本地认证会话与协议凭证分开管理。
type sessionBackend struct {
	options           SessionBackendOptions
	independentCenter bool       // Restrict raw UUIDs to the dedicated HTTP center. 仅独立部署的模式三中心使用原始 UUID。
	mu                sync.Mutex // Serialize local generation initialization and grant marker updates. 实例内串行初始化账号版本和更新撤销标记。
}

// sessionRecord excludes the bearer token through SessionInfo's JSON tag. sessionRecord 通过 SessionInfo 的 JSON 标签排除私有令牌。
type sessionRecord struct {
	SessionInfo
	// Generation binds this session to the account's current login period. Generation 将会话绑定到账号当前版本。
	Generation string
}

// NewSessionBackend builds a storage-backed session provider without registering an Auth or opening a connection. NewSessionBackend 使用已有存储构建会话后端，不注册 Auth 或建立连接。
func NewSessionBackend(options SessionBackendOptions) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	return &sessionBackend{options: options}, nil
}

// prepare applies common namespace and lifetime rules to a private copy. prepare 在配置副本中统一校验会话命名空间和有效期。
func (options *SessionBackendOptions) prepare() error {
	if options.Storage == nil {
		return configError("Sessions.Storage", "a session store is required", nil)
	}
	if options.Namespace == "" {
		options.Namespace = "default"
	}
	if !utf8.ValidString(options.Namespace) || hasConfigWhitespace(options.Namespace) {
		return configError("Sessions.Namespace", "requires valid UTF-8 without whitespace or controls", nil)
	}
	if options.MaxAge < 0 {
		return configError("Sessions.MaxAge", "must not be negative", nil)
	}
	if options.MaxAge == 0 {
		options.MaxAge = 2 * time.Hour
	}
	return nil
}

// key hides raw tokens and account identifiers from storage keys. key 避免存储键暴露原始令牌和账号标识。
func (b *sessionBackend) key(kind, id string) string {
	return b.prefix(kind) + sessionDigest(id)
}

// prefix separates session records and account versions. prefix 区分会话与账号版本记录。
func (b *sessionBackend) prefix(kind string) string {
	if b.independentCenter {
		return "dtoken:sso:http:center:v1:" + b.options.Namespace + ":" + kind + ":"
	}
	return "dtoken:sso:session:" + b.options.Namespace + ":" + kind + ":"
}

// sessionDigest reuses the private token's storage lookup digest as a non-bearer session reference. sessionDigest 复用私有令牌的存储索引摘要作为非凭据会话标识。
func sessionDigest(id string) string {
	digest := sha256.Sum256([]byte(id))
	return hex.EncodeToString(digest[:])
}

// generation initializes a fresh account marker only during login. generation 仅在登录时初始化新的账号版本。
func (b *sessionBackend) generation(ctx context.Context, loginID string, create bool) (string, error) {
	store := b.options.Storage
	key := b.key("account", loginID)
	atomic, ok := store.(contract.AtomicStorage)
	if create {
		if ok {
			version := rand.Text()
			stored, err := atomic.SetIfAbsent(ctx, key, version, 0)
			if err != nil {
				return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
			}
			if stored {
				return version, nil
			}
		} else {
			b.mu.Lock()
			defer b.mu.Unlock()
		}
	}

	raw, err := store.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if raw != nil {
		data, err := toBytes(raw)
		if err != nil || len(data) == 0 {
			return "", ErrTypeConvert
		}
		return string(data), nil
	}
	if !create {
		return "", nil
	}
	if ok {
		return "", ErrSessionRevoked
	}

	// A missing marker invalidates old sessions even after the next login. 版本缺失时旧会话失效，再次登录也不会恢复。
	if err := ctx.Err(); err != nil {
		return "", err
	}
	version := rand.Text()
	if err := store.Set(ctx, key, version, 0); err != nil {
		return "", fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return version, nil
}

// loginCleanupContext keeps request values but bounds cleanup independently of browser cancellation. loginCleanupContext 保留请求上下文值，为清理设置独立于浏览器取消的超时。
func loginCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
}

// discardUnpublishedSession removes only the newly issued token. Storage TTL remains the fallback. discardUnpublishedSession 仅清理本次新签发的令牌，失败时由存储 TTL 兜底。
func discardUnpublishedSession(ctx context.Context, sessions SessionBackend, token string) {
	cleanup, cancel := loginCleanupContext(ctx)
	defer cancel()
	_ = sessions.Revoke(cleanup, SessionRevoke{Scope: RevokeSessionToken, Token: token})
}

// checkSessionWrite handles cancellation or expiry after a successful write, before Create returns a token. checkSessionWrite 处理写入成功后、Create 返回令牌前的取消或过期。
func checkSessionWrite(ctx context.Context, sessions SessionBackend, token string, deadline time.Time) error {
	err := ctx.Err()
	if err == nil && !time.Now().Before(deadline) {
		err = ErrRequestExpired
	}
	if err != nil {
		discardUnpublishedSession(ctx, sessions, token)
	}
	return err
}

// Create issues a new terminal token for a verified login or a trusted application grant. Create 为已认证的登录或可信的应用授权签发新终端令牌。
func (b *sessionBackend) Create(ctx context.Context, request SessionCreate) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request.LoginID == "" {
		return nil, ErrUserIDEmpty
	}
	if !utf8.ValidString(request.LoginID) || !utf8.ValidString(request.ClientID) || hasConfigWhitespace(request.ClientID) {
		return nil, ErrInvalidRequest
	}

	info := SessionInfo{LoginID: request.LoginID, Namespace: b.options.Namespace, ExpiresAt: request.ExpiresAt}
	if !b.independentCenter {
		info.DeviceID = rand.Text()
	}

	// Center logins have no grant, while child sessions must name the authorized application. 中心登录不带授权，子会话必须指定获授权的应用。
	if request.Grant != nil {
		grant := *request.Grant
		if b.independentCenter || request.ClientID == "" || grant.ClientID != request.ClientID || grant.CenterID == "" || grant.CenterSessionID == "" ||
			!utf8.ValidString(grant.CenterID) || !utf8.ValidString(grant.CenterSessionID) {
			return nil, ErrInvalidRequest
		}
		info.Grant = &grant
		if err := b.checkGrant(ctx, &grant); err != nil {
			return nil, err
		}
	} else if request.ClientID != "" {
		return nil, ErrInvalidRequest
	}

	now := time.Now()
	deadline := info.deadline()
	if limit := now.Add(b.options.MaxAge); deadline.IsZero() || limit.Before(deadline) {
		deadline = limit
	}
	if !now.Before(deadline) {
		return nil, ErrRequestExpired
	}
	info.ExpiresAt = deadline

	version, err := b.generation(ctx, info.LoginID, true)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(sessionRecord{SessionInfo: info, Generation: version})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerializeFailed, err)
	}

	// Nonpositive TTL means persistent storage, so recheck after the account lookup. 非正 TTL 会永久保存，查询账号后需要再次检查期限。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ttl := time.Until(deadline)
	if ttl <= 0 {
		return nil, ErrRequestExpired
	}
	if b.independentCenter {
		token, err := uuid.NewRandom()
		if err != nil {
			return nil, fmt.Errorf("generate center UUID: %w", err)
		}
		info.Token = token.String()
	} else {
		info.Token = rand.Text()
	}
	if err := b.options.Storage.Set(ctx, b.key("token", info.Token), string(data), ttl); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}

	// A signed logout may arrive during the local write. Do not return the revoked terminal. 本地写入期间可能收到签名注销通知，不能返回已撤销的终端。
	if info.Grant != nil && info.Grant.Independent {
		if err := b.checkGrant(ctx, info.Grant); err != nil {
			discardUnpublishedSession(ctx, b, info.Token)
			return nil, err
		}
	}
	if err := checkSessionWrite(ctx, b, info.Token, deadline); err != nil {
		return nil, err
	}
	if info.Grant == nil {
		info.CenterSessionID = sessionDigest(info.Token)
	}
	return &info, nil
}

// Resolve checks the stored deadline and account generation without renewing either. Resolve 校验记录期限和账号版本，不续期。
func (b *sessionBackend) Resolve(ctx context.Context, token string) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if token == "" || b.independentCenter && !validSharedToken(token) {
		return nil, nil
	}
	info, err := b.resolveSession(ctx, sessionDigest(token))
	if info != nil {
		info.Token = token
	}
	return info, err
}

// ResolveCenterSession verifies a shared login without returning its bearer token. ResolveCenterSession 校验共享登录且不返回中心令牌。
func (b *sessionBackend) ResolveCenterSession(ctx context.Context, id string) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(id) != sha256.Size*2 {
		return nil, nil
	}
	if _, err := hex.DecodeString(id); err != nil {
		return nil, nil
	}
	info, err := b.resolveSession(ctx, id)
	if info != nil && info.Grant != nil {
		return nil, nil
	}
	return info, err
}

// resolveSession applies identical expiry and revocation checks for both lookup paths. resolveSession 为两种查询应用相同的过期与撤销规则。
func (b *sessionBackend) resolveSession(ctx context.Context, id string) (*SessionInfo, error) {
	raw, err := b.options.Storage.Get(ctx, b.prefix("token")+id)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, nil
	}
	data, err := toBytes(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTypeConvert, err)
	}
	var record sessionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerializeFailed, err)
	}
	if record.LoginID == "" || record.Namespace != b.options.Namespace || record.Generation == "" || record.ExpiresAt.IsZero() {
		return nil, ErrSerializeFailed
	}

	version, err := b.generation(ctx, record.LoginID, false)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if version != record.Generation || !time.Now().Before(record.deadline()) {
		return nil, nil
	}
	if record.Grant == nil {
		record.CenterSessionID = id
	} else if err := b.checkGrant(ctx, record.Grant); err != nil {
		if err == ErrSessionRevoked {
			return nil, nil
		}
		return nil, err
	}
	return &record.SessionInfo, nil
}

// Revoke removes a single token or the account generation without scanning sessions. Revoke 删除单个令牌或账号版本，无需扫描会话。
func (b *sessionBackend) Revoke(ctx context.Context, request SessionRevoke) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var key string
	switch request.Scope {
	case RevokeSessionToken:
		if request.Token == "" || request.LoginID != "" {
			return ErrInvalidRequest
		}
		key = b.key("token", request.Token)
	case RevokeSessionAccount:
		if request.LoginID == "" || request.Token != "" {
			return ErrInvalidRequest
		}
		key = b.key("account", request.LoginID)
	default:
		return ErrInvalidRequest
	}
	if err := b.options.Storage.Delete(ctx, key); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return ctx.Err()
}

// grantKey isolates a login lifecycle from later logins and other applications. grantKey 按应用和中心登录生命周期隔离撤销标记。
func (b *sessionBackend) grantKey(g SessionGrant) string {
	return b.prefix("revoked-grant:v1") + sessionDigest(g.ClientID) + ":" + sessionDigest(g.CenterID) + ":" + sessionDigest(g.CenterSessionID)
}

// checkGrant keeps independent sessions offline between login and logout. checkGrant 在本地检查独立会话的撤销状态。
func (b *sessionBackend) checkGrant(ctx context.Context, grant *SessionGrant) error {
	if !grant.Independent {
		return nil
	}
	marker, err := b.options.Storage.Get(ctx, b.grantKey(*grant))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if marker != nil {
		return ErrSessionRevoked
	}
	return ctx.Err()
}

// RevokeGrant records delivery even when the login response is still in transit. RevokeGrant 即使登录响应尚在传输也记录撤销通知。
func (b *sessionBackend) RevokeGrant(ctx context.Context, grant SessionGrant) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !grant.Independent || grant.CenterID == "" || grant.ClientID == "" || grant.CenterSessionID == "" {
		return ErrInvalidRequest
	}
	// A late retry must not shorten an earlier revocation for the same login. 迟到的重试不能缩短同一次登录已有的撤销期限。
	b.mu.Lock()
	defer b.mu.Unlock()
	key := b.grantKey(grant)
	store := b.options.Storage
	conditional, ok := store.(bindingStorage)
	// A fresh value lets other replicas detect an extension between their TTL read and write. 新值让其他副本能够识别读取期限后发生的延期。
	marker := rand.Text()
	for attempt := 0; attempt < bindingWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var ttl time.Duration
		var expected []byte
		if !grant.ExpiresAt.IsZero() {
			ttl = time.Until(grant.ExpiresAt)
			if ttl <= 0 {
				return nil
			}
			if ok {
				var err error
				expected, err = readBindingBytes(ctx, store, key)
				if err != nil {
					return err
				}
			}
			remaining, err := store.TTL(ctx, key)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
			}
			if remaining == contract.TTLNoExpire || remaining >= ttl {
				return ctx.Err()
			}
		}
		// A permanent marker can always replace a shorter one. 永久标记可直接覆盖短期标记。
		if !ok || grant.ExpiresAt.IsZero() {
			if err := store.Set(ctx, key, marker, ttl); err != nil {
				return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
			}
			return ctx.Err()
		}
		written, err := conditional.CompareAndSwapBytes(ctx, key, expected, []byte(marker), ttl)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if written {
			return ctx.Err()
		}
	}
	return fmt.Errorf("%w: grant revocation write conflict", ErrStorageUnavailable)
}
