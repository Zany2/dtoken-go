package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineOrdinaryStorageWrites checks real values and lifetimes through capability-free fallbacks. TestEngineOrdinaryStorageWrites 通过不含可选能力的回退路径核对真实值和有效期。
func TestEngineOrdinaryStorageWrites(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"update", "persist", "insert"} {
		for _, state := range []string{"finite", "permanent", "missing", "read failure", "write failure"} {
			t.Run(operation+"/"+state, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				base := memory.NewStorage()
				key := "audit:raw"
				original, replacement := []byte{0, 1, 255}, []byte{2, 0, 254}
				missing := state == "missing" || operation == "insert" && state == "write failure"
				if !missing {
					ttl := 120 * time.Second
					if state == "permanent" {
						ttl = 0
					}
					if err := base.Set(ctx, key, original, ttl); err != nil {
						t.Fatal(err)
					}
				}
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, []string{key})
				var wantErr error
				if state == "read failure" {
					wantErr = derror.ErrStorageUnavailable
					if operation != "persist" {
						storage.failTTL = true
					} else {
						storage.failGetKey = key
					}
				} else if state == "write failure" {
					wantErr, storage.failSetKey = derror.ErrStorageUnavailable, key
				} else if missing && operation != "insert" {
					wantErr = derror.ErrKeyNotFound
				}
				var err error
				switch operation {
				case "update":
					err = mgr.updateStoredValue(ctx, key, replacement)
				case "persist":
					err = mgr.persistStoredKey(ctx, key)
				case "insert":
					var saved bool
					saved, err = mgr.saveToStorageIfAbsent(ctx, key, "new", time.Minute)
					if saved != (state == "missing") {
						t.Errorf("insert saved=%v", saved)
					}
				}
				if !errors.Is(err, wantErr) {
					t.Fatalf("write error=%v, want %v", err, wantErr)
				}
				storage.failTTL, storage.failGetKey, storage.failSetKey = false, "", ""
				if wantErr != nil || operation == "insert" && !missing {
					assertSessionAuditUnchanged(t, mgr, before, at)
					return
				}
				wantValue := original
				if operation == "update" {
					wantValue = replacement
				} else if operation == "insert" {
					wantValue, err = mgr.serializer.Encode("new")
					if err != nil {
						t.Fatal(err)
					}
				}
				got, err := base.Get(ctx, key)
				if err != nil || !reflect.DeepEqual(got, wantValue) {
					t.Fatalf("raw value=%v, want %v, error=%v", got, wantValue, err)
				}
				ttl, err := base.TTL(ctx, key)
				if err != nil {
					t.Fatal(err)
				}
				if operation == "persist" || state == "permanent" {
					if ttl != adapter.TTLNoExpire {
						t.Fatalf("permanent TTL=%v", ttl)
					}
				} else if operation == "insert" {
					if ttl < time.Minute-time.Since(at)-time.Second || ttl > time.Minute {
						t.Fatalf("insert TTL=%v", ttl)
					}
				} else {
					delete(before.values, key)
					assertSessionAuditUnchanged(t, mgr, before, at)
				}
			})
		}
	}
}

// TestEngineInsertRequiresConfirmedAbsence checks publication cleanup and the zero TTL boundary. TestEngineInsertRequiresConfirmedAbsence 检查发布失败清理和零 TTL 边界。
func TestEngineInsertRequiresConfirmedAbsence(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	base := memory.NewStorage()
	key := mgr.getTokenKey("existing")
	if err := base.Set(ctx, key, "original", time.Hour); err != nil {
		t.Fatal(err)
	}
	candidate := tokenRecord{
		TokenInfo: TokenInfo{LoginID: "new", AuthType: mgr.config.AuthType, Timeout: 60, Extra: map[string]any{"a": "b"}},
		AccessID:  "new-access", TerminalIndex: 1,
	}
	mgr.storage = base
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, []string{key, mgr.getTokenDetailKey(candidate.AccessID), mgr.getTokenExtraKey(candidate.AccessID)})
	mgr.storage = &retirementCostStorage{Storage: base, gets: make(map[string]int), failTTL: true}
	if saved, err := mgr.createTokenRecord(ctx, "existing", &candidate, time.Minute); saved || !errors.Is(err, derror.ErrStorageUnavailable) {
		t.Fatalf("publication with failed lookup = %v, %v", saved, err)
	}
	mgr.storage = base
	assertSessionAuditUnchanged(t, mgr, before, at)

	// A rounded zero TTL is not a missing-key sentinel. 向下取整后的零 TTL 不等于键缺失标记。
	mgr.storage = &managerFixedRenewTTLStorage{Storage: base, key: key, ttl: 0}
	if saved, err := mgr.saveToStorageIfAbsent(ctx, key, "new", time.Minute); saved || err != nil {
		t.Fatalf("zero TTL insertion = %v, %v", saved, err)
	}
	mgr.storage = base
	assertSessionAuditUnchanged(t, mgr, before, at)
}

