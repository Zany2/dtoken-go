package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestEngineSessionRejectedInputNoIO checks rejected session arguments cannot read or mutate login data. TestEngineSessionRejectedInputNoIO 验证拒绝的会话参数不能读取或修改登录数据。
func TestEngineSessionRejectedInputNoIO(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	base := memory.NewStorage()
	mgr.storage = base
	token, err := mgr.Login(ctx, "account", "web", "one")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := base.Keys(ctx, "*")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, keys)
	for _, tc := range []struct {
		name string
		call func() error
		want error
	}{
		{"set empty token", func() error { return mgr.SetSessionValueByToken(ctx, "", "key", "value") }, derror.ErrInvalidToken},
		{"set blank key", func() error { return mgr.SetSessionValueByToken(ctx, token, " \t", "value") }, derror.ErrInvalidParam},
		{"get empty token", func() error { _, _, err := mgr.GetSessionValueByToken(ctx, "", "key"); return err }, derror.ErrInvalidToken},
		{"get blank key", func() error { _, _, err := mgr.GetSessionValueByToken(ctx, token, " \t"); return err }, derror.ErrInvalidParam},
		{"delete empty token", func() error { return mgr.DeleteSessionValueByToken(ctx, "", "key") }, derror.ErrInvalidToken},
		{"delete blank key", func() error { return mgr.DeleteSessionValueByToken(ctx, token, " \t") }, derror.ErrInvalidParam},
		{"device list blank device", func() error { _, err := mgr.GetTokenValueListByDevice(ctx, "account", " \t"); return err }, derror.ErrInvalidParam},
		{"terminal list blank device", func() error {
			_, err := mgr.GetTokenValueListByDeviceAndDeviceID(ctx, "account", " ", "one")
			return err
		}, derror.ErrInvalidParam},
		{"terminal list blank id", func() error {
			_, err := mgr.GetTokenValueListByDeviceAndDeviceID(ctx, "account", "web", " ")
			return err
		}, derror.ErrInvalidParam},
		{"count empty account", func() error { _, err := mgr.GetOnlineTerminalCount(ctx, ""); return err }, derror.ErrIDIsEmpty},
		{"device count empty account", func() error { _, err := mgr.GetOnlineTerminalCountByDevice(ctx, "", "web"); return err }, derror.ErrIDIsEmpty},
		{"device count blank device", func() error { _, err := mgr.GetOnlineTerminalCountByDevice(ctx, "account", " "); return err }, derror.ErrInvalidParam},
		{"terminal count empty account", func() error {
			_, err := mgr.GetOnlineTerminalCountByDeviceAndDeviceID(ctx, "", "web", "one")
			return err
		}, derror.ErrIDIsEmpty},
		{"terminal count blank device", func() error {
			_, err := mgr.GetOnlineTerminalCountByDeviceAndDeviceID(ctx, "account", " ", "one")
			return err
		}, derror.ErrInvalidParam},
		{"terminal count blank id", func() error {
			_, err := mgr.GetOnlineTerminalCountByDeviceAndDeviceID(ctx, "account", "web", " ")
			return err
		}, derror.ErrInvalidParam},
		{"terminal empty token", func() error { _, err := mgr.GetTerminalInfoByToken(ctx, ""); return err }, derror.ErrInvalidToken},
		{"visit empty account", func() error {
			return mgr.ForEachTerminal(ctx, "", func(TerminalInfo) bool { t.Error("unexpected callback"); return true })
		}, derror.ErrIDIsEmpty},
		{"device visit empty account", func() error {
			return mgr.ForEachTerminalByDevice(ctx, "", "web", func(TerminalInfo) bool { t.Error("unexpected callback"); return true })
		}, derror.ErrIDIsEmpty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counted := &managerGetCountingStorage{Storage: base}
			mgr.storage = counted
			if err := tc.call(); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if len(counted.gets) != 0 {
				t.Fatalf("invalid arguments read storage: %v", counted.gets)
			}
			mgr.storage = base
			assertSessionAuditUnchanged(t, mgr, before, at)
			after, err := base.Keys(ctx, "*")
			if err != nil || len(after) != len(keys) {
				t.Fatalf("invalid arguments changed key count: %v, %v", after, err)
			}
		})
	}
}

