package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	djson "github.com/Zany2/dtoken-go/codec/json"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryMultiInstanceLifecycle checks atomic consumption and retained deadlines across separate managers. TestMemoryMultiInstanceLifecycle 验证独立管理器间的原子消费及截止时间保留。
func TestMemoryMultiInstanceLifecycle(t *testing.T) {
	for _, action := range []string{"consume", "revoke", "expire"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			codec := djson.NewJSONSerializer()
			first, err := NewDefaultManager("shared", "test:", storage, codec)
			if err != nil {
				t.Fatal(err)
			}
			second, err := NewDefaultManager("shared", "test:", storage, codec)
			if err != nil {
				t.Fatal(err)
			}
			foreign, err := NewDefaultManager("other", "test:", storage, codec)
			if err != nil {
				t.Fatal(err)
			}
			created, err := first.CreateWithTimeout(ctx, CreateOptions{LoginID: "account", TargetApp: "app", Extra: map[string]any{"payload": "keep"}}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			key := first.getTicketKey(created.Ticket)
			initial, err := storage.Get(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := foreign.Consume(ctx, created.Ticket); !errors.Is(err, ErrInvalidTicket) {
				t.Fatalf("foreign consumption = %v", err)
			}

			if _, err := second.Consume(ctx, created.Ticket, ValidateOptions{LoginID: "wrong"}); !errors.Is(err, ErrTicketMismatch) {
				t.Fatalf("mismatched consumption = %v", err)
			}
			if value, err := storage.Get(ctx, key); err != nil || !reflect.DeepEqual(value, initial) {
				t.Fatalf("rejected request changed record: %v", err)
			}
			if action == "expire" {
				if err := storage.Expire(ctx, key, 0); err != nil {
					t.Fatal(err)
				}
				for _, mgr := range []*Manager{first, second} {
					if _, err := mgr.Consume(ctx, created.Ticket); !errors.Is(err, ErrInvalidTicket) {
						t.Fatalf("expired consume = %v", err)
					}
				}
				if storage.Exists(ctx, key) {
					t.Fatal("expired record recreated")
				}
				return
			}
			wantStatus := StatusConsumed
			wantReplay := ErrTicketConsumed
			if action == "revoke" {
				if err := second.Revoke(ctx, created.Ticket); err != nil {
					t.Fatal(err)
				}
				wantStatus, wantReplay = StatusRevoked, ErrTicketRevoked
			} else {
				const callers = 32
				start := make(chan struct{})
				type outcome struct {
					value *ConsumeResult
					err   error
				}
				results := make(chan outcome, callers)
				var wg sync.WaitGroup
				for i := range callers {
					mgr := first
					if i%2 != 0 {
						mgr = second
					}
					wg.Add(1)
					go func() {
						defer wg.Done()
						<-start
						value, err := mgr.Consume(ctx, created.Ticket)
						results <- outcome{value, err}
					}()
				}
				close(start)
				wg.Wait()
				close(results)
				successes := 0
				for result := range results {
					if result.err == nil {
						successes++
						if result.value == nil || result.value.Ticket == nil || result.value.Ticket.LoginID != "account" || result.value.Ticket.Extra["payload"] != "keep" {
							t.Errorf("successful payload = %+v", result.value)
						}
					} else if result.value != nil || !errors.Is(result.err, ErrTicketConsumed) && !errors.Is(result.err, ErrInvalidTicket) {
						t.Errorf("losing consume = %+v, %v", result.value, result.err)
					}
				}
				if successes != 1 {
					t.Fatalf("successful consumers = %d, want one", successes)
				}
			}
			for _, mgr := range []*Manager{first, second} {
				if _, err := mgr.Consume(ctx, created.Ticket); !errors.Is(err, wantReplay) {
					t.Fatalf("replay = %v, want %v", err, wantReplay)
				}
				if err := mgr.Revoke(ctx, created.Ticket); err != nil {
					t.Fatal(err)
				}
			}
			value, err := storage.Get(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			data, ok := value.([]byte)
			if !ok {
				t.Fatalf("stored type = %T", value)
			}
			var stored Ticket
			if err := json.Unmarshal(data, &stored); err != nil {
				t.Fatal(err)
			}
			if stored.Status != wantStatus || stored.LoginID != "account" || stored.TargetApp != "app" || stored.Extra["payload"] != "keep" || !stored.ExpiresAt.Equal(created.ExpiresAt) {
				t.Fatalf("final record = %+v", stored)
			}
			upper := time.Until(created.ExpiresAt)
			ttl, err := storage.TTL(ctx, key)
			if err != nil || ttl <= 0 || ttl > upper+time.Millisecond || ttl < time.Until(created.ExpiresAt)-time.Second {
				t.Fatalf("retained TTL = %v, %v", ttl, err)
			}
		})
	}
}