// TestEngineLoginProbeFailurePreservesTerminals checks storage errors before exclusive login retirement. TestEngineLoginProbeFailurePreservesTerminals 检查独占登录下线旧终端前的存储错误。
func TestEngineLoginProbeFailurePreservesTerminals(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	mgr.config.IsConcurrent, mgr.config.IsShare = false, false
	base := memory.NewStorage()
	mgr.storage = base
	if _, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "account", Token: "old"}); err != nil {
		t.Fatal(err)
	}
	keys, err := base.Keys(ctx, "*")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, keys)
	events := registerTerminalLifecycleEvents(mgr)
	mgr.storage = &loginProbeFailureStorage{FullStorage: base, key: mgr.getTokenKey("candidate")}
	token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "account", Token: "candidate"})
	if token != "" || !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
		t.Fatalf("failed preflight = %q, %v, events=%d", token, err, len(events()))
	}
	assertSessionAuditUnchanged(t, mgr, before, at)
	if base.Exists(ctx, mgr.getTokenKey("candidate")) {
		t.Fatal("failed preflight published a candidate")
	}
}

// loginProbeFailureStorage fails only the candidate lookup while retaining atomic writes. loginProbeFailureStorage 仅让候选键查询失败，保留原子写入能力。
type loginProbeFailureStorage struct {
	adapter.FullStorage
	key string
}

func (s *loginProbeFailureStorage) TTL(ctx context.Context, key string) (time.Duration, error) {
	if key == s.key {
		return adapter.TTLNotFound, errors.New("candidate lookup failed")
	}
	return s.FullStorage.TTL(ctx, key)
}

// sharedScanStorage returns the same unfiltered batch on every scan. sharedScanStorage 每次扫描都返回同一批未过滤的键。
type sharedScanStorage struct {
	adapter.Storage
	keys   []string
	onScan func()
	err    error
}

func (s *sharedScanStorage) Keys(context.Context, string) ([]string, error) {
	if s.onScan != nil {
		s.onScan()
	}
	return s.keys, s.err
}

// TestEngineSearchFiltersBeforePaging checks duplicate and unrelated scan results without mutating the scanner's slice. TestEngineSearchFiltersBeforePaging 验证分页前过滤重复和不匹配的键，且不修改扫描器切片。
func TestEngineSearchFiltersBeforePaging(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	store := &sharedScanStorage{Storage: mgr.storage}
	mgr.storage = store
	for _, query := range []struct {
		name   string
		key    func(string) string
		search func(context.Context, string, int, int) ([]string, error)
	}{
		{"tokens", mgr.getTokenKey, mgr.SearchTokenValue},
		{"sessions", mgr.getSessionKey, mgr.SearchSessionId},
	} {
		t.Run(query.name, func(t *testing.T) {
			store.keys = []string{query.key(""), query.key("b"), query.key("a"), query.key("a")}
			if got, err := query.search(ctx, "", 0, 1); err != nil || !reflect.DeepEqual(got, []string{"a"}) {
				t.Fatalf("first page with empty suffix = %v, %v", got, err)
			}
			store.keys = []string{query.key("z*b"), "other:" + query.key("a*b"), query.key("0xb"), query.key("a*b"), query.key("a*b")}
			before := append([]string(nil), store.keys...)
			for _, page := range []struct {
				start, size int
				want        []string
			}{
				{0, -1, []string{"a*b", "z*b"}},
				{1, 1, []string{"z*b"}},
				{2, 1, []string{}},
			} {
				got, err := query.search(ctx, "*b", page.start, page.size)
				if err != nil || !reflect.DeepEqual(got, page.want) {
					t.Fatalf("page(%d,%d) = %v, %v, want %v", page.start, page.size, got, err, page.want)
				}
				if !reflect.DeepEqual(store.keys, before) {
					t.Fatal("query modified the shared scan results")
				}
			}
		})
	}
}

