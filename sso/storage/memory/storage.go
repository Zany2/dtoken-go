// @Author daixk 2026/05/29
package memory

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// Storage is the built-in in-memory SSO storage. Storage 是 SSO 内置内存存储。
type Storage struct {
	mu          sync.RWMutex
	values      map[string]item
	nextCleanup time.Time // nextCleanup limits expiration scans during writes. nextCleanup 限制写入时的过期扫描频率。
}

// Verify Storage implements adapter.Storage at compile time. 编译期确认 Storage 实现 adapter.Storage。
var _ adapter.Storage = (*Storage)(nil)

// Verify Storage implements adapter.AtomicStorage at compile time. 编译期确认 Storage 实现 adapter.AtomicStorage。
var _ adapter.AtomicStorage = (*Storage)(nil)

// item stores one in-memory value and its expiration time. item 保存一个内存值及其过期时间。
type item struct {
	value    any
	expireAt time.Time
}

// New creates built-in in-memory storage. New 创建内置内存存储。
func New() *Storage {
	return &Storage{values: make(map[string]item)}
}

// Set stores a key-value pair with optional expiration. Set 写入键值对，并可设置过期时间。
func (s *Storage) Set(ctx context.Context, key string, value any, expiration time.Duration) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// Reclaim expired keys even when their values are never read again. 即使旧键不再被读取，也要回收过期数据。
	now := time.Now()
	s.cleanupExpired(now)

	stored := item{value: value}
	if expiration > 0 {
		stored.expireAt = now.Add(expiration)
	}
	s.values[key] = stored
	return nil
}

// Get gets value by key and returns nil when missing. Get 根据键读取值，键不存在时返回 nil。
func (s *Storage) Get(ctx context.Context, key string) (any, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.values[key]
	if !ok {
		return nil, nil
	}
	if !stored.expireAt.IsZero() && time.Now().After(stored.expireAt) {
		delete(s.values, key)
		return nil, nil
	}
	return stored.value, nil
}

// GetAndDelete gets and deletes key atomically. GetAndDelete 原子地读取并删除键。
func (s *Storage) GetAndDelete(ctx context.Context, key string) (any, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.values[key]
	if !ok {
		return nil, nil
	}
	if !stored.expireAt.IsZero() && time.Now().After(stored.expireAt) {
		delete(s.values, key)
		return nil, nil
	}
	delete(s.values, key)
	return stored.value, nil
}

// SetIfAbsent stores a key only when it does not exist. SetIfAbsent 仅在键不存在时写入。
func (s *Storage) SetIfAbsent(ctx context.Context, key string, value any, expiration time.Duration) (bool, error) {
	if err := s.ensureReady(); err != nil {
		return false, err
	}
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	s.cleanupExpired(now)

	stored, ok := s.values[key]
	if ok && (stored.expireAt.IsZero() || now.Before(stored.expireAt)) {
		return false, nil
	}
	next := item{value: value}
	if expiration > 0 {
		next.expireAt = now.Add(expiration)
	}
	s.values[key] = next
	return true, nil
}

// CompareAndSwapBytes replaces a matching byte value. Nil expected means absent and nil next deletes. CompareAndSwapBytes 匹配字节值后替换，expected 为 nil 表示键不存在，next 为 nil 表示删除。
func (s *Storage) CompareAndSwapBytes(ctx context.Context, key string, expected, next []byte, expiration time.Duration) (bool, error) {
	if err := s.ensureReady(); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return false, err
	}
	now := time.Now()
	s.cleanupExpired(now)
	stored, exists := s.values[key]
	if exists && !stored.expireAt.IsZero() && !now.Before(stored.expireAt) {
		delete(s.values, key)
		exists = false
	}
	if exists != (expected != nil) {
		return false, nil
	}
	if exists {
		switch value := stored.value.(type) {
		case []byte:
			if !bytes.Equal(value, expected) {
				return false, nil
			}
		case string:
			if value != string(expected) {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	if next == nil {
		delete(s.values, key)
		return true, nil
	}
	replacement := item{value: bytes.Clone(next)}
	if expiration > 0 {
		replacement.expireAt = now.Add(expiration)
	}
	s.values[key] = replacement
	return true, nil
}

// Delete deletes one or more keys. Delete 删除一个或多个键。
func (s *Storage) Delete(ctx context.Context, keys ...string) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range keys {
		delete(s.values, key)
	}
	return nil
}

// Exists checks whether key exists. Exists 检查键是否存在。
func (s *Storage) Exists(ctx context.Context, key string) bool {
	ttl, err := s.TTL(ctx, key)
	return err == nil && ttl != adapter.TTLNotFound
}

// Expire sets key expiration and returns an error when the key is missing. Expire 设置键过期时间，键不存在时返回错误。
func (s *Storage) Expire(ctx context.Context, key string, expiration time.Duration) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.values[key]
	if !ok {
		return derror.ErrKeyNotFound
	}
	if !stored.expireAt.IsZero() && time.Now().After(stored.expireAt) {
		delete(s.values, key)
		return derror.ErrKeyNotFound
	}
	if expiration <= 0 {
		delete(s.values, key)
		return nil
	}
	stored.expireAt = time.Now().Add(expiration)
	s.values[key] = stored
	return nil
}

// TTL gets remaining lifetime of key using TTL sentinel values. TTL 获取键剩余生存时间。
func (s *Storage) TTL(ctx context.Context, key string) (time.Duration, error) {
	if err := s.ensureReady(); err != nil {
		return 0, err
	}
	if err := checkContext(ctx); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	stored, ok := s.values[key]
	if !ok {
		return adapter.TTLNotFound, nil
	}
	if stored.expireAt.IsZero() {
		return adapter.TTLNoExpire, nil
	}
	ttl := time.Until(stored.expireAt)
	if ttl <= 0 {
		delete(s.values, key)
		return adapter.TTLNotFound, nil
	}
	return ttl, nil
}

// cleanupExpired periodically reclaims expired entries while the caller holds mu. cleanupExpired 在调用方持有 mu 时按间隔回收过期条目。
func (s *Storage) cleanupExpired(now time.Time) {
	if now.Before(s.nextCleanup) {
		return
	}
	for key, stored := range s.values {
		if !stored.expireAt.IsZero() && !now.Before(stored.expireAt) {
			delete(s.values, key)
		}
	}
	s.nextCleanup = now.Add(time.Minute)
}

// Ping checks whether storage is reachable. Ping 检查存储是否可达。
func (s *Storage) Ping(ctx context.Context) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	return checkContext(ctx)
}

// ensureReady ensures the in-memory storage map is initialized. ensureReady 确保内存存储映射已初始化。
func (s *Storage) ensureReady() error {
	if s == nil || s.values == nil {
		return errors.New("sso memory storage is nil")
	}
	return nil
}

// checkContext returns any context cancellation error. checkContext 返回上下文取消错误。
func checkContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
