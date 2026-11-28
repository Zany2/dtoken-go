package oauth2

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	djson "github.com/Zany2/dtoken-go/codec/json"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryMultiInstanceLifecycle verifies one-time grants, stored token pairs and revocation across servers. TestMemoryMultiInstanceLifecycle 验证跨服务实例的一次性授权、令牌对落库与撤销。
func TestMemoryMultiInstanceLifecycle(t *testing.T) {
	for _, action := range []string{"exchange", "refresh", "expired_code", "expired_refresh"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			cfg := &Config{CodeExpiration: time.Minute, TokenExpiration: 2 * time.Minute, RefreshExpiration: 5 * time.Minute}
			first, err := NewOAuth2ServerWithConfig("shared", "test:", storage, djson.NewJSONSerializer(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			second, err := NewOAuth2ServerWithConfig("shared", "test:", storage, djson.NewJSONSerializer(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			client := oauth2TestClient()
			if err := first.RegisterClient(client); err != nil {
				t.Fatal(err)
			}
			code, err := first.GenerateAuthorizationCode(ctx, client.ClientID, "account", client.RedirectURIs[0], []string{"read"})
			if err != nil {
				t.Fatal(err)
			}
			codeKey := first.getCodeKey(code.Code)
			key := codeKey
			var old *AccessToken
			invoke := func(server *OAuth2Server, secret string) (*AccessToken, error) {
				return server.ExchangeCodeForToken(ctx, code.Code, client.ClientID, secret, client.RedirectURIs[0])
			}
			if action == "refresh" || action == "expired_refresh" {
				old, err = invoke(first, client.ClientSecret)
				if err != nil {
					t.Fatal(err)
				}
				key = first.getRefreshKey(old.RefreshToken)
				invoke = func(server *OAuth2Server, secret string) (*AccessToken, error) {
					return server.RefreshAccessToken(ctx, client.ClientID, old.RefreshToken, secret)
				}
			}

			// Invalid client credentials must not consume the grant. 错误客户端凭据不能消费授权。
			initial, err := storage.Get(ctx, key)
			if err != nil || initial == nil {
				t.Fatalf("initial grant = %v, %v", initial, err)
			}
			if token, err := invoke(second, "wrong"); token != nil || !errors.Is(err, derror.ErrInvalidClientCredentials) {
				t.Fatalf("rejected request = %v, %v", token, err)
			}
			if value, err := storage.Get(ctx, key); err != nil || !reflect.DeepEqual(value, initial) {
				t.Fatalf("rejected request changed grant: %v", err)
			}
			if action == "expired_code" || action == "expired_refresh" {
				if err := storage.Expire(ctx, key, 0); err != nil {
					t.Fatal(err)
				}
				want := derror.ErrInvalidAuthCode
				if old != nil {
					want = derror.ErrInvalidRefreshToken
				}
				for _, server := range []*OAuth2Server{first, second} {
					if token, err := invoke(server, client.ClientSecret); token != nil || !errors.Is(err, want) {
						t.Fatalf("expired grant = %v, %v; want %v", token, err, want)
					}
				}
				if storage.Exists(ctx, key) {
					t.Fatal("expired grant recreated")
				}
				wantAccess := 0
				if old != nil {
					wantAccess = 1
					if !second.ValidateAccessToken(ctx, old.Token) {
						t.Fatal("refresh expiry invalidated independent access token")
					}
				}
				for prefix, wantCount := range map[string]int{first.getTokenKey(""): wantAccess, first.getRefreshKey(""): 0} {
					keys, err := storage.Keys(ctx, prefix+"*")
					if err != nil || len(keys) != wantCount {
						t.Fatalf("expired grant issued extra credentials: %v, %v", keys, err)
					}
				}
				return
			}

			const callers = 32
			start := make(chan struct{})
			type outcome struct {
				token *AccessToken
				err   error
			}
			results := make(chan outcome, callers)
			var wg sync.WaitGroup
			started := time.Now()
			for i := range callers {
				server := first
				if i%2 != 0 {
					server = second
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					token, err := invoke(server, client.ClientSecret)
					results <- outcome{token, err}
				}()
			}
			close(start)
			wg.Wait()
			close(results)
			var winner *AccessToken
			for result := range results {
				if result.err == nil {
					if winner != nil || result.token == nil {
						t.Fatal("grant did not produce exactly one successful token pair")
					}
					winner = result.token
					continue
				}
				allowed := errors.Is(result.err, derror.ErrInvalidRefreshToken)
				if old == nil {
					allowed = errors.Is(result.err, derror.ErrAuthCodeUsed) || errors.Is(result.err, derror.ErrInvalidAuthCode)
				}
				if result.token != nil || !allowed {
					t.Fatalf("losing request = %v, %v", result.token, result.err)
				}
			}
			if winner == nil || winner.Token == "" || winner.RefreshToken == "" || winner.UserID != "account" || winner.ClientID != client.ClientID || !reflect.DeepEqual(winner.Scopes, []string{"read"}) || winner.ExpiresIn != 120 {
				t.Fatalf("winning token = %+v", winner)
			}

			// Count final mappings after every contender finishes, including losing speculative issuances. 等待全部竞争请求结束后检查最终映射，包含失败请求预生成凭据的清理。
			for _, prefix := range []string{first.getTokenKey(""), first.getRefreshKey("")} {
				keys, err := storage.Keys(ctx, prefix+"*")
				if err != nil || len(keys) != 1 {
					t.Fatalf("credential mappings = %v, %v; want one", keys, err)
				}
			}
			for storedKey, duration := range map[string]time.Duration{first.getTokenKey(winner.Token): cfg.TokenExpiration, first.getRefreshKey(winner.RefreshToken): cfg.RefreshExpiration} {
				value, err := storage.Get(ctx, storedKey)
				data, ok := value.([]byte)
				if err != nil || !ok {
					t.Fatalf("stored pair = %T, %v", value, err)
				}
				var stored AccessToken
				if err := json.Unmarshal(data, &stored); err != nil || !reflect.DeepEqual(&stored, winner) {
					t.Fatalf("stored token = %+v, %v", stored, err)
				}
				ttl, err := storage.TTL(ctx, storedKey)
				if err != nil || ttl <= 0 || ttl > duration || ttl < duration-time.Since(started)-time.Second {
					t.Fatalf("stored TTL = %v, %v; want near %v", ttl, err, duration)
				}
			}
			value, err := storage.Get(ctx, codeKey)
			data, ok := value.([]byte)
			if err != nil || !ok {
				t.Fatalf("used code = %T, %v", value, err)
			}
			var used AuthorizationCode
			if err := json.Unmarshal(data, &used); err != nil || !used.Used || !used.ExpiresAt.Equal(code.ExpiresAt) || used.UserID != "account" {
				t.Fatalf("used code = %+v, %v", used, err)
			}
			ttl, err := storage.TTL(ctx, codeKey)
			if remaining := time.Until(code.ExpiresAt); err != nil || ttl <= 0 || ttl < remaining-time.Second || ttl > remaining+time.Second {
				t.Fatalf("used code TTL = %v, %v; remaining = %v", ttl, err, remaining)
			}
			wantReplay := derror.ErrAuthCodeUsed
			if old != nil {
				wantReplay = derror.ErrInvalidRefreshToken
				if storage.Exists(ctx, first.getTokenKey(old.Token)) || storage.Exists(ctx, first.getRefreshKey(old.RefreshToken)) || first.ValidateAccessToken(ctx, old.Token) {
					t.Fatal("rotated credentials survived")
				}
			}
			for _, server := range []*OAuth2Server{first, second} {
				if token, err := invoke(server, client.ClientSecret); token != nil || !errors.Is(err, wantReplay) {
					t.Fatalf("replay = %v, %v; want %v", token, err, wantReplay)
				}
				if !server.ValidateAccessToken(ctx, winner.Token) {
					t.Fatal("winning access token rejected")
				}
			}
			if err := second.RevokeToken(ctx, winner.Token); err != nil {
				t.Fatal(err)
			}
			if first.ValidateAccessToken(ctx, winner.Token) || storage.Exists(ctx, first.getTokenKey(winner.Token)) || storage.Exists(ctx, first.getRefreshKey(winner.RefreshToken)) {
				t.Fatal("revoked pair survived")
			}
			if token, err := first.RefreshAccessToken(ctx, client.ClientID, winner.RefreshToken, client.ClientSecret); token != nil || !errors.Is(err, derror.ErrInvalidRefreshToken) {
				t.Fatalf("revoked refresh = %v, %v", token, err)
			}
		})
	}
}
