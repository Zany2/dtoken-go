package sso

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	dtoken "github.com/Zany2/dtoken-go"
	"github.com/google/uuid"
)

// independentBackend keeps application UUIDs and logout links private to one HTTP client. independentBackend 按模式三应用隔离本域 UUID 和注销关联。
type independentBackend struct {
	auth     *authBackend // Optional application engine. 可选的应用认证引擎。
	clientID string
	prefix   string
	markers  sessionBackend // Reuse the grant deadline and retry rules. 复用授权撤销期限及重试规则。
	index    bindingStorage // Ordinary stores check the marker on every read. 普通存储每次读取时检查撤销标记。
}

// independentRecord stores only the identity, logout link and absolute deadlines. independentRecord 仅保存身份、注销关联和绝对期限。
type independentRecord struct {
	// LoginID is the mapped application subject. LoginID 为本地账号。
	LoginID string `json:"id"`
	// CenterID is the original subject for notifications and profiles. CenterID 为通知和资料查询使用的中心账号。
	CenterID string `json:"center"`
	// Link identifies the center login without storing its token. Link 标识中心登录，不保存中心令牌。
	Link string `json:"link"`
	// Deadline limits the local session even if storage cleanup lags. Deadline 在存储延迟清理时仍限制本地会话期限。
	Deadline time.Time `json:"until"`
	// GrantDeadline preserves the center grant's original deadline. GrantDeadline 保留中心授权原始截止时间。
	GrantDeadline time.Time `json:"grantUntil,omitzero"`
}

// NewIndependentBackend creates a local pattern-three UUID backend for one registered application. NewIndependentBackend 为一个登记应用创建模式三本地 UUID 会话后端。
func NewIndependentBackend(options SessionBackendOptions, clientID string) (SessionBackend, error) {
	return newIndependentBackend(options, clientID, nil)
}

// NewIndependentAuthBackend binds one HTTP application to its own caller-managed Auth. NewIndependentAuthBackend 为模式三应用绑定由调用方管理的独立 Auth。
func NewIndependentAuthBackend(auth *dtoken.Auth, clientID string) (SessionBackend, error) {
	engine, err := newAuthBackend(auth, 0, DeploymentHTTP)
	if err != nil {
		return nil, err
	}
	cfg := engine.manager.GetConfig()
	return newIndependentBackend(SessionBackendOptions{
		Storage: engine.manager.GetStorage(), MaxAge: engine.maxAge,
		Namespace: "auth:" + sessionDigest(cfg.KeyPrefix+"\x00"+cfg.AuthType),
	}, clientID, engine)
}

// newIndependentBackend isolates local login links by application. newIndependentBackend 按应用隔离本地登录关联。
func newIndependentBackend(options SessionBackendOptions, clientID string, engine *authBackend) (SessionBackend, error) {
	if err := options.prepare(); err != nil {
		return nil, err
	}
	if clientID == "" || clientID == ClientAnonymous || clientID == ClientWildcard || !utf8.ValidString(clientID) || hasConfigWhitespace(clientID) {
		return nil, configError("Sessions.ClientID", "requires a named HTTP application", ErrClientOrClientIDEmpty)
	}
	index, _ := options.Storage.(bindingStorage)
	return &independentBackend{
		auth:     engine,
		clientID: clientID, prefix: "dtoken:sso:http:app:v1:" + options.Namespace + ":" + sessionDigest(clientID) + ":",
		markers: sessionBackend{options: options}, index: index,
	}, nil
}

// grantDeviceID groups terminals for one center login even when subjects are mapped locally. grantDeviceID 在账号映射后仍按中心单次登录归组终端。
func grantDeviceID(grant SessionGrant) string {
	return sessionDigest(sessionDigest(grant.CenterID) + sessionDigest(grant.CenterSessionID))
}

