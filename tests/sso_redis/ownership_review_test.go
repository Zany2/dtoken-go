package redis

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/Zany2/dtoken-go/sso"
	redisstorage "github.com/Zany2/dtoken-go/storage/redis"
	goredis "github.com/redis/go-redis/v9"
)

// TestInjectedRedisStorage verifies protocol operations reach the injected Redis client. TestInjectedRedisStorage 验证协议操作使用注入的 Redis 客户端。
func TestInjectedRedisStorage(t *testing.T) {
	dialErr := errors.New("review dial blocked")
	client := goredis.NewClient(&goredis.Options{
		Addr:       "redis.invalid:6379",
		MaxRetries: -1,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			return nil, dialErr
		},
	})
	t.Cleanup(func() { _ = client.Close() })
	storage := redisstorage.NewStorageFromClient(client)
	server := sso.NewServer(sso.WithStorage(storage), sso.WithStorageOwnership(true))
	t.Cleanup(func() { _ = server.Close() })
	if err := server.RegisterClient(&sso.Client{ClientID: "app"}); !errors.Is(err, sso.ErrStorageUnavailable) || !strings.Contains(err.Error(), dialErr.Error()) {
		t.Fatalf("RegisterClient() error = %v, want the supplied Redis storage error", err)
	}
	for i := 0; i < 2; i++ {
		if err := server.Close(); err != nil {
			t.Fatalf("Close() call %d error = %v", i+1, err)
		}
	}
	if err := client.Close(); !errors.Is(err, goredis.ErrClosed) {
		t.Fatalf("client.Close() error = %v, want already closed by Server", err)
	}
}

// TestInjectedRedisOwnership verifies caller-owned clients stay open unless ownership is explicitly transferred. TestInjectedRedisOwnership 验证外部客户端默认不被关闭，显式转移所有权后才关闭。
func TestInjectedRedisOwnership(t *testing.T) {
	for _, owned := range []bool{false, true} {
		name := "borrowed"
		if owned {
			name = "owned"
		}
		t.Run(name, func(t *testing.T) {
			client := goredis.NewClient(&goredis.Options{
				Addr: "redis.invalid:6379",
				Dialer: func(context.Context, string, string) (net.Conn, error) {
					t.Error("injection or Close unexpectedly attempted a connection")
					return nil, errors.New("unexpected connection")
				},
			})
			t.Cleanup(func() { _ = client.Close() })
			options := []sso.Option{sso.WithStorage(redisstorage.NewStorageFromClient(client))}
			if owned {
				options = append(options, sso.WithStorageOwnership(true))
			}
			server := sso.NewServer(options...)
			for i := 0; i < 2; i++ {
				if err := server.Close(); err != nil {
					t.Fatalf("Close() call %d error = %v", i+1, err)
				}
			}
			err := client.Close()
			if owned && !errors.Is(err, goredis.ErrClosed) {
				t.Fatalf("owned client Close() = %v, want ErrClosed", err)
			}
			if !owned && err != nil {
				t.Fatalf("borrowed client was already closed: %v", err)
			}
		})
	}
}

// TestInjectedNilRedisFailsWithoutMemoryFallback verifies invalid injected dependencies fail on storage use. TestInjectedNilRedisFailsWithoutMemoryFallback 验证无效注入依赖在使用时报错，不静默回退到内存。
func TestInjectedNilRedisFailsWithoutMemoryFallback(t *testing.T) {
	for _, store := range []*redisstorage.Storage{redisstorage.NewStorageFromClient(nil), nil} {
		server := sso.NewServer(sso.WithStorage(store))
		if err := server.RegisterClient(&sso.Client{ClientID: "app"}); !errors.Is(err, sso.ErrStorageUnavailable) {
			t.Fatalf("RegisterClient() error = %v, want ErrStorageUnavailable", err)
		}
		if err := server.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
	}
}
