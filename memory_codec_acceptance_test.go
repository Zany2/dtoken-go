package dtoken_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	dtoken "github.com/Zany2/dtoken-go"
	dbase64 "github.com/Zany2/dtoken-go/codec/base64"
	djson "github.com/Zany2/dtoken-go/codec/json"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryCodecLifecycle verifies persisted extensions, rotation and malformed payload boundaries. TestMemoryCodecLifecycle 验证扩展落库、轮换及损坏载荷边界。
func TestMemoryCodecLifecycle(t *testing.T) {
	for _, codec := range []adapter.Codec{djson.NewJSONSerializer(), dbase64.NewBase64Serializer()} {
		t.Run(codec.Name(), func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			auth, err := dtoken.NewBuilder().Storage(storage).SetCodec(codec).IsLog(false).IsPrintBanner(false).
				AsyncEvent(false).AutoRenew(false).ActiveTimeout(-1).RenewInterval(-1).Timeout(120).RefreshTokenTimeout(300).BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(auth.Close)
			extra := map[string]any{"label": "中文\n:token", "enabled": true}
			pair, err := auth.LoginWithRefreshTokenOptions(ctx, dtoken.RefreshTokenOptions{LoginOptions: dtoken.LoginOptions{
				LoginID: "account", Device: "phone", DeviceID: "one", Extra: extra, TerminalExtra: map[string]any{"os": "android"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			cfg := auth.Config()
			ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			if err := auth.SetSessionValue(ctx, "account", "profile", "保留"); err != nil {
				t.Fatal(err)
			}
			// Decode persisted extension bytes with the configured Codec, independently of query helpers. 直接用配置的 Codec 解码已落库扩展字节，不依赖查询方法。
			keys, err := storage.Keys(ctx, ns+"token-extra:*")
			if err != nil || len(keys) != 1 {
				t.Fatalf("extra keys = %v, %v", keys, err)
			}
			original, err := storage.Get(ctx, keys[0])
			raw, ok := original.([]byte)
			if err != nil || !ok {
				t.Fatalf("stored extra = %T, %v", original, err)
			}
			var decoded map[string]any
			if err := codec.Decode(raw, &decoded); err != nil || !reflect.DeepEqual(decoded, extra) {
				t.Fatalf("decoded extra = %#v, %v", decoded, err)
			}
			// Detail corruption must not change lightweight admission; full metadata reads must report it. 详情损坏不改变轻量准入，完整元数据读取必须报告错误。
			for _, invalid := range []any{[]byte{0xc1, 0xff}, nil} {
				if invalid == nil {
					err = storage.Delete(ctx, keys[0])
				} else {
					err = storage.Set(ctx, keys[0], invalid, 2*time.Minute)
				}
				if err != nil {
					t.Fatal(err)
				}
				if err := auth.CheckLogin(ctx, pair.AccessToken); err != nil {
					t.Fatalf("lightweight check = %v", err)
				}
				want := derror.ErrSerializeFailed
				if invalid == nil {
					want = derror.ErrKeyNotFound
				}
				if _, err := auth.GetTokenInfo(ctx, pair.AccessToken); !errors.Is(err, want) {
					t.Fatalf("invalid extension query = %v, want %v", err, want)
				}
			}
			if err := storage.Set(ctx, keys[0], original, 2*time.Minute); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			next, err := auth.RefreshToken(ctx, pair.RefreshToken)
			if err != nil {
				t.Fatal(err)
			}
			info, err := auth.GetTokenInfo(ctx, next.AccessToken)
			if err != nil || info == nil || !reflect.DeepEqual(info.Extra, extra) {
				t.Fatalf("rotated extra = %+v, %v", info, err)
			}
			terminal, err := auth.GetTerminalInfoByToken(ctx, next.AccessToken)
			if err != nil || terminal == nil || terminal.Extra["os"] != "android" {
				t.Fatalf("terminal = %+v, %v", terminal, err)
			}
			if value, found, err := auth.GetSessionValue(ctx, "account", "profile"); err != nil || !found || value != "保留" {
				t.Fatalf("session value = %v, %v, %v", value, found, err)
			}
			for key, duration := range map[string]time.Duration{ns + "token:" + next.AccessToken: 2 * time.Minute, ns + "refresh:" + next.RefreshToken: 5 * time.Minute} {
				ttl, err := storage.TTL(ctx, key)
				if err != nil || ttl <= 0 || ttl > duration || ttl < duration-time.Since(started)-time.Second {
					t.Fatalf("TTL %s = %v, %v", key, ttl, err)
				}
			}
			if auth.IsLogin(ctx, pair.AccessToken) {
				t.Fatal("old access token survived rotation")
			}
			if _, err := auth.RefreshToken(ctx, pair.RefreshToken); !errors.Is(err, derror.ErrInvalidRefreshToken) {
				t.Fatalf("old refresh = %v", err)
			}
			if err := auth.RevokeRefreshToken(ctx, next.RefreshToken); err != nil {
				t.Fatal(err)
			}
			if auth.IsLogin(ctx, next.AccessToken) || storage.Exists(ctx, ns+"token:"+next.AccessToken) || storage.Exists(ctx, ns+"refresh:"+next.RefreshToken) {
				t.Fatal("revoked credentials survived")
			}
			keys, err = storage.Keys(ctx, ns+"token-extra:*")
			if err != nil || len(keys) != 0 {
				t.Fatalf("revoked extensions = %v, %v", keys, err)
			}
		})
	}
}
