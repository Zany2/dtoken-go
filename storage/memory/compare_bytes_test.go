package memory

import (
	"errors"
	"math"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
)

// TestCompareAndSwapBytes covers conditional index updates and revocation markers. TestCompareAndSwapBytes 验证索引和撤销标记的条件更新。
func TestCompareAndSwapBytes(t *testing.T) {
	ctx := t.Context()
	store := NewStorage()
	swap := func(expected, next []byte, ttl time.Duration, want bool) {
		t.Helper()
		if ok, err := store.CompareAndSwapBytes(ctx, "index", expected, next, ttl); err != nil || ok != want {
			t.Fatalf("swap %q -> %q = %v, %v, want %v", expected, next, ok, err, want)
		}
	}
	first := []byte("one")
	swap([]byte{}, first, 0, false)
	swap(nil, first, time.Minute, true)
	first[0] = 'X'
	swap(nil, nil, 0, false)
	swap([]byte("wrong"), nil, 0, false)
	if ttl, err := store.TTL(ctx, "index"); err != nil || ttl <= 0 || ttl > time.Minute {
		t.Fatalf("TTL after conflict = %v, %v", ttl, err)
	}
	if ok, err := store.CompareAndSwapBytes(ctx, "index", []byte("one"), []byte("two"), math.MaxInt64); ok || !errors.Is(err, derror.ErrInvalidParam) {
		t.Fatalf("overflow = %v, %v", ok, err)
	}
	swap([]byte("one"), []byte{}, 0, true)
	if ttl, err := store.TTL(ctx, "index"); err != nil || ttl != TTLNoExpire {
		t.Fatalf("persistent TTL = %v, %v", ttl, err)
	}
	swap([]byte{}, nil, 0, true)
	if store.Exists(ctx, "index") {
		t.Fatal("conditional delete retained the key")
	}
	if err := store.Set(ctx, "index", "text", 0); err != nil {
		t.Fatal(err)
	}
	swap([]byte("text"), []byte("two"), time.Minute, true)
	for _, value := range []any{nil, 42} {
		if err := store.Set(ctx, "index", value, 0); err != nil {
			t.Fatal(err)
		}
		swap(nil, nil, 0, false)
		swap([]byte{}, nil, 0, false)
		if !store.Exists(ctx, "index") {
			t.Fatal("non-byte value lost its key")
		}
	}
}
