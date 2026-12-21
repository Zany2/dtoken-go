package sso

import (
	"context"
	"fmt"
	"time"

	"github.com/Zany2/dtoken-go/contract"
)

const bindingWriteAttempts = 16 // Bound contention without retrying storage failures. 限制并发冲突重试次数，不重试存储故障。

// bindingStorage conditionally replaces a binding index or revocation marker. bindingStorage 按原值条件替换绑定索引或撤销标记。
type bindingStorage interface {
	// Nil expected denotes absence. Nil next deletes the matching key. expected 为 nil 表示键不存在，next 为 nil 表示删除匹配的键。
	CompareAndSwapBytes(ctx context.Context, key string, expected, next []byte, expiration time.Duration) (bool, error)
}

// readBindingBytes preserves the difference between a missing key and a stored value. readBindingBytes 区分缺失的键和已有值。
func readBindingBytes(ctx context.Context, store contract.Storage, key string) ([]byte, error) {
	value, err := store.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
	}
	if value == nil {
		return nil, nil
	}
	data, err := toBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTypeConvert, err)
	}
	return data, nil
}

// updateClientSessions retries only index conflicts, never notification or authorization hooks. updateClientSessions 仅在索引冲突时重试，不重复通知或授权钩子。
func (s *Server) updateClientSessions(ctx context.Context, loginID string, change func([]ClientSession) ([]ClientSession, bool, error)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.clientSessionMu.Lock()
	defer s.clientSessionMu.Unlock()

	store, conditional := s.storage.(bindingStorage)
	for attempt := 0; attempt < bindingWriteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, raw, err := s.readClientSessions(ctx, loginID)
		if err != nil {
			return err
		}
		next, changed, err := change(current)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !changed || raw == nil && len(next) == 0 {
			return nil
		}
		if !conditional {
			return s.writeClientSessions(ctx, loginID, next)
		}

		data, ttl, err := s.encodeClientSessions(next)
		if err != nil {
			return err
		}
		ok, err := store.CompareAndSwapBytes(ctx, s.getClientSessionIndexKey(loginID), raw, data, ttl)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrStorageUnavailable, err)
		}
		if ok {
			return nil
		}
	}
	return fmt.Errorf("%w: client session index write conflict", ErrStorageUnavailable)
}

// checkBindingLimit counts distinct applications across all active logins. checkBindingLimit 跨有效登录按应用去重计算登记上限。
func checkBindingLimit(sessions []ClientSession, clientID string, limit int) error {
	if limit <= 0 {
		return nil
	}
	clients := make(map[string]struct{})
	for _, session := range sessions {
		if session.ClientID == clientID {
			return nil
		}
		clients[session.ClientID] = struct{}{}
	}
	if len(clients) >= limit {
		return ErrClientSessionLimit
	}
	return nil
}

// saveClientSession rechecks capacity on the exact snapshot being updated. saveClientSession 在实际提交的索引快照上复查容量。
func (s *Server) saveClientSession(ctx context.Context, session *ClientSession, limit int) error {
	original := *session
	return s.updateClientSessions(ctx, original.LoginID, func(sessions []ClientSession) ([]ClientSession, bool, error) {
		if err := checkBindingLimit(sessions, original.ClientID, limit); err != nil {
			return nil, false, err
		}
		*session = original
		for i, old := range sessions {
			if old.ClientID != original.ClientID || old.CenterSessionID != original.CenterSessionID {
				continue
			}
			session.CreateTime = old.CreateTime
			// An earlier request can commit last after a conflict. 较早发起的请求可能在冲突后最后提交。
			session.UpdateTime = max(old.UpdateTime, original.UpdateTime)

			// A shorter reissue must not release an earlier terminal from logout. 较短的再次授权不得缩短旧终端的注销保护期。
			if old.GrantExpiresAt.IsZero() || !original.GrantExpiresAt.IsZero() && old.GrantExpiresAt.After(original.GrantExpiresAt) {
				session.GrantExpiresAt = old.GrantExpiresAt
			}
			sessions[i] = *session
			return sessions, true, nil
		}
		return append(sessions, *session), true, nil
	})
}
