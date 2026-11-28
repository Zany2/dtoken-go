package dtoken

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	"github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryMixedTerminalExpiry verifies read-only filtering followed by scoped pruning and login. TestMemoryMixedTerminalExpiry 验证只读过滤后按作用域整理终端并登录。
func TestMemoryMixedTerminalExpiry(t *testing.T) {
	for _, scope := range []config.ConcurrencyScope{config.ConcurrencyScopeAccount, config.ConcurrencyScopeDevice} {
		t.Run(string(scope), func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			pool := &memoryAcceptancePool{}
			limit := int64(4)
			if scope == config.ConcurrencyScopeDevice {
				limit = 2
			}
			auth, err := NewBuilder().Storage(storage).SetPool(pool).IsPrintBanner(false).IsLog(false).
				IsShare(false).AutoRenew(false).ActiveTimeout(60).Timeout(300).RenewInterval(30).
				ConcurrencyScope(scope).MaxLoginCount(limit).BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.runAll(); auth.Close() })
			cfg := auth.Config()
			ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			sessionKey := ns + "session:account"
			credentialKeys := make(map[string][]string)
			for _, seed := range []struct {
				token, device string
				ttl           time.Duration
			}{
				{"phone-expired", "phone", time.Minute},
				{"phone-inactive", "phone", 5 * time.Minute},
				{"desktop-expired", "desktop", 2 * time.Minute},
				{"desktop-live", "desktop", time.Hour},
			} {
				before := captureMemoryNamespace(t, storage, ns)
				if _, err := auth.Login(ctx, LoginOptions{LoginID: "account", Token: seed.token, Device: seed.device, DeviceID: seed.token, Timeout: seed.ttl, Extra: map[string]any{"device": seed.device}}); err != nil {
					t.Fatal(err)
				}
				after := captureMemoryNamespace(t, storage, ns)
				for key := range after.values {
					if _, exists := before.values[key]; !exists && key != sessionKey {
						credentialKeys[seed.token] = append(credentialKeys[seed.token], key)
					}
				}
				if len(credentialKeys[seed.token]) != 5 {
					t.Fatalf("credential records for %s = %v", seed.token, credentialKeys[seed.token])
				}
			}
			if err := auth.SetSessionValue(ctx, "account", "profile", "keep"); err != nil {
				t.Fatal(err)
			}
			// Expire each short-lived credential's keys without touching the longer account Session. 使短期凭据的各键过期，不改动更长的账号会话。
			for _, token := range []string{"phone-expired", "desktop-expired"} {
				for _, key := range credentialKeys[token] {
					if err := storage.Expire(ctx, key, 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := storage.Set(ctx, ns+"active:phone-inactive", time.Now().Add(-2*time.Minute).Unix(), 5*time.Minute); err != nil {
				t.Fatal(err)
			}
			beforeQuery := captureMemoryNamespace(t, storage, ns)
			if tokens, err := auth.GetTokenValueListByLoginID(ctx, "account", false); err != nil || len(tokens) != 4 {
				t.Fatalf("recorded tokens = %v, %v", tokens, err)
			}
			if tokens, err := auth.GetTokenValueListByLoginID(ctx, "account", true); err != nil || !slices.Equal(tokens, []string{"desktop-live"}) {
				t.Fatalf("live tokens = %v, %v", tokens, err)
			}
			if count, err := auth.GetOnlineTerminalCount(ctx, "account"); err != nil || count != 1 {
				t.Fatalf("online count = %d, %v", count, err)
			}
			if count, err := auth.GetOnlineTerminalCountByDevice(ctx, "account", "phone"); err != nil || count != 0 {
				t.Fatalf("phone count = %d, %v", count, err)
			}
			if pending, _, _ := pool.Stats(); pending != 0 {
				t.Fatal("read-only terminal query submitted maintenance")
			}
			assertMemoryNamespaceUnchanged(t, storage, ns, beforeQuery)

			// Reaching the scope limit prunes expired entries instead of evicting a live desktop. 达到作用域上限时清理失效条目，不挤掉有效电脑终端。
			if _, err := auth.Login(ctx, LoginOptions{LoginID: "account", Token: "phone-new", Device: "phone", DeviceID: "new"}); err != nil {
				t.Fatal(err)
			}
			value, err := storage.Get(ctx, sessionKey)
			if err != nil {
				t.Fatal(err)
			}
			var session contract.Session
			decodeMemoryJSON(t, value, &session)
			var tokens []string
			for _, terminal := range session.TerminalInfos {
				tokens = append(tokens, terminal.Token)
			}
			want := []string{"desktop-live", "phone-new"}
			if scope == config.ConcurrencyScopeDevice {
				want = []string{"desktop-expired", "desktop-live", "phone-new"}
			}
			if !slices.Equal(tokens, want) || session.Data["profile"] != "keep" || session.HistoryTerminalCount != 5 {
				t.Fatalf("stored Session after pruning = %+v", session)
			}
			assertMemoryLifetime(t, storage, sessionKey, beforeQuery.ttls[sessionKey], beforeQuery.at)
			for _, key := range credentialKeys["desktop-live"] {
				value, err := storage.Get(ctx, key)
				if err != nil || !reflect.DeepEqual(value, beforeQuery.values[key]) {
					t.Fatalf("pruning changed live desktop key %s: %v", key, err)
				}
				assertMemoryLifetime(t, storage, key, beforeQuery.ttls[key], beforeQuery.at)
			}
			for _, key := range credentialKeys["phone-inactive"] {
				if key != ns+"token:phone-inactive" && storage.Exists(ctx, key) {
					t.Fatalf("inactive credential metadata survived: %s", key)
				}
			}
			if err := auth.CheckLogin(ctx, "phone-inactive"); !errors.Is(err, derror.ErrActiveTimeout) {
				t.Fatalf("inactive token error = %v", err)
			}
			if count, err := auth.GetOnlineTerminalCount(ctx, "account"); err != nil || count != 2 {
				t.Fatalf("online count after login = %d, %v", count, err)
			}
		})
	}
}
