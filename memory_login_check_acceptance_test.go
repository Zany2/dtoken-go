package dtoken

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryLoginCheckAdmission verifies public results, read costs and deferred writes on real Memory. TestMemoryLoginCheckAdmission 使用真实 Memory 验证公开校验结果、读取成本与延后写入。
func TestMemoryLoginCheckAdmission(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		wantErr                              error
		wantPrimary, wantActivity, wantTasks int
	}{
		{"valid", nil, 2, 2, 1},
		{"activity disabled", nil, 2, 0, 0},
		{"empty token", derror.ErrInvalidToken, 0, 0, 0},
		{"expired primary", derror.ErrInvalidToken, 2, 0, 0},
		{"kickout marker", derror.ErrTokenKickout, 2, 0, 0},
		{"replaced marker", derror.ErrTokenReplaced, 2, 0, 0},
		{"malformed primary", derror.ErrInvalidToken, 2, 0, 0},
		{"missing activity", derror.ErrInvalidToken, 2, 2, 0},
		{"malformed activity", derror.ErrInvalidToken, 2, 2, 0},
		{"inactive", derror.ErrActiveTimeout, 2, 2, 1},
		{"missing detail", nil, 2, 2, 1},
		{"malformed session", nil, 2, 2, 1},
		{"malformed extra", nil, 2, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			observed := &memoryAdmissionStorage{Storage: storage}
			pool := &memoryAcceptancePool{}
			active := int64(60)
			if tc.name == "activity disabled" {
				active = -1
			}
			auth, err := NewBuilder().Storage(observed).SetPool(pool).IsPrintBanner(false).IsLog(false).
				IsShare(false).AutoRenew(false).ActiveTimeout(active).Timeout(300).RenewInterval(-1).BuildInstance()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.runAll(); auth.Close() })
			token, err := auth.Login(ctx, LoginOptions{LoginID: "account", Token: "check-token", Extra: map[string]any{"payload": "present"}})
			if err != nil {
				t.Fatal(err)
			}
			cfg := auth.Config()
			ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			primaryKey, activeKey := ns+"token:"+token, ns+"active:"+token
			switch tc.name {
			case "empty token":
				token = ""
			case "expired primary":
				err = storage.Expire(ctx, primaryKey, 0)
			case "kickout marker":
				err = storage.Set(ctx, primaryKey, []byte(TokenStateKickOut), 5*time.Minute)
			case "replaced marker":
				err = storage.Set(ctx, primaryKey, string(TokenStateReplaced), 5*time.Minute)
			case "malformed primary":
				err = storage.Set(ctx, primaryKey, "broken", 5*time.Minute)
			case "missing activity":
				err = storage.Delete(ctx, activeKey)
			case "malformed activity":
				err = storage.Set(ctx, activeKey, "invalid,policy", 5*time.Minute)
			case "inactive":
				err = storage.Set(ctx, activeKey, time.Now().Add(-2*time.Minute).Unix(), 5*time.Minute)
			case "malformed session":
				err = storage.Set(ctx, ns+"session:account", []byte("{"), 5*time.Minute)
			case "missing detail", "malformed extra":
				keys, scanErr := storage.Keys(ctx, ns+"*")
				if scanErr != nil {
					t.Fatal(scanErr)
				}
				for _, key := range keys {
					if tc.name == "missing detail" && strings.HasPrefix(key, ns+"token-detail:") {
						err = storage.Delete(ctx, key)
					} else if tc.name == "malformed extra" && strings.HasPrefix(key, ns+"token-extra:") {
						err = storage.Set(ctx, key, []byte("{"), 5*time.Minute)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			before := captureMemoryNamespace(t, storage, ns)
			observed.gets = make(map[string]int)
			if err := auth.CheckLogin(ctx, token); !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckLogin = %v, want %v", err, tc.wantErr)
			}
			if valid := auth.IsLogin(ctx, token); valid != (tc.wantErr == nil) {
				t.Fatalf("IsLogin = %v, expected error %v", valid, tc.wantErr)
			}
			if observed.gets[primaryKey] != tc.wantPrimary || observed.gets[activeKey] != tc.wantActivity {
				t.Fatalf("foreground reads = %v", observed.gets)
			}
			for key := range observed.gets {
				if key != primaryKey && key != activeKey {
					t.Fatalf("basic validation read unrelated key %s", key)
				}
			}
			if pending, _, _ := pool.Stats(); pending != tc.wantTasks {
				t.Fatalf("pending tasks = %d, want %d", pending, tc.wantTasks)
			}
			assertMemoryNamespaceUnchanged(t, storage, ns, before)
			pool.runAll()
			if tc.name == "inactive" {
				after := captureMemoryNamespace(t, storage, ns)
				if len(after.values) != 1 || after.values[primaryKey] != string(TokenStateActiveTimeout) {
					t.Fatalf("deferred timeout cleanup = %v, want only the timeout marker", after.values)
				}
				if err := auth.CheckLogin(ctx, token); !errors.Is(err, derror.ErrActiveTimeout) {
					t.Fatalf("persisted timeout cause = %v", err)
				}
			}
		})
	}
}

// memoryAdmissionStorage observes foreground reads while the test queue holds all workers. memoryAdmissionStorage 在测试队列暂缓工作线程时观察前台读取。
type memoryAdmissionStorage struct {
	*memory.Storage
	gets map[string]int
}

// Get counts reads after fixture setup without changing the real storage behavior. Get 在测试数据准备完成后计数，不改变真实存储行为。
func (s *memoryAdmissionStorage) Get(ctx context.Context, key string) (any, error) {
	if s.gets != nil {
		s.gets[key]++
	}
	return s.Storage.Get(ctx, key)
}
