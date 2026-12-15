package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// disableAuditScope binds public restriction operations for the same identity. disableAuditScope 绑定同一身份范围的公开封禁操作。
type disableAuditScope struct {
	key                   string
	disable, untie, check func() error
	is                    func() bool
	info                  func() (bool, error)
	ttl                   func() (int64, error)
	untieEvent            listener.Event
}

// newDisableAuditScope keeps all fault matrices on public methods. newDisableAuditScope 让各故障矩阵统一经过公开方法。
func newDisableAuditScope(m *Manager, ctx context.Context, scope string) disableAuditScope {
	const id = "account"
	switch scope {
	case "account":
		return disableAuditScope{
			key: m.getDisableKey(id), untieEvent: listener.EventUntie,
			disable: func() error { return m.Disable(ctx, id, time.Minute, "audit") },
			untie:   func() error { return m.Untie(ctx, id) },
			check:   func() error { return m.CheckDisable(ctx, id) },
			is:      func() bool { return m.IsDisable(ctx, id) },
			info:    func() (bool, error) { info, err := m.GetDisableInfo(ctx, id); return info != nil, err },
			ttl:     func() (int64, error) { return m.GetDisableTTL(ctx, id) },
		}
	case "service":
		return disableAuditScope{
			key: m.getDisableServiceKey(id, "billing"), untieEvent: listener.EventUntieService,
			disable: func() error { return m.DisableServiceLevel(ctx, id, "billing", 3, time.Minute, "audit") },
			untie:   func() error { return m.UntieService(ctx, id, "billing") },
			check:   func() error { return m.CheckDisableService(ctx, id, "billing") },
			is:      func() bool { return m.IsDisableService(ctx, id, "billing") },
			info: func() (bool, error) {
				info, err := m.GetDisableServiceInfo(ctx, id, "billing")
				return info != nil, err
			},
			ttl: func() (int64, error) { return m.GetDisableServiceTTL(ctx, id, "billing") },
		}
	case "device":
		return disableAuditScope{
			key: m.getDisableDeviceKey(id, "web"), untieEvent: listener.EventUntieDevice,
			disable: func() error { return m.DisableDevice(ctx, id, "web", time.Minute, "audit") },
			untie:   func() error { return m.UntieDevice(ctx, id, "web") },
			check:   func() error { return m.CheckDisableDevice(ctx, id, "web") },
			is:      func() bool { return m.IsDisableDevice(ctx, id, "web") },
			info:    func() (bool, error) { info, err := m.GetDisableDeviceInfo(ctx, id, "web"); return info != nil, err },
			ttl:     func() (int64, error) { return m.GetDisableDeviceTTL(ctx, id, "web") },
		}
	default:
		return disableAuditScope{
			key: m.getDisableDeviceAndDeviceIDKey(id, "web", "0"), untieEvent: listener.EventUntieDevice,
			disable: func() error { return m.DisableDeviceAndDeviceID(ctx, id, "web", "0", time.Minute, "audit") },
			untie:   func() error { return m.UntieDeviceAndDeviceID(ctx, id, "web", "0") },
			check:   func() error { return m.CheckDisableDeviceAndDeviceID(ctx, id, "web", "0") },
			is:      func() bool { return m.IsDisableDeviceAndDeviceID(ctx, id, "web", "0") },
			info: func() (bool, error) {
				info, err := m.GetDisableDeviceAndDeviceIDInfo(ctx, id, "web", "0")
				return info != nil, err
			},
			ttl: func() (int64, error) { return m.GetDisableDeviceAndDeviceIDTTL(ctx, id, "web", "0") },
		}
	}
}

// TestEngineDisableReadFailuresPreserveScopes checks queries and mutations cannot hide marker read errors. TestEngineDisableReadFailuresPreserveScopes 检查查询和变更不会掩盖封禁标记读取错误。
func TestEngineDisableReadFailuresPreserveScopes(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"account", "service", "device", "deviceID"} {
		mgr := newTestManager(t, nil)
		base := memory.NewStorage()
		mgr.storage = base
		api := newDisableAuditScope(mgr, ctx, scope)
		if err := api.disable(); err != nil {
			t.Fatal(err)
		}
		if _, err := mgr.Login(ctx, "unrelated", "web", "0"); err != nil {
			t.Fatal(err)
		}
		if err := mgr.DisableService(ctx, "unrelated", "billing", time.Hour); err != nil {
			t.Fatal(err)
		}
		keys, err := base.Keys(ctx, "*")
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		before := captureTerminalLifecycle(t, mgr, ctx, keys)
		events := registerTerminalLifecycleEvents(mgr)
		operations := []string{"info", "is", "check", "ttl", "disable", "untie"}
		if scope == "service" {
			operations = append(operations, "is level", "check level")
		}
		for _, operation := range operations {
			t.Run(scope+"/"+operation, func(t *testing.T) {
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int), failGetKey: api.key}
				mgr.storage = storage
				var err error
				var result bool
				switch operation {
				case "info":
					result, err = api.info()
				case "is":
					result = api.is()
				case "check":
					err = api.check()
				case "ttl":
					var ttl int64
					ttl, err = api.ttl()
					if ttl != 0 {
						t.Errorf("failed TTL = %d", ttl)
					}
				case "disable":
					err = api.disable()
				case "untie":
					err = api.untie()
				case "is level":
					result = mgr.IsDisableServiceLevel(ctx, "account", "billing", 2)
				case "check level":
					err = mgr.CheckDisableServiceLevel(ctx, "account", "billing", 2)
				}
				boolean := operation == "is" || operation == "is level"
				if result || !boolean && !errors.Is(err, derror.ErrStorageUnavailable) || storage.gets[api.key] != 1 || len(events()) != 0 {
					t.Fatalf("result=%v, error=%v, fault reads=%d, events=%d", result, err, storage.gets[api.key], len(events()))
				}
				storage.failGetKey = ""
				assertSessionAuditUnchanged(t, mgr, before, at)
			})
		}
	}
}

