package shortkey

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestConfigValidateAndClone verifies short key config validation and independent cloning. TestConfigValidateAndClone 验证短 Key 配置校验与独立克隆。
func TestConfigValidateAndClone(t *testing.T) {
	cfg := DefaultConfig()
	if cfg == nil || cfg.TTL != DefaultTTL || cfg.Length != DefaultLength || cfg.MaxGenerateRetries <= 0 {
		t.Fatalf("DefaultConfig() = %+v, want defaults", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	cloned := cfg.Clone()
	cloned.Length++
	if cfg.Length == cloned.Length {
		t.Fatalf("Clone() shares state with original")
	}

	for name, cfg := range map[string]*Config{
		"ttl":     {TTL: 0, Length: 1, MaxGenerateRetries: 1},
		"length":  {TTL: time.Second, Length: 0, MaxGenerateRetries: 1},
		"retries": {TTL: time.Second, Length: 1, MaxGenerateRetries: 0},
	} {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate(%s) error = nil, want error", name)
		}
	}
	if (*Config)(nil).Clone() != nil || (*Config)(nil).Validate() != nil {
		t.Fatal("nil config Clone/Validate should be safe")
	}
}

// TestManagerCreateConfirmValidateConsume verifies the short key lifecycle from creation through consumption. TestManagerCreateConfirmValidateConsume 验证短 Key 从创建到消费的完整生命周期。
func TestManagerCreateConfirmValidateConsume(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{
		Scene:     "login",
		SourceApp: "portal",
		TargetApp: "admin",
		Scopes:    []string{"profile"},
		Extra:     map[string]any{"trace": "abc"},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.Key == "" || created.AuthType != "test" || created.Status != StatusPending {
		t.Fatalf("Create() = %+v, want pending short key", created)
	}
	if _, err = mgr.Validate(ctx, created.Key); !errors.Is(err, ErrShortKeyPending) {
		t.Fatalf("Validate(pending) error = %v, want ErrShortKeyPending", err)
	}

	confirmed, err := mgr.Confirm(ctx, created.Key, ConfirmOptions{
		LoginID:  "user-1",
		Device:   "web",
		DeviceID: "browser-1",
		Scopes:   []string{"profile", "email"},
		Extra:    map[string]any{"confirmed": true},
	})
	if err != nil {
		t.Fatalf("Confirm() error = %v", err)
	}
	if confirmed.Status != StatusConfirmed || confirmed.LoginID != "user-1" {
		t.Fatalf("Confirm() = %+v, want confirmed user key", confirmed)
	}

	validated, err := mgr.Validate(ctx, created.Key, ValidateOptions{
		LoginID:   "user-1",
		Device:    "web",
		Scene:     "login",
		TargetApp: "admin",
	})
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if validated.DeviceID != "browser-1" || len(validated.Scopes) != 2 {
		t.Fatalf("Validate() = %+v, want confirmed data", validated)
	}

	result, err := mgr.Consume(ctx, created.Key, ValidateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if result.ShortKey.Status != StatusConsumed || result.ShortKey.LoginID != "user-1" {
		t.Fatalf("Consume() = %+v, want consumed short key", result.ShortKey)
	}

	status, err := mgr.Status(ctx, created.Key)
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if status != StatusConsumed {
		t.Fatalf("Status() = %s, want %s", status, StatusConsumed)
	}
	if _, err = mgr.Validate(ctx, created.Key); !errors.Is(err, ErrShortKeyConsumed) {
		t.Fatalf("Validate(consumed) error = %v, want ErrShortKeyConsumed", err)
	}
}

// TestManagerBoundaries verifies short key invalid-input and lifecycle boundaries. TestManagerBoundaries 验证短 Key 非法输入与生命周期边界。
func TestManagerBoundaries(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	if _, err := mgr.Validate(ctx, ""); !errors.Is(err, ErrInvalidShortKey) {
		t.Fatalf("Validate(empty) error = %v, want ErrInvalidShortKey", err)
	}
	status, err := mgr.Status(ctx, "missing")
	if err != nil {
		t.Fatalf("Status(missing) error = %v", err)
	}
	if status != StatusInvalid {
		t.Fatalf("Status(missing) = %s, want %s", status, StatusInvalid)
	}
	if ttl, err := mgr.GetTTL(ctx, ""); err != nil || ttl != -2 {
		t.Fatalf("GetTTL(empty) = %d, %v, want -2, nil", ttl, err)
	}

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1", Scene: "login"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err = mgr.Validate(ctx, created.Key, ValidateOptions{Scene: "bind"}); !errors.Is(err, ErrShortKeyMismatch) {
		t.Fatalf("Validate(mismatch) error = %v, want ErrShortKeyMismatch", err)
	}

	if err = mgr.Revoke(ctx, created.Key); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
	if status, err = mgr.Status(ctx, created.Key); err != nil || status != StatusRevoked {
		t.Fatalf("Status(revoked) = %s, %v, want %s, nil", status, err, StatusRevoked)
	}
	if _, err = mgr.Validate(ctx, created.Key); !errors.Is(err, ErrShortKeyRevoked) {
		t.Fatalf("Validate(revoked) error = %v, want ErrShortKeyRevoked", err)
	}
	if err = mgr.Revoke(ctx, "missing"); err != nil {
		t.Fatalf("Revoke(missing) error = %v, want nil", err)
	}

	expired := &ShortKey{
		Key:        "expired-key",
		AuthType:   mgr.authType,
		CreateTime: time.Now().Add(-2 * time.Second).Unix(),
		UpdateTime: time.Now().Add(-2 * time.Second).Unix(),
		ExpiresIn:  1, ExpiresAt: time.Now().Add(-time.Second),
		Status: StatusConfirmed,
	}
	data, err := mgr.serializer.Encode(expired)
	if err != nil {
		t.Fatal(err)
	}
	if err = mgr.storage.Set(ctx, mgr.getKey(expired.Key), data, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err = mgr.Validate(ctx, expired.Key); !errors.Is(err, ErrShortKeyExpired) {
		t.Fatalf("Validate(expired) error = %v, want ErrShortKeyExpired", err)
	}
	if status, err = mgr.Status(ctx, expired.Key); err != nil || status != StatusExpired {
		t.Fatalf("Status(expired) = %s, %v, want %s, nil", status, err, StatusExpired)
	}
}

// TestManagerRejectsMismatchedStoredIdentity verifies stored payloads cannot escape their credential namespace. TestManagerRejectsMismatchedStoredIdentity 验证存储载荷不能越过其凭证命名空间。
func TestManagerRejectsMismatchedStoredIdentity(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	for _, tt := range []struct {
		name     string
		key      string
		authType string
	}{
		{name: "key value", key: "other-key", authType: "test"},
		{name: "auth type", key: "requested-key", authType: "other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stored := &ShortKey{
				Key:        tt.key,
				AuthType:   tt.authType,
				CreateTime: time.Now().Unix(),
				UpdateTime: time.Now().Unix(),
				ExpiresIn:  60, ExpiresAt: time.Now().Add(time.Minute),
				Status: StatusConfirmed,
			}
			encoded, err := mgr.serializer.Encode(stored)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			if err = mgr.storage.Set(ctx, mgr.getKey("requested-key"), encoded, time.Minute); err != nil {
				t.Fatalf("Set() error = %v", err)
			}

			if _, err = mgr.Validate(ctx, "requested-key"); !errors.Is(err, ErrInvalidShortKey) {
				t.Fatalf("Validate(mismatched identity) error = %v, want ErrInvalidShortKey", err)
			}
		})
	}
}

// TestConsumeConstraintMismatchDoesNotConsumeShortKey verifies mismatched constraints preserve the short key. TestConsumeConstraintMismatchDoesNotConsumeShortKey 验证约束不匹配时不会消费短 Key。
func TestConsumeConstraintMismatchDoesNotConsumeShortKey(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1", Scene: "login"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err = mgr.Consume(ctx, created.Key, ValidateOptions{Scene: "bind"}); !errors.Is(err, ErrShortKeyMismatch) {
		t.Fatalf("Consume(mismatch) error = %v, want ErrShortKeyMismatch", err)
	}

	validated, err := mgr.Validate(ctx, created.Key, ValidateOptions{Scene: "login"})
	if err != nil {
		t.Fatalf("Validate(after mismatch) error = %v", err)
	}
	if validated.Status != StatusConfirmed {
		t.Fatalf("Validate(after mismatch) status = %s, want %s", validated.Status, StatusConfirmed)
	}

	result, err := mgr.Consume(ctx, created.Key, ValidateOptions{Scene: "login"})
	if err != nil {
		t.Fatalf("Consume(after mismatch) error = %v", err)
	}
	if result.ShortKey.Status != StatusConsumed {
		t.Fatalf("Consume(after mismatch) status = %s, want %s", result.ShortKey.Status, StatusConsumed)
	}
}

