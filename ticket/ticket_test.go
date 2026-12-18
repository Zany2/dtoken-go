package ticket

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

// TestConfigValidateAndClone verifies ticket config validation and independent cloning. TestConfigValidateAndClone 验证 Ticket 配置校验与独立克隆。
func TestConfigValidateAndClone(t *testing.T) {
	cfg := DefaultConfig()
	if cfg == nil || cfg.TTL != DefaultTicketTTL {
		t.Fatalf("DefaultConfig() = %+v, want default ttl", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}

	cloned := cfg.Clone()
	cloned.TTL = time.Second
	if cfg.TTL == cloned.TTL {
		t.Fatalf("Clone() shares state with original")
	}

	if err := (&Config{}).Validate(); err == nil {
		t.Fatalf("Validate() error = nil, want invalid ttl error")
	}
	if (*Config)(nil).Clone() != nil || (*Config)(nil).Validate() != nil {
		t.Fatal("nil config Clone/Validate should be safe")
	}
}

// TestManagerCreateValidateConsume verifies the ticket create, validate, and consume lifecycle. TestManagerCreateValidateConsume 验证 Ticket 创建、校验与消费生命周期。
func TestManagerCreateValidateConsume(t *testing.T) {
	ctx := context.Background()
	mgr := newTestTicketManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{
		LoginID:   "user-1",
		Device:    "web",
		DeviceID:  "browser-1",
		Source:    "qr",
		SourceApp: "portal",
		TargetApp: "admin",
		Scopes:    []string{"profile"},
		Extra:     map[string]any{"trace": "abc"},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.Ticket == "" || created.AuthType != "test" || created.Status != StatusValid {
		t.Fatalf("Create() = %+v, want valid ticket", created)
	}

	validated, err := mgr.Validate(ctx, created.Ticket, ValidateOptions{
		LoginID:   "user-1",
		Device:    "web",
		TargetApp: "admin",
	})
	if err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if validated.LoginID != "user-1" || validated.TargetApp != "admin" {
		t.Fatalf("Validate() = %+v, want preserved ticket data", validated)
	}

	result, err := mgr.Consume(ctx, created.Ticket, ValidateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if result.Ticket.Status != StatusConsumed || result.Ticket.LoginID != "user-1" {
		t.Fatalf("Consume() = %+v, want consumed ticket", result.Ticket)
	}

	status, err := mgr.Status(ctx, created.Ticket)
	if err != nil {
		t.Fatalf("Status() error = %v", err)
	}
	if status != StatusConsumed {
		t.Fatalf("Status() = %s, want %s", status, StatusConsumed)
	}
	if _, err = mgr.Consume(ctx, created.Ticket); !errors.Is(err, ErrTicketConsumed) {
		t.Fatalf("Consume() second error = %v, want ErrTicketConsumed", err)
	}
}

// TestManagerBoundaries verifies ticket invalid-input and lifecycle boundaries. TestManagerBoundaries 验证 Ticket 非法输入与生命周期边界。
func TestManagerBoundaries(t *testing.T) {
	ctx := context.Background()
	mgr := newTestTicketManager(t, time.Minute)

	if _, err := mgr.Validate(ctx, ""); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("Validate(empty) error = %v, want ErrInvalidTicket", err)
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

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1", TargetApp: "admin"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err = mgr.Validate(ctx, created.Ticket, ValidateOptions{TargetApp: "console"}); !errors.Is(err, ErrTicketMismatch) {
		t.Fatalf("Validate(mismatch) error = %v, want ErrTicketMismatch", err)
	}

	if err = mgr.Revoke(ctx, created.Ticket); err != nil {
		t.Fatalf("Revoke() error = %v", err)
	}
	if status, err = mgr.Status(ctx, created.Ticket); err != nil || status != StatusRevoked {
		t.Fatalf("Status(revoked) = %s, %v, want %s, nil", status, err, StatusRevoked)
	}
	if _, err = mgr.Validate(ctx, created.Ticket); !errors.Is(err, ErrTicketRevoked) {
		t.Fatalf("Validate(revoked) error = %v, want ErrTicketRevoked", err)
	}
	if err = mgr.Revoke(ctx, "missing"); err != nil {
		t.Fatalf("Revoke(missing) error = %v, want nil", err)
	}

	expired := &Ticket{
		Ticket:     "expired-ticket",
		AuthType:   mgr.authType,
		CreateTime: time.Now().Add(-2 * time.Second).Unix(),
		ExpiresIn:  1, ExpiresAt: time.Now().Add(-time.Second),
		Status: StatusValid,
	}
	data, err := mgr.serializer.Encode(expired)
	if err != nil {
		t.Fatal(err)
	}
	if err = mgr.storage.Set(ctx, mgr.getTicketKey(expired.Ticket), data, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err = mgr.Validate(ctx, expired.Ticket); !errors.Is(err, ErrTicketExpired) {
		t.Fatalf("Validate(expired) error = %v, want ErrTicketExpired", err)
	}
	if status, err = mgr.Status(ctx, expired.Ticket); err != nil || status != StatusExpired {
		t.Fatalf("Status(expired) = %s, %v, want %s, nil", status, err, StatusExpired)
	}
}

// TestManagerRejectsMismatchedStoredIdentity verifies stored payloads cannot escape their credential namespace. TestManagerRejectsMismatchedStoredIdentity 验证存储载荷不能越过其凭证命名空间。
func TestManagerRejectsMismatchedStoredIdentity(t *testing.T) {
	ctx := context.Background()
	mgr := newTestTicketManager(t, time.Minute)

	for _, tt := range []struct {
		name     string
		ticket   string
		authType string
	}{
		{name: "ticket value", ticket: "other-ticket", authType: "test"},
		{name: "auth type", ticket: "requested-ticket", authType: "other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stored := &Ticket{
				Ticket:     tt.ticket,
				AuthType:   tt.authType,
				CreateTime: time.Now().Unix(),
				ExpiresIn:  60, ExpiresAt: time.Now().Add(time.Minute),
				Status: StatusValid,
			}
			encoded, err := mgr.serializer.Encode(stored)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			if err = mgr.storage.Set(ctx, mgr.getTicketKey("requested-ticket"), encoded, time.Minute); err != nil {
				t.Fatalf("Set() error = %v", err)
			}

			if _, err = mgr.Validate(ctx, "requested-ticket"); !errors.Is(err, ErrInvalidTicket) {
				t.Fatalf("Validate(mismatched identity) error = %v, want ErrInvalidTicket", err)
			}
		})
	}
}

// TestConsumeConstraintMismatchDoesNotConsumeTicket verifies mismatched constraints preserve the ticket. TestConsumeConstraintMismatchDoesNotConsumeTicket 验证约束不匹配时不会消费 Ticket。
func TestConsumeConstraintMismatchDoesNotConsumeTicket(t *testing.T) {
	ctx := context.Background()
	mgr := newTestTicketManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1", TargetApp: "admin"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if _, err = mgr.Consume(ctx, created.Ticket, ValidateOptions{TargetApp: "console"}); !errors.Is(err, ErrTicketMismatch) {
		t.Fatalf("Consume(mismatch) error = %v, want ErrTicketMismatch", err)
	}

	validated, err := mgr.Validate(ctx, created.Ticket, ValidateOptions{TargetApp: "admin"})
	if err != nil {
		t.Fatalf("Validate(after mismatch) error = %v", err)
	}
	if validated.Status != StatusValid {
		t.Fatalf("Validate(after mismatch) status = %s, want %s", validated.Status, StatusValid)
	}

	result, err := mgr.Consume(ctx, created.Ticket, ValidateOptions{TargetApp: "admin"})
	if err != nil {
		t.Fatalf("Consume(after mismatch) error = %v", err)
	}
	if result.Ticket.Status != StatusConsumed {
		t.Fatalf("Consume(after mismatch) status = %s, want %s", result.Ticket.Status, StatusConsumed)
	}
}

