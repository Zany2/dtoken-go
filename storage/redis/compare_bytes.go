package redis

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// CompareAndSwapBytes replaces a matching byte value. Nil expected means absent and nil next deletes. CompareAndSwapBytes 匹配字节值后替换，expected 为 nil 表示键不存在，next 为 nil 表示删除。
func (s *Storage) CompareAndSwapBytes(ctx context.Context, key string, expected, next []byte, expiration time.Duration) (bool, error) {
	if err := s.ensureReady(); err != nil {
		return false, err
	}
	if expected == nil && next != nil {
		return s.SetIfAbsent(ctx, key, next, expiration)
	}
	ctx, cancel := s.withOperationTimeout(ctx)
	defer cancel()

	// The caller must recompute the replacement after a conflict. 发生冲突后由调用方重新计算写入值。
	err := s.client.Watch(ctx, func(tx *redis.Tx) error {
		current, err := tx.Get(ctx, key).Bytes()
		if err != nil && !errors.Is(err, redis.Nil) {
			return err
		}
		if (expected == nil) != errors.Is(err, redis.Nil) || !bytes.Equal(current, expected) {
			return redis.TxFailedErr
		}
		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			if next == nil {
				pipe.Del(ctx, key)
			} else {
				pipe.Set(ctx, key, next, normalizeSetExpiration(expiration))
			}
			return nil
		})
		return err
	}, key)
	if errors.Is(err, redis.TxFailedErr) {
		return false, nil
	}
	return err == nil, err
}