// TestConfirmDoesNotOverwriteConfirmedShortKey verifies repeated confirmation preserves confirmed data. TestConfirmDoesNotOverwriteConfirmedShortKey 验证重复确认不会覆盖已确认数据。
func TestConfirmDoesNotOverwriteConfirmedShortKey(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{Scene: "login"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err = mgr.Confirm(ctx, created.Key, ConfirmOptions{LoginID: "user-1"}); err != nil {
		t.Fatalf("Confirm() error = %v", err)
	}
	if _, err = mgr.Confirm(ctx, created.Key, ConfirmOptions{LoginID: "user-2"}); !errors.Is(err, ErrShortKeyMismatch) {
		t.Fatalf("Confirm(overwrite) error = %v, want ErrShortKeyMismatch", err)
	}
	validated, err := mgr.Validate(ctx, created.Key, ValidateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Validate(original user) error = %v", err)
	}
	if validated.LoginID != "user-1" {
		t.Fatalf("Validate(original user) loginID = %q, want user-1", validated.LoginID)
	}
}

// TestRevokeDoesNotOverwriteConsumedShortKey verifies revoke keeps an existing consumed state. TestRevokeDoesNotOverwriteConsumedShortKey 验证撤销操作不会覆盖已消费状态。
func TestRevokeDoesNotOverwriteConsumedShortKey(t *testing.T) {
	ctx := context.Background()
	mgr := newTestShortKeyManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err = mgr.Consume(ctx, created.Key); err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if err = mgr.Revoke(ctx, created.Key); err != nil {
		t.Fatalf("Revoke(consumed) error = %v", err)
	}
	status, err := mgr.Status(ctx, created.Key)
	if err != nil {
		t.Fatalf("Status(consumed after revoke) error = %v", err)
	}
	if status != StatusConsumed {
		t.Fatalf("Status(consumed after revoke) = %s, want %s", status, StatusConsumed)
	}
}

// TestShortKeyExpirationBoundaryAndDurationRounding verifies exact expiry and positive metadata for sub-second TTLs. TestShortKeyExpirationBoundaryAndDurationRounding 验证恰好到期边界及亚秒 TTL 的正数元数据。
func TestShortKeyExpirationBoundaryAndDurationRounding(t *testing.T) {
	if got := durationSeconds(500 * time.Millisecond); got != 1 {
		t.Fatalf("durationSeconds(500ms) = %d, want 1", got)
	}
	if got := durationSeconds(2 * time.Second); got != 2 {
		t.Fatalf("durationSeconds(2s) = %d, want 2", got)
	}

	mgr := newTestShortKeyManager(t, time.Minute)
	expired := &ShortKey{
		Key:        "expired-boundary",
		AuthType:   mgr.authType,
		CreateTime: time.Now().Unix() - 1,
		ExpiresIn:  1, ExpiresAt: time.Now(),
		Status: StatusConfirmed,
	}
	if err := mgr.save(context.Background(), expired, time.Minute); !errors.Is(err, ErrShortKeyExpired) {
		t.Fatalf("save(expired boundary) = %v", err)
	}

	beforeCreate := time.Now()
	created, err := mgr.CreateWithTimeout(context.Background(), CreateOptions{}, 500*time.Millisecond)
	afterCreate := time.Now()
	if err != nil {
		t.Fatalf("CreateWithTimeout(500ms) error = %v", err)
	}
	if created.ExpiresIn < 1 {
		t.Fatalf("CreateWithTimeout(500ms) ExpiresIn = %d, want positive", created.ExpiresIn)
	}
	if created.ExpiresAt.Before(beforeCreate.Add(500*time.Millisecond)) || created.ExpiresAt.After(afterCreate.Add(500*time.Millisecond)) {
		t.Fatalf("ExpiresAt = %v, want creation time + 500ms", created.ExpiresAt)
	}
}

// TestShortKeyConsumeReportsStateSaveFailure verifies consumption does not hide persistence errors. TestShortKeyConsumeReportsStateSaveFailure 验证消费不会隐藏状态持久化错误。
func TestShortKeyConsumeReportsStateSaveFailure(t *testing.T) {
	storage := &shortKeyConsumeSaveFailStorage{shortKeyTestStorage: newShortKeyTestStorage()}
	mgr, constructorErr := NewManagerWithConfig("test", "dt:", storage, shortKeyTestCodec{}, &Config{TTL: time.Minute, Length: DefaultLength, MaxGenerateRetries: 4})
	if constructorErr != nil {
		t.Fatal(constructorErr)
	}
	created, err := mgr.Create(context.Background(), CreateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	storage.failSets = true
	if _, err = mgr.Consume(context.Background(), created.Key); !errors.Is(err, derror.ErrStorageUnavailable) {
		t.Fatalf("Consume() error = %v, want ErrStorageUnavailable", err)
	}
}

func newTestShortKeyManager(t *testing.T, ttl time.Duration) *Manager {
	t.Helper()
	instance, err := NewManagerWithConfig("test", "dt:", newShortKeyTestStorage(), shortKeyTestCodec{}, &Config{
		TTL:                ttl,
		Length:             DefaultLength,
		MaxGenerateRetries: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	return instance
}

type shortKeyTestCodec struct{}

func (shortKeyTestCodec) Name() string { return "json-test" }

func (shortKeyTestCodec) Encode(v any) ([]byte, error) { return json.Marshal(v) }

func (shortKeyTestCodec) Decode(data []byte, v any) error { return json.Unmarshal(data, v) }

type shortKeyTestStorage struct {
	mu    sync.Mutex
	items map[string]shortKeyTestStorageItem
}

type shortKeyConsumeSaveFailStorage struct {
	*shortKeyTestStorage
	failSets bool
}

func (s *shortKeyConsumeSaveFailStorage) Set(ctx context.Context, key string, value any, expiration time.Duration) error {
	if s.failSets {
		return errors.New("consume state save failed")
	}
	return s.shortKeyTestStorage.Set(ctx, key, value, expiration)
}

type shortKeyTestStorageItem struct {
	value     any
	expiresAt time.Time
}

func newShortKeyTestStorage() *shortKeyTestStorage {
	return &shortKeyTestStorage{items: make(map[string]shortKeyTestStorageItem)}
}

func (s *shortKeyTestStorage) Set(_ context.Context, key string, value any, expiration time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	item := shortKeyTestStorageItem{value: value}
	if expiration > 0 {
		item.expiresAt = time.Now().Add(expiration)
	}
	s.items[key] = item
	return nil
}

func (s *shortKeyTestStorage) Get(_ context.Context, key string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if !ok {
		return nil, nil
	}
	if item.expired() {
		delete(s.items, key)
		return nil, nil
	}
	return item.value, nil
}

func (s *shortKeyTestStorage) Delete(_ context.Context, keys ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range keys {
		delete(s.items, key)
	}
	return nil
}

func (s *shortKeyTestStorage) Exists(_ context.Context, key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if !ok {
		return false
	}
	if item.expired() {
		delete(s.items, key)
		return false
	}
	return true
}

func (s *shortKeyTestStorage) Expire(_ context.Context, key string, expiration time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if !ok || item.expired() {
		delete(s.items, key)
		return fmt.Errorf("key not found")
	}
	if expiration > 0 {
		item.expiresAt = time.Now().Add(expiration)
	} else {
		item.expiresAt = time.Time{}
	}
	s.items[key] = item
	return nil
}

func (s *shortKeyTestStorage) TTL(_ context.Context, key string) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if !ok {
		return adapter.TTLNotFound, nil
	}
	if item.expired() {
		delete(s.items, key)
		return adapter.TTLNotFound, nil
	}
	if item.expiresAt.IsZero() {
		return adapter.TTLNoExpire, nil
	}
	return time.Until(item.expiresAt), nil
}

func (s *shortKeyTestStorage) Ping(context.Context) error { return nil }

func (s *shortKeyTestStorage) GetAndDelete(_ context.Context, key string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if !ok {
		return nil, nil
	}
	delete(s.items, key)
	if item.expired() {
		return nil, nil
	}
	return item.value, nil
}

func (s *shortKeyTestStorage) SetIfAbsent(ctx context.Context, key string, value any, expiration time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if ok && !item.expired() {
		return false, nil
	}
	next := shortKeyTestStorageItem{value: value}
	if expiration > 0 {
		next.expiresAt = time.Now().Add(expiration)
	}
	s.items[key] = next
	return true, nil
}

func (item shortKeyTestStorageItem) expired() bool {
	return !item.expiresAt.IsZero() && time.Now().After(item.expiresAt)
}