// TestRevokeDoesNotOverwriteConsumedTicket verifies revoke keeps an existing consumed state. TestRevokeDoesNotOverwriteConsumedTicket 验证撤销操作不会覆盖已消费状态。
func TestRevokeDoesNotOverwriteConsumedTicket(t *testing.T) {
	ctx := context.Background()
	mgr := newTestTicketManager(t, time.Minute)

	created, err := mgr.Create(ctx, CreateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err = mgr.Consume(ctx, created.Ticket); err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if err = mgr.Revoke(ctx, created.Ticket); err != nil {
		t.Fatalf("Revoke(consumed) error = %v", err)
	}
	status, err := mgr.Status(ctx, created.Ticket)
	if err != nil {
		t.Fatalf("Status(consumed after revoke) error = %v", err)
	}
	if status != StatusConsumed {
		t.Fatalf("Status(consumed after revoke) = %s, want %s", status, StatusConsumed)
	}
}

// TestTicketExpirationBoundaryAndDurationRounding verifies exact expiry and positive metadata for sub-second TTLs. TestTicketExpirationBoundaryAndDurationRounding 验证恰好到期边界及亚秒 TTL 的正数元数据。
func TestTicketExpirationBoundaryAndDurationRounding(t *testing.T) {
	if got := durationSeconds(500 * time.Millisecond); got != 1 {
		t.Fatalf("durationSeconds(500ms) = %d, want 1", got)
	}
	if got := durationSeconds(2 * time.Second); got != 2 {
		t.Fatalf("durationSeconds(2s) = %d, want 2", got)
	}

	mgr := newTestTicketManager(t, time.Minute)
	expired := &Ticket{
		Ticket:     "expired-boundary",
		AuthType:   mgr.authType,
		CreateTime: time.Now().Unix() - 1,
		ExpiresIn:  1, ExpiresAt: time.Now(),
		Status: StatusValid,
	}
	if err := mgr.save(context.Background(), expired, time.Minute); !errors.Is(err, ErrTicketExpired) {
		t.Fatalf("save(expired boundary) = %v", err)
	}

	created, err := mgr.CreateWithTimeout(context.Background(), CreateOptions{}, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("CreateWithTimeout(500ms) error = %v", err)
	}
	if created.ExpiresIn < 1 {
		t.Fatalf("CreateWithTimeout(500ms) ExpiresIn = %d, want positive", created.ExpiresIn)
	}
}

// TestTicketConsumeReportsStateSaveFailure verifies consumption does not hide persistence errors. TestTicketConsumeReportsStateSaveFailure 验证消费不会隐藏状态持久化错误。
func TestTicketConsumeReportsStateSaveFailure(t *testing.T) {
	storage := &ticketConsumeSaveFailStorage{ticketTestStorage: newTicketTestStorage()}
	mgr, constructorErr := NewManagerWithConfig("test", "dt:", storage, ticketTestCodec{}, &Config{TTL: time.Minute})
	if constructorErr != nil {
		t.Fatal(constructorErr)
	}
	created, err := mgr.Create(context.Background(), CreateOptions{LoginID: "user-1"})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	storage.failSets = true
	if _, err = mgr.Consume(context.Background(), created.Ticket); !errors.Is(err, derror.ErrStorageUnavailable) {
		t.Fatalf("Consume() error = %v, want ErrStorageUnavailable", err)
	}
}

func newTestTicketManager(t *testing.T, ttl time.Duration) *Manager {
	t.Helper()
	instance, err := NewManagerWithConfig("test", "dt:", newTicketTestStorage(), ticketTestCodec{}, &Config{TTL: ttl})
	if err != nil {
		t.Fatal(err)
	}
	return instance
}

type ticketTestCodec struct{}

func (ticketTestCodec) Name() string { return "json-test" }

func (ticketTestCodec) Encode(v any) ([]byte, error) { return json.Marshal(v) }

func (ticketTestCodec) Decode(data []byte, v any) error { return json.Unmarshal(data, v) }

type ticketTestStorage struct {
	mu    sync.Mutex
	items map[string]ticketTestStorageItem
}

type ticketConsumeSaveFailStorage struct {
	*ticketTestStorage
	failSets bool
}

func (s *ticketConsumeSaveFailStorage) Set(ctx context.Context, key string, value any, expiration time.Duration) error {
	if s.failSets {
		return errors.New("consume state save failed")
	}
	return s.ticketTestStorage.Set(ctx, key, value, expiration)
}

type ticketTestStorageItem struct {
	value     any
	expiresAt time.Time
}

func newTicketTestStorage() *ticketTestStorage {
	return &ticketTestStorage{items: make(map[string]ticketTestStorageItem)}
}

func (s *ticketTestStorage) Set(_ context.Context, key string, value any, expiration time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	item := ticketTestStorageItem{value: value}
	if expiration > 0 {
		item.expiresAt = time.Now().Add(expiration)
	}
	s.items[key] = item
	return nil
}

func (s *ticketTestStorage) Get(_ context.Context, key string) (any, error) {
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

func (s *ticketTestStorage) Delete(_ context.Context, keys ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, key := range keys {
		delete(s.items, key)
	}
	return nil
}

func (s *ticketTestStorage) Exists(_ context.Context, key string) bool {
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

func (s *ticketTestStorage) Expire(_ context.Context, key string, expiration time.Duration) error {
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

func (s *ticketTestStorage) TTL(_ context.Context, key string) (time.Duration, error) {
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

func (s *ticketTestStorage) Ping(context.Context) error { return nil }

func (s *ticketTestStorage) GetAndDelete(_ context.Context, key string) (any, error) {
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

func (s *ticketTestStorage) SetIfAbsent(ctx context.Context, key string, value any, expiration time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item, ok := s.items[key]
	if ok && !item.expired() {
		return false, nil
	}
	next := ticketTestStorageItem{value: value}
	if expiration > 0 {
		next.expiresAt = time.Now().Add(expiration)
	}
	s.items[key] = next
	return true, nil
}

func (item ticketTestStorageItem) expired() bool {
	return !item.expiresAt.IsZero() && time.Now().After(item.expiresAt)
}