// TestEngineSessionQueryStorageBoundaries distinguishes absent sessions from corrupt or unavailable storage. TestEngineSessionQueryStorageBoundaries 区分缺失会话与损坏或不可用存储。
func TestEngineSessionQueryStorageBoundaries(t *testing.T) {
	for _, state := range []string{"missing", "empty", "corrupt", "null", "read failure"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			mgr := newTestManager(t, nil)
			storage := &memoryReadFailureStorage{Storage: memory.NewStorage()}
			mgr.storage = storage
			if _, err := mgr.Login(ctx, "account", "web", "one"); err != nil {
				t.Fatal(err)
			}
			key := mgr.getSessionKey("account")
			var wantErr error
			switch state {
			case "missing":
				if err := storage.Delete(ctx, key); err != nil {
					t.Fatal(err)
				}
			case "empty":
				if err := mgr.saveToStorage(ctx, key, Session{LoginID: "account", AuthType: mgr.config.AuthType, Data: map[string]any{"keep": "value"}}, time.Hour); err != nil {
					t.Fatal(err)
				}
			case "corrupt", "null":
				value := []byte("{")
				wantErr = derror.ErrSerializeFailed
				if state == "null" {
					value, wantErr = []byte("null"), derror.ErrInvalidToken
				}
				if err := storage.Set(ctx, key, value, time.Hour); err != nil {
					t.Fatal(err)
				}
			case "read failure":
				wantErr = derror.ErrStorageUnavailable
			}
			keys, err := storage.Keys(ctx, "*")
			if err != nil {
				t.Fatal(err)
			}
			keys = append(keys, key)
			at := time.Now()
			before := captureTerminalLifecycle(t, mgr, ctx, keys)
			for _, query := range []struct {
				name  string
				call  func() (any, error)
				empty any
			}{
				{"tokens", func() (any, error) { return mgr.GetTokenValueListByLoginID(ctx, "account", true) }, []string{}},
				{"device tokens", func() (any, error) { return mgr.GetTokenValueListByDevice(ctx, "account", "web", true) }, []string{}},
				{"terminals", func() (any, error) { return mgr.GetTerminalListByLoginID(ctx, "account") }, []TerminalInfo{}},
				{"latest", func() (any, error) { return mgr.GetTokenValueByLoginID(ctx, "account") }, ""},
				{"count", func() (any, error) { return mgr.GetOnlineTerminalCount(ctx, "account") }, 0},
				{"device count", func() (any, error) { return mgr.GetOnlineTerminalCountByDevice(ctx, "account", "web") }, 0},
				{"visit", func() (any, error) {
					calls := 0
					err := mgr.ForEachTerminal(ctx, "account", func(TerminalInfo) bool { calls++; return true })
					return calls, err
				}, 0},
				{"device visit", func() (any, error) {
					calls := 0
					err := mgr.ForEachTerminalByDevice(ctx, "account", "web", func(TerminalInfo) bool { calls++; return true })
					return calls, err
				}, 0},
			} {
				t.Run(query.name, func(t *testing.T) {
					if state == "read failure" {
						storage.failKey = key
					}
					result, err := query.call()
					storage.failKey = ""
					want := wantErr
					if want == nil && query.name == "latest" {
						want = derror.ErrInvalidToken
					}
					if !errors.Is(err, want) {
						t.Fatalf("query = %v, %v; want %v", result, err, want)
					}
					if wantErr == nil && !reflect.DeepEqual(result, query.empty) {
						t.Fatalf("empty result = %#v, want %#v", result, query.empty)
					}
					if (query.name == "visit" || query.name == "device visit") && result != 0 {
						t.Fatal("callback ran on invalid session")
					}
					assertSessionAuditUnchanged(t, mgr, before, at)
				})
			}
		})
	}
}

// TestEngineLiveTerminalQueryReadFailure rejects incomplete online results without pruning stored terminals. TestEngineLiveTerminalQueryReadFailure 拒绝不完整在线结果，不裁剪已存终端。
func TestEngineLiveTerminalQueryReadFailure(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	storage := &memoryReadFailureStorage{Storage: memory.NewStorage()}
	mgr.storage = storage
	token, err := mgr.Login(ctx, "account", "web", "one")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := storage.Keys(ctx, "*")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	before := captureTerminalLifecycle(t, mgr, ctx, keys)
	for _, query := range []struct {
		name string
		call func() error
	}{
		{"list", func() error {
			result, err := mgr.GetTokenValueListByLoginID(ctx, "account", true)
			if result != nil {
				t.Error("returned partial list")
			}
			return err
		}},
		{"count", func() error {
			result, err := mgr.GetOnlineTerminalCount(ctx, "account")
			if result != 0 {
				t.Error("returned partial count")
			}
			return err
		}},
		{"latest", func() error {
			result, err := mgr.GetTokenValueByLoginID(ctx, "account")
			if result != "" {
				t.Error("returned unchecked token")
			}
			return err
		}},
	} {
		t.Run(query.name, func(t *testing.T) {
			storage.failKey = mgr.getTokenKey(token)
			err := query.call()
			storage.failKey = ""
			if !errors.Is(err, derror.ErrStorageUnavailable) {
				t.Fatalf("error = %v", err)
			}
			assertSessionAuditUnchanged(t, mgr, before, at)
		})
	}
}

// assertSessionAuditUnchanged also rejects shortened TTLs while allowing elapsed wall time. assertSessionAuditUnchanged 在允许自然流逝时间的同时拒绝 TTL 被缩短。
func assertSessionAuditUnchanged(t *testing.T, mgr *Manager, before terminalLifecycleSnapshot, at time.Time) {
	t.Helper()
	ctx := context.Background()
	assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
	for key, ttl := range before.ttls {
		if ttl <= 0 {
			continue
		}
		actual, err := mgr.storage.TTL(ctx, key)
		if err != nil || actual < ttl-time.Since(at)-time.Second {
			t.Errorf("TTL shortened for %s: %v => %v, %v", key, ttl, actual, err)
		}
	}
}