// Create joins a verified grant before making the new token available to the browser. Create 在向浏览器返回新令牌前登记已验证的授权关联。
func (b *independentBackend) Create(ctx context.Context, request SessionCreate) (*SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request.LoginID == "" {
		return nil, ErrUserIDEmpty
	}
	g := request.Grant
	if !utf8.ValidString(request.LoginID) || request.ClientID != b.clientID || g == nil || !g.Independent ||
		g.ClientID != b.clientID || g.CenterID == "" || g.CenterSessionID == "" ||
		!utf8.ValidString(g.CenterID) || !utf8.ValidString(g.CenterSessionID) {
		return nil, ErrInvalidRequest
	}
	opts := b.markers.options
	grant := *g
	info := &SessionInfo{LoginID: request.LoginID, Namespace: opts.Namespace, Grant: &grant, ExpiresAt: request.ExpiresAt}
	deadline := info.deadline()
	if limit := time.Now().Add(opts.MaxAge); deadline.IsZero() || deadline.After(limit) {
		deadline = limit
	}
	info.ExpiresAt = deadline
	if err := b.markers.checkGrant(ctx, &grant); err != nil {
		return nil, err
	}

	token, err := uuid.NewRandom()
	if err != nil {
		return nil, fmt.Errorf("generate application UUID: %w", err)
	}
	info.Token = token.String()
	digest := sessionDigest(info.Token)
	data, err := json.Marshal(independentRecord{
		LoginID: info.LoginID, CenterID: grant.CenterID, Link: grant.CenterSessionID, Deadline: deadline, GrantDeadline: grant.ExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerializeFailed, err)
	}
	registered := false
	if b.auth != nil {
		info.Namespace = b.auth.namespace
		info.Device, info.DeviceID = "sso:"+b.clientID, grantDeviceID(grant)
		if err := b.auth.login(ctx, info); err != nil {
			return nil, err
		}

		// The binding may not exist yet or may already be revoked. Clean up the engine directly. 关联可能尚未写入或已经撤销，失败时直接清理引擎。
		defer func() {
			if !registered {
				cleanup, cancel := loginCleanupContext(ctx)
				defer cancel()
				_ = b.revokeToken(cleanup, info.Token, info)
			}
		}()
	}
	ttl := time.Until(deadline)
	if ttl <= 0 {
		return nil, ErrRequestExpired
	}
	if err := opts.Storage.Set(ctx, b.prefix+"token:"+digest, string(data), ttl); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}

	// A logout either sees the indexed token or wins the final marker check. 注销要么读到已登记的令牌，要么由最后的撤销检查拦截。
	if b.auth != nil {
		// Index local subjects, never bearer tokens. 索引仅保存本地账号，不保存可登录的令牌。
		err = b.updateLinks(ctx, grant, info.LoginID, deadline)
	} else if b.index != nil {
		err = b.updateLinks(ctx, grant, digest, deadline)
	}
	if err == nil {
		err = b.markers.checkGrant(ctx, &grant)
	}
	if err == nil && !time.Now().Before(deadline) {
		err = ErrRequestExpired
	}
	if err != nil {
		if b.auth == nil {
			discardUnpublishedSession(ctx, b, info.Token)
		}
		return nil, err
	}
	registered = true
	return info, nil
}

// Resolve checks the application binding and any engine policy without contacting the center. Resolve 在本地检查应用关联及引擎登录状态，无需请求中心。
func (b *independentBackend) Resolve(ctx context.Context, token string) (*SessionInfo, error) {
	if !validSharedToken(token) || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	opts := b.markers.options
	data, err := readBindingBytes(ctx, opts.Storage, b.prefix+"token:"+sessionDigest(token))
	if err != nil {
		return nil, err
	}
	if data == nil || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var record independentRecord
	if !utf8.Valid(data) || json.Unmarshal(data, &record) != nil || record.LoginID == "" || record.CenterID == "" ||
		record.Link == "" || record.Deadline.IsZero() {
		return nil, ErrSerializeFailed
	}
	grant := &SessionGrant{Independent: true, ClientID: b.clientID, CenterID: record.CenterID,
		CenterSessionID: record.Link, ExpiresAt: record.GrantDeadline}
	info := &SessionInfo{Token: token, LoginID: record.LoginID, Namespace: opts.Namespace, Grant: grant, ExpiresAt: record.Deadline}
	if !time.Now().Before(info.deadline()) {
		return nil, nil
	}
	if b.auth != nil {
		id, err := b.auth.resolveLoginID(ctx, token)
		if err != nil || id != info.LoginID {
			return nil, err
		}
		info.Namespace = b.auth.namespace
		info.Device, info.DeviceID = "sso:"+b.clientID, grantDeviceID(*grant)
	}
	if b.index == nil {
		if err := b.markers.checkGrant(ctx, grant); err != nil {
			if err == ErrSessionRevoked {
				return nil, nil
			}
			return nil, err
		}
	}
	return info, nil
}

// Revoke deletes one local token. Account-wide logout arrives as per-login notifications. Revoke 删除单个本地令牌，账号注销由逐次登录通知完成。
func (b *independentBackend) Revoke(ctx context.Context, request SessionRevoke) error {
	if request.Scope != RevokeSessionToken {
		return ErrLogoutScopeUnsupported
	}
	if request.LoginID != "" || !validSharedToken(request.Token) {
		return ErrInvalidRequest
	}
	var info *SessionInfo
	if b.index != nil || b.auth != nil {
		var err error
		info, err = b.Resolve(ctx, request.Token)
		if err != nil {
			return err
		}
	}
	return b.revokeToken(ctx, request.Token, info)
}

