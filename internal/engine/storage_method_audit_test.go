package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineOrdinaryStorageWrites checks real values and lifetimes through capability-free fallbacks. TestEngineOrdinaryStorageWrites 通过不含可选能力的回退路径核对真实值和有效期。
func TestEngineOrdinaryStorageWrites(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"update", "persist", "insert"} {
		states := []string{"finite", "permanent", "missing", "read failure", "write failure"}
		if operation == "insert" {
			states = []string{"existing", "missing", "write failure"}
		}
		for _, state := range states {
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
					if operation == "update" {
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
				if wantErr != nil || state == "existing" {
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