// TestEngineDisableWriteAndTTLFailuresPreserveLogin checks failed marker writes and TTL reads preserve all original data. TestEngineDisableWriteAndTTLFailuresPreserveLogin 检查标记写入及 TTL 读取失败保留全部原数据。
func TestEngineDisableWriteAndTTLFailuresPreserveLogin(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"account", "service", "device", "deviceID"} {
		for _, failure := range []string{"write", "TTL"} {
			t.Run(scope+"/"+failure, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				base := memory.NewStorage()
				mgr.storage = base
				for _, id := range []string{"account", "unrelated"} {
					if _, err := mgr.LoginWithRefreshToken(ctx, id, "web", "0"); err != nil {
						t.Fatal(err)
					}
				}
				api := newDisableAuditScope(mgr, ctx, scope)
				if failure == "TTL" {
					if err := api.disable(); err != nil {
						t.Fatal(err)
					}
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				storage := &retirementCostStorage{Storage: base, gets: make(map[string]int)}
				mgr.storage = storage
				events := registerTerminalLifecycleEvents(mgr)
				if failure == "write" {
					storage.failSetKey = api.key
					err = api.disable()
				} else {
					storage.failTTL = true
					var ttl int64
					ttl, err = api.ttl()
					if ttl != 0 {
						t.Errorf("failed TTL = %d", ttl)
					}
				}
				if !errors.Is(err, derror.ErrStorageUnavailable) || len(events()) != 0 {
					t.Fatalf("failed operation=%v, events=%d", err, len(events()))
				}
				storage.failSetKey, storage.failTTL = "", false
				assertSessionAuditUnchanged(t, mgr, before, at)
				gotKeys, err := base.Keys(ctx, "*")
				if err != nil || len(gotKeys) != len(keys) {
					t.Fatalf("key count=%d, want %d: %v", len(gotKeys), len(keys), err)
				}
				if failure == "write" && base.Exists(ctx, api.key) {
					t.Fatal("failed write published a disable marker")
				}
			})
		}
	}
}

// TestEngineUntieFailureAllowsScopedRetry checks failed ordinary and atomic deletion before idempotent success. TestEngineUntieFailureAllowsScopedRetry 检查普通与原子删除失败后可按原范围重试且成功保持幂等。
func TestEngineUntieFailureAllowsScopedRetry(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"account", "service", "device", "deviceID"} {
		for _, mode := range []string{"basic", "atomic"} {
			t.Run(scope+"/"+mode, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				base := memory.NewStorage()
				mgr.storage = base
				api := newDisableAuditScope(mgr, ctx, scope)
				if err := api.disable(); err != nil {
					t.Fatal(err)
				}
				if err := mgr.DisableDeviceAndDeviceID(ctx, "unrelated", "web", "0", time.Hour); err != nil {
					t.Fatal(err)
				}
				if err := mgr.DisableService(ctx, "account", "other-service", time.Hour); err != nil {
					t.Fatal(err)
				}
				keys, err := base.Keys(ctx, "*")
				if err != nil {
					t.Fatal(err)
				}
				at := time.Now()
				before := captureTerminalLifecycle(t, mgr, ctx, keys)
				storage := &disableCostStorage{Storage: base, deleteErr: errors.New("audit delete failure")}
				mgr.storage = storage
				if mode == "atomic" {
					mgr.storage = &disableAtomicCostStorage{disableCostStorage: storage, atomic: base}
				}
				events := registerTerminalLifecycleEvents(mgr)
				if err := api.untie(); !errors.Is(err, derror.ErrStorageUnavailable) || storage.deletes != 1 || len(events()) != 0 {
					t.Fatalf("untie = %v, attempts=%d, events=%d", err, storage.deletes, len(events()))
				}
				assertSessionAuditUnchanged(t, mgr, before, at)
				storage.deleteErr = nil
				if err := api.untie(); err != nil {
					t.Fatal(err)
				}
				if base.Exists(ctx, api.key) {
					t.Fatal("successful untie retained its marker")
				}
				delete(before.values, api.key)
				delete(before.ttls, api.key)
				assertSessionAuditUnchanged(t, mgr, before, at)
				got := events()
				if len(got) != 1 || got[0].Event != api.untieEvent || got[0].LoginID != "account" {
					t.Fatalf("untie event = %+v", got)
				}
				if scope == "service" && got[0].Extra[listener.ExtraKeyService] != "billing" {
					t.Fatal("untie event lost service identity")
				}
				if (scope == "device" || scope == "deviceID") && got[0].Device != "web" {
					t.Fatal("untie event lost device identity")
				}
				if scope == "deviceID" && got[0].DeviceID != "0" {
					t.Fatal("untie event lost concrete device identity")
				}
				if err := api.untie(); err != nil || len(events()) != 1 || storage.deletes != 2 {
					t.Fatalf("repeated untie = %v, events=%d, delete attempts=%d", err, len(events()), storage.deletes)
				}
			})
		}
	}
}