// revokeToken removes the token before detaching it from the logout index. revokeToken 先删除令牌，再从注销索引中移除摘要。
func (b *independentBackend) revokeToken(ctx context.Context, token string, info *SessionInfo) error {
	// One browser may still have other terminals for this grant. Keep its subject link until grant logout or expiry. 同一授权可能仍有其他终端，账号关联保留到授权注销或过期。
	if b.auth != nil && info != nil {
		if err := b.auth.Revoke(ctx, SessionRevoke{Scope: RevokeSessionToken, Token: token}); err != nil {
			return err
		}
	}
	digest := sessionDigest(token)
	if err := b.markers.options.Storage.Delete(ctx, b.prefix+"token:"+digest); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if b.auth == nil && b.index != nil && info != nil {
		return b.updateLinks(ctx, *info.Grant, digest, time.Time{})
	}
	return ctx.Err()
}

// RevokeGrant blocks late callbacks before removing existing sessions, including on retries. RevokeGrant 先阻止延迟回调，再清除已有会话，重试时也执行清理。
func (b *independentBackend) RevokeGrant(ctx context.Context, grant SessionGrant) error {
	if grant.ClientID != b.clientID {
		return ErrClientMismatch
	}
	if err := b.markers.RevokeGrant(ctx, grant); err != nil || (b.index == nil && b.auth == nil) {
		return err
	}
	return b.updateLinks(ctx, grant, "", time.Time{})
}

// updateLinks tracks token digests or engine subjects and drains the grant for an empty member. updateLinks 维护令牌摘要或引擎账号，成员为空时撤销整次授权。
func (b *independentBackend) updateLinks(ctx context.Context, grant SessionGrant, member string, deadline time.Time) error {
	// Logout already recorded the marker. Never hold the registration lock across synchronous engine listeners. 注销已写入撤销标记，调用引擎同步监听器期间不能持有登记锁。
	if b.index == nil && member != "" {
		b.markers.mu.Lock()
		defer b.markers.mu.Unlock()

		// A registration waiting for the marker lock must not recreate a drained index. 等待锁期间授权可能已撤销，避免重新写回已清理的索引。
		if err := b.markers.checkGrant(ctx, &grant); err != nil {
			return err
		}
	}
	store := b.markers.options.Storage
	key := b.prefix + "links:" + sessionDigest(grant.CenterID) + ":" + sessionDigest(grant.CenterSessionID)
	for attempt := 0; attempt < bindingWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := readBindingBytes(ctx, store, key)
		if err != nil {
			return err
		}
		links := make(map[string]time.Time)
		if raw != nil && (json.Unmarshal(raw, &links) != nil || links == nil) {
			return ErrSerializeFailed
		}
		if member != "" {
			if deadline.IsZero() {
				if _, exists := links[member]; !exists {
					return nil
				}
				delete(links, member)
			} else if deadline.After(links[member]) {
				links[member] = deadline
			}
		}
		var next []byte
		var ttl time.Duration
		now := time.Now()
		if !deadline.IsZero() && !now.Before(deadline) {
			return ErrRequestExpired
		}
		var last time.Time
		for id, until := range links {
			if id == "" || (b.auth == nil && !validSharedDigest(id)) || until.IsZero() {
				return ErrSerializeFailed
			}
			if member == "" {
				if b.auth != nil {
					if err := b.auth.manager.LogoutByDeviceAndDeviceID(ctx, id, "sso:"+b.clientID, grantDeviceID(grant)); err != nil {
						return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
					}
					continue
				}
				// Individual deletes work across Redis cluster slots and can be retried. 逐键删除兼容 Redis 集群不同槽位并允许重试。
				if err := store.Delete(ctx, b.prefix+"token:"+id); err != nil {
					return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
				}
			} else if !now.Before(until) {
				delete(links, id)
			} else if last.Before(until) {
				last = until
			}
		}
		if member != "" && len(links) != 0 {
			next, err = json.Marshal(links)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrSerializeFailed, err)
			}
			ttl = time.Until(last)
			if ttl <= 0 {
				return ErrRequestExpired
			}
			// Keep the index through storage TTL rounding at the last local deadline. 为存储 TTL 取整保留余量，索引不得早于最后的本地会话失效。
			if ttl < time.Duration(1<<63-1)-time.Second {
				ttl += time.Second
			}
		} else if raw == nil {
			return nil
		}
		written := true
		switch {
		case b.index != nil:
			written, err = b.index.CompareAndSwapBytes(ctx, key, raw, next, ttl)
		case next == nil:
			err = store.Delete(ctx, key)
		default:
			err = store.Set(ctx, key, string(next), ttl)
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if written {
			return ctx.Err()
		}
	}
	return fmt.Errorf("%w: independent login index write conflict", ErrStorageUnavailable)
}
