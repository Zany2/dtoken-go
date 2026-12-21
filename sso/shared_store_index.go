package sso

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// storeTerminal contains only digests, never a browser credential. storeTerminal 仅保存摘要，不保存浏览器凭据。
type storeTerminal struct {
	// Client identifies the application namespace. Client 标识应用命名空间。
	Client string
	// Token identifies one application login. Token 标识一次应用登录。
	Token string
}

// storeIndex tracks all application tokens for one center login. storeIndex 跟踪一次中心登录下的全部应用令牌。
type storeIndex struct {
	// Closed prevents new registrations during logout and allows failed deletions to be retried. Closed 在退出期间阻止新登记，并允许重试失败的删除。
	Closed bool
	// Tokens includes concurrent callbacks for the same application. Tokens 覆盖同一应用的并发回调。
	Tokens []storeTerminal
}

// appPrefix scopes token keys to one application. appPrefix 将令牌键限定在单个应用内。
func (b *uuidSessionBackend) appPrefix(clientDigest string) string {
	return "dtoken:sso:store:v2:app:" + b.options.Namespace + ":" + clientDigest + ":token:"
}

// createTerminal limits the application mapping to the remaining center lifetime before publishing its cookie. createTerminal 在发布 Cookie 前将应用映射期限限制在中心剩余期限内。
func (b *uuidSessionBackend) createTerminal(ctx context.Context, info *SessionInfo, token, id string, deadline time.Time) (*SessionInfo, error) {
	grant := info.Grant
	start := time.Now()
	if err := checkCenterGrant(ctx, b, grant, b.clientID, info.LoginID); err != nil {
		return nil, err
	}
	remaining, err := b.options.Storage.TTL(ctx, b.centerPrefix+grant.CenterSessionID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}

	// Redis reports milliseconds. Count lookup time against the child lifetime. Redis 按毫秒返回期限，读取耗时也从应用期限扣除。
	if remaining <= time.Millisecond {
		return nil, ErrSessionRevoked
	}
	if limit := start.Add(remaining - time.Millisecond); limit.Before(deadline) {
		deadline = limit
	}

	key := b.tokenPrefix + id
	ttl := time.Until(deadline)
	if ttl <= 0 {
		return nil, ErrRequestExpired
	}
	if err := b.options.Storage.Set(ctx, key+":center", grant.CenterSessionID, ttl); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}

	// Relative TTL starts at the store. Budget for transport and shorten a delayed write before exposing the token. 相对期限从存储写入时起算，预留传输时间，慢写入须在发放令牌前缩短期限。
	var expiresAt time.Time
	for attempt := 0; attempt < 2; attempt++ {
		issued := time.Now()
		ttl = deadline.Sub(issued) - max(time.Millisecond, issued.Sub(start))
		if ttl < time.Millisecond {
			break
		}
		if err := b.options.Storage.Set(ctx, key, info.LoginID, ttl); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if !time.Now().Add(ttl).After(deadline) {
			expiresAt = issued.Add(ttl)
			break
		}
	}
	if expiresAt.IsZero() {
		_ = b.options.Storage.Delete(ctx, key, key+":center")
		return nil, ErrRequestExpired
	}

	// Register after both writes so a concurrent logout either deletes them or rejects registration. 两条记录写入后再登记，并发退出会删除已登记记录或拒绝新登记。
	ref := storeTerminal{Client: sessionDigest(b.clientID), Token: id}
	err = b.updateStoreIndex(ctx, grant.CenterSessionID, func(index *storeIndex) error {
		if index.Closed {
			return ErrSessionRevoked
		}
		index.Tokens = append(index.Tokens, ref)
		return nil
	})
	if err == nil && !time.Now().Before(expiresAt) {
		err = ErrRequestExpired
	}
	if err != nil {
		_ = b.options.Storage.Delete(ctx, key, key+":center")
		return nil, err
	}
	info.Token, info.ExpiresAt = token, expiresAt
	return info, nil
}

// updateStoreIndex retries conflicting writes without recreating an expired or revoked index. updateStoreIndex 仅重试冲突写入，禁止重建已过期或已撤销的索引。
func (b *uuidSessionBackend) updateStoreIndex(ctx context.Context, centerID string, change func(*storeIndex) error) error {
	store := b.options.Storage
	conditional, ok := store.(bindingStorage)
	if !ok {
		b.indexMu.Lock()
		defer b.indexMu.Unlock()
	}
	key := b.centerPrefix + centerID + ":apps"
	for attempt := 0; attempt < bindingWriteAttempts; attempt++ {
		raw, err := readBindingBytes(ctx, store, key)
		if err != nil {
			return err
		}
		if raw == nil {
			return ErrSessionRevoked
		}
		var index storeIndex
		if err := json.Unmarshal(raw, &index); err != nil {
			return ErrSerializeFailed
		}
		if err := change(&index); err != nil {
			return err
		}
		next, err := json.Marshal(index)
		if err != nil {
			return ErrSerializeFailed
		}
		ttl, err := store.TTL(ctx, key)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if ttl <= 0 {
			return ErrSessionRevoked
		}
		if !ok {
			if err := store.Set(ctx, key, next, ttl); err != nil {
				return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
			}
			return nil
		}
		swapped, err := conditional.CompareAndSwapBytes(ctx, key, raw, next, ttl)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if swapped {
			return nil
		}
	}
	return fmt.Errorf("%w: browser session index write conflict", ErrStorageUnavailable)
}

// revokeStoreToken removes a local mapping or closes the browser index before deleting its members. revokeStoreToken 删除本地映射，或先关闭浏览器索引再删除全部关联。
func (b *uuidSessionBackend) revokeStoreToken(ctx context.Context, id string) error {
	store := b.options.Storage
	key := b.tokenPrefix + id
	if b.clientID != "" {
		centerID, err := b.read(ctx, key+":center")
		if err != nil {
			return err
		}
		if err := store.Delete(ctx, key, key+":center"); err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if centerID == "" {
			return nil
		}
		if !validSharedDigest(centerID) {
			return ErrSerializeFailed
		}
		ref := storeTerminal{Client: sessionDigest(b.clientID), Token: id}
		err = b.updateStoreIndex(ctx, centerID, func(index *storeIndex) error {
			index.Tokens = slices.DeleteFunc(index.Tokens, func(v storeTerminal) bool { return v == ref })
			return nil
		})
		if err == ErrSessionRevoked {
			return nil
		}
		return err
	}

	var keys []string
	err := b.updateStoreIndex(ctx, id, func(index *storeIndex) error {
		index.Closed = true
		keys = keys[:0]
		for _, ref := range index.Tokens {
			if !validSharedDigest(ref.Client) || !validSharedDigest(ref.Token) {
				return ErrSerializeFailed
			}
			appKey := b.appPrefix(ref.Client) + ref.Token
			keys = append(keys, appKey, appKey+":center")
		}
		return nil
	})
	if err == ErrSessionRevoked {
		if active, readErr := b.read(ctx, key); readErr != nil || active == "" {
			return readErr
		}
		return fmt.Errorf("%w: missing browser session index", ErrStorageUnavailable)
	}
	if err != nil {
		return err
	}
	if len(keys) != 0 {
		if err := store.Delete(ctx, keys...); err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
	}
	if err := store.Delete(ctx, key, key+":apps"); err != nil {
		return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	return ctx.Err()
}
