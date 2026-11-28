package nonce

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryMultiInstanceConsumption checks real atomic consumption, expiry and namespace isolation. TestMemoryMultiInstanceConsumption 验证真实原子消费、过期与命名空间隔离。
func TestMemoryMultiInstanceConsumption(t *testing.T) {
	for _, expired := range []bool{false, true} {
		name := "consume"
		if expired {
			name = "expire"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			first, err := NewNonceManager("shared", "test:", storage, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			second, err := NewNonceManager("shared", "test:", storage, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			foreign, err := NewNonceManager("foreign", "test:", storage, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			value, err := first.Generate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			key := first.getNonceKey(value)
			if err := foreign.VerifyAndConsume(ctx, value); !errors.Is(err, derror.ErrInvalidNonce) {
				t.Fatalf("foreign consume = %v", err)
			}
			if !first.IsValid(ctx, value) || !second.IsValid(ctx, value) {
				t.Fatal("validation consumed shared nonce")
			}
			if ttl, err := storage.TTL(ctx, key); err != nil || ttl <= 0 || ttl > time.Minute {
				t.Fatalf("initial TTL = %v, %v", ttl, err)
			}
			if expired {
				if err := storage.Expire(ctx, key, 0); err != nil {
					t.Fatal(err)
				}
			}
			const callers = 32
			start, results := make(chan struct{}), make(chan error, callers)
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
					results <- mgr.VerifyAndConsume(ctx, value)
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else if !errors.Is(err, derror.ErrInvalidNonce) {
					t.Errorf("consume = %v", err)
				}
			}
			want := 1
			if expired {
				want = 0
			}
			if successes != want {
				t.Fatalf("successful consumers = %d, want %d", successes, want)
			}
			if ttl, err := storage.TTL(ctx, key); err != nil || ttl != adapter.TTLNotFound {
				t.Fatalf("consumed TTL = %v, %v", ttl, err)
			}
			for _, mgr := range []*NonceManager{first, second} {
				if mgr.IsValid(ctx, value) || !errors.Is(mgr.VerifyAndConsume(ctx, value), derror.ErrInvalidNonce) {
					t.Fatal("consumed nonce accepted again")
				}
			}
		})
	}
}