// TestEngineSearchCancellation checks ignored cancellation, partial results and scanner deadlines. TestEngineSearchCancellation 检查扫描器忽略取消、返回部分结果及超时的处理。
func TestEngineSearchCancellation(t *testing.T) {
	mgr := newTestManager(t, nil)
	store := &sharedScanStorage{Storage: mgr.storage}
	mgr.storage = store
	for _, tc := range []struct {
		name    string
		before  bool
		keys    []string
		scanErr error
		want    error
	}{
		{"before scan", true, nil, nil, context.Canceled},
		{"empty batch", false, nil, nil, context.Canceled},
		{"partial batch", false, []string{mgr.getTokenKey("a")}, nil, context.Canceled},
		{"scanner timeout", false, []string{mgr.getTokenKey("a")}, context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.before {
				cancel()
			}
			store.keys, store.err = tc.keys, tc.scanErr
			scans := 0
			store.onScan = func() {
				scans++
				if tc.scanErr == nil {
					cancel()
				}
			}
			got, err := mgr.SearchTokenValue(ctx, "", 0, -1)
			if got != nil || !errors.Is(err, tc.want) || !errors.Is(err, derror.ErrStorageUnavailable) {
				t.Fatalf("results=%v error=%v", got, err)
			}
			if tc.before && scans != 0 || !tc.before && scans != 1 {
				t.Fatalf("scans=%d", scans)
			}
		})
	}
}

