package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestTerminalDetailQueryReadsCredentialOnce checks read costs and rejected-query maintenance boundaries. TestTerminalDetailQueryReadsCredentialOnce 检查凭据读取次数及失败查询的维护边界。
func TestTerminalDetailQueryReadsCredentialOnce(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"valid", "active", "missing detail", "missing session", "stale terminal", "read failure"} {
		t.Run(state, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) {
				if state == "active" {
					cfg.ActiveTimeout = 60
				}
			})
			token, err := mgr.LoginWithOptions(ctx, LoginOptions{
				LoginID: "terminal-detail-query", Device: "web", DeviceID: "browser",
				Extra: map[string]any{"unused": "token extension"}, TerminalExtra: map[string]any{"label": "browser"},
			})
			if err != nil {
				t.Fatal(err)
			}
			record, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			detailKey, sessionKey := mgr.getTokenDetailKey(record.AccessID), mgr.getSessionKey(record.LoginID)
			wantSessionReads := 1
			var wantErr error
			switch state {
			case "missing detail":
				err = mgr.storage.Delete(ctx, detailKey)
				wantErr, wantSessionReads = derror.ErrInvalidToken, 0
			case "missing session":
				err = mgr.storage.Delete(ctx, sessionKey)
				wantErr = derror.ErrInvalidToken
			case "stale terminal":
				sess, readErr := mgr.getSession(ctx, record.LoginID)
				if readErr != nil {
					t.Fatal(readErr)
				}
				sess.TerminalInfos[0].Index++
				err = mgr.saveToStorage(ctx, sessionKey, *sess)
				wantErr = derror.ErrInvalidToken
			case "read failure":
				wantErr, wantSessionReads = derror.ErrStorageUnavailable, 0
			}
			if err != nil {
				t.Fatal(err)
			}
			storage := &retirementCostStorage{Storage: mgr.storage, gets: make(map[string]int), sessionKey: sessionKey}
			if state == "read failure" {
				storage.failGetKey = detailKey
			}
			mgr.storage = storage
			pool := &managerQueuedMaintenancePool{}
			mgr.pool = pool
			t.Cleanup(pool.runAll)
			info, err := mgr.GetTerminalInfoByToken(ctx, token)
			if !errors.Is(err, wantErr) || (info == nil) != (wantErr != nil) {
				t.Fatalf("terminal = %+v, %v, want error %v", info, err, wantErr)
			}
			if info != nil && (info.Token != token || info.DeviceID != "browser" || info.Extra["label"] != "browser") {
				t.Fatalf("terminal data changed: %+v", info)
			}
			wantActiveReads, wantTasks := 0, 0
			if state == "active" {
				wantActiveReads, wantTasks = 1, 1
			}
			for key, want := range map[string]int{
				mgr.getTokenKey(token): 1, detailKey: 1, sessionKey: wantSessionReads,
				mgr.getTokenExtraKey(record.AccessID): 0, mgr.getActiveKey(token): wantActiveReads,
			} {
				if storage.gets[key] != want {
					t.Fatalf("Get(%q) count = %d, want %d", key, storage.gets[key], want)
				}
			}
			if pool.taskCount() != wantTasks || storage.sessionWrites != 0 || len(storage.deletes) != 0 {
				t.Fatalf("tasks/writes/deletes = %d/%d/%d, want %d/0/0", pool.taskCount(), storage.sessionWrites, len(storage.deletes), wantTasks)
			}
		})
	}
}

// TestTerminalDetailQueryRechecksTimeout verifies the optimized query reloads lifecycle and Session before timeout cleanup. TestTerminalDetailQueryRechecksTimeout 验证优化后的查询在超时清理前重新加载生命周期与 Session。
func TestTerminalDetailQueryRechecksTimeout(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"confirmed", "refreshed", "reused token"} {
		t.Run(state, func(t *testing.T) {
			mgr := newTestManager(t, func(cfg *config.Config) {
				cfg.ActiveTimeout = 60
				cfg.IsShare, cfg.IsConcurrent, cfg.MaxLoginCount = false, true, config.NoLimit
			})
			token, err := mgr.Login(ctx, "terminal-timeout-query", "web", "browser")
			if err != nil {
				t.Fatal(err)
			}
			record, err := mgr.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			if err = mgr.storage.Set(ctx, mgr.getActiveKey(token), time.Now().Add(-2*time.Minute).Unix(), time.Hour); err != nil {
				t.Fatal(err)
			}
			pool := &managerQueuedMaintenancePool{}
			mgr.pool = pool
			t.Cleanup(pool.runAll)
			storage := &managerAfterSessionReadStorage{Storage: mgr.storage, sessionKey: mgr.getSessionKey(record.LoginID)}
			mgr.storage = storage
			var events func() []*listener.EventData
			storage.afterRead = func() {
				if state == "refreshed" {
					if err := storage.Storage.Set(ctx, mgr.getActiveKey(token), time.Now().Unix(), time.Hour); err != nil {
						t.Fatal(err)
					}
					sess, err := mgr.getSession(ctx, record.LoginID)
					if err != nil {
						t.Fatal(err)
					}
					sess.TerminalInfos[0].Extra = map[string]any{"revision": "fresh"}
					if err = mgr.saveToStorage(ctx, storage.sessionKey, *sess); err != nil {
						t.Fatal(err)
					}
				} else if state == "reused token" {
					if err := storage.Storage.Delete(ctx, mgr.getTokenKey(token)); err != nil {
						t.Fatal(err)
					}
					if _, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: record.LoginID, Token: token, Device: "web", DeviceID: "browser"}); err != nil {
						t.Fatal(err)
					}
				}
				events = registerTerminalLifecycleEvents(mgr)
			}
			info, err := mgr.GetTerminalInfoByToken(ctx, token)
			if storage.afterRead != nil || events == nil {
				t.Fatal("Session read hook was not reached")
			}
			switch state {
			case "confirmed":
				if info != nil || !errors.Is(err, derror.ErrActiveTimeout) || mgr.storage.Exists(ctx, mgr.getTokenDetailKey(record.AccessID)) {
					t.Fatalf("confirmed timeout = %+v, %v, want cleanup and ErrActiveTimeout", info, err)
				}
				got := events()
				if len(got) != 2 || got[0].Event != listener.EventDestroySession || got[1].Event != listener.EventActiveTimeout {
					t.Fatalf("timeout events = %+v", got)
				}
			case "refreshed":
				if err != nil || info == nil || info.Extra["revision"] != "fresh" || pool.taskCount() != 1 || len(events()) != 0 {
					t.Fatalf("refreshed query = %+v, %v, tasks=%d, events=%d", info, err, pool.taskCount(), len(events()))
				}
			case "reused token":
				if info != nil || !errors.Is(err, derror.ErrInvalidToken) || len(events()) != 0 {
					t.Fatalf("reused query = %+v, %v, events=%d", info, err, len(events()))
				}
				current, err := mgr.getTokenRecord(ctx, token)
				if err != nil || current.AccessID == record.AccessID || current.Revoked {
					t.Fatalf("replacement lifecycle was not preserved: %+v, %v", current, err)
				}
			}
			if state != "refreshed" && pool.taskCount() != 0 {
				t.Fatal("failed terminal query scheduled maintenance")
			}
		})
	}
}