// TestEngineMemorySearchLiteralKeys verifies the real adapter across escaped namespaces and literal identifiers. TestEngineMemorySearchLiteralKeys 通过真实内存适配器核对转义命名空间和字面标识。
func TestEngineMemorySearchLiteralKeys(t *testing.T) {
	ctx := context.Background()
	for _, authType := range []string{"plain", "user[*]?"} {
		store := memory.NewStorage()
		cfg := config.DefaultConfig().SetAuthType(authType)
		if authType != "plain" {
			cfg.SetKeyPrefix(`tenant:blue\zone`)
		}
		mgr := NewManager(cfg, nil, store, nil, nil, nil, nil)
		t.Cleanup(mgr.CloseManager)
		for _, id := range []string{"one/用户", "two/用户", `a*[?]\b`, "other"} {
			if err := store.Set(ctx, mgr.getSessionKey(id), "raw", 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Set(ctx, mgr.getTokenKey("zero/用户"), "raw", 0); err != nil {
			t.Fatal(err)
		}
		if got, err := mgr.SearchSessionId(ctx, "/用户", 1, -1); err != nil || !reflect.DeepEqual(got, []string{"two/用户"}) {
			t.Fatalf("%s page = %v, %v", authType, got, err)
		}
		if got, err := mgr.SearchSessionId(ctx, `*[?]\`, 0, -1); err != nil || !reflect.DeepEqual(got, []string{`a*[?]\b`}) {
			t.Fatalf("%s literal results = %v, %v", authType, got, err)
		}
	}
}

// TestEngineMalformedStoredTypesKeepBasicChecksLean checks basic admission remains separate from detail conversion. TestEngineMalformedStoredTypesKeepBasicChecksLean 检查基础准入与详情类型转换保持分离。
func TestEngineMalformedStoredTypesKeepBasicChecksLean(t *testing.T) {
	ctx := context.Background()
	for _, broken := range []string{"mapping", "detail", "Extra"} {
		t.Run(broken, func(t *testing.T) {
			mgr := newTestManager(t, nil)
			base := memory.NewStorage()
			mgr.storage = base
			token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "account", Extra: map[string]any{"payload": "original"}})
			if err != nil {
				t.Fatal(err)
			}
			record, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			key := map[string]string{"mapping": mgr.getTokenKey(token), "detail": mgr.getTokenDetailKey(record.AccessID), "Extra": mgr.getTokenExtraKey(record.AccessID)}[broken]
			if err := base.Set(ctx, key, true, time.Hour); err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
			codec := &retirementCostCodec{Codec: mgr.serializer}
			mgr.storage, mgr.serializer = storage, codec
			if got := mgr.IsLogin(ctx, token); got != (broken != "mapping") {
				t.Fatalf("basic admission=%v for %s", got, broken)
			}
			if len(storage.gets) != 1 || storage.gets[mgr.getTokenKey(token)] != 1 || codec.decodes != 0 {
				t.Fatal("basic check loaded or decoded detail data")
			}
			info, err := mgr.GetTokenInfo(ctx, token)
			if info != nil || !errors.Is(err, derror.ErrTypeConvert) {
				t.Fatalf("detail query=%+v, %v", info, err)
			}
			if codec.decodes != 0 || storage.gets[mgr.getSessionKey("account")] != 0 {
				t.Fatal("unsupported storage type reached decoding or Session lookup")
			}
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}

// TestEngineCredentialBatchDeleteFailure checks read preflight, retry and exact deletion scope. TestEngineCredentialBatchDeleteFailure 检查删除前读取、故障重试及精确删除范围。
func TestEngineCredentialBatchDeleteFailure(t *testing.T) {
	ctx := context.Background()
	for _, failure := range []string{"none", "first read", "second read", "delete"} {
		t.Run(failure, func(t *testing.T) {
			mgr := newTestManager(t, nil)
			base := memory.NewStorage()
			mgr.storage = base
			var tokens, deletedKeys []string
			for _, id := range []string{"first", "second"} {
				token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: id, Extra: map[string]any{"owner": id}})
				if err != nil {
					t.Fatal(err)
				}
				record, err := mgr.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				tokens = append(tokens, token)
				deletedKeys = append(deletedKeys, mgr.getTokenKey(token), mgr.getTokenDetailKey(record.AccessID), mgr.getTokenExtraKey(record.AccessID))
			}
			if _, err := mgr.Login(ctx, "unrelated"); err != nil {
				t.Fatal(err)
			}
			keys, err := base.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
			codec := &retirementCostCodec{Codec: mgr.serializer}
			mgr.storage, mgr.serializer = storage, codec
			switch failure {
			case "first read":
				storage.failGetKey = mgr.getTokenKey(tokens[0])
			case "second read":
				storage.failGetKey = mgr.getTokenKey(tokens[1])
			case "delete":
				storage.failDeleteKey = mgr.getTokenKey(tokens[1])
			}
			events := registerTerminalLifecycleEvents(mgr)
			err = mgr.deleteTokenRecords(ctx, tokens...)
			if failure != "none" {
				if !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("delete failure=%v", err)
				}
				storage.failGetKey, storage.failDeleteKey = "", ""
				assertSessionAuditUnchanged(t, mgr, before, at)
				if failure != "delete" && len(storage.deletes) != 0 {
					t.Fatal("mapping read failure started deletion")
				}
				err = mgr.deleteTokenRecords(ctx, tokens...)
			}
			if err != nil || codec.decodes != 0 || len(events()) != 0 {
				t.Fatalf("delete=%v, decodes=%d, events=%d", err, codec.decodes, len(events()))
			}
			if !reflect.DeepEqual(storage.deletes[len(storage.deletes)-1], deletedKeys) {
				t.Fatalf("deleted keys=%v, want %v", storage.deletes, deletedKeys)
			}
			for _, key := range deletedKeys {
				if base.Exists(ctx, key) {
					t.Errorf("retained credential key=%s", key)
				}
				delete(before.values, key)
				delete(before.ttls, key)
			}
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}
