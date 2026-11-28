package engine

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TestManagerScopedRetirementClearsInactiveDetails verifies inactive permanent credentials are fully removed without changing unrelated lifecycles or events. TestManagerScopedRetirementClearsInactiveDetails 验证永久凭据不活跃后被完整清理，不改变无关生命周期和事件。
func TestManagerScopedRetirementClearsInactiveDetails(t *testing.T) {
	ctx := context.Background()
	for _, operation := range []string{"kickout", "replace"} {
		for _, scope := range []string{"account", "device", "deviceID"} {
			for _, extra := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/extra=%v", operation, scope, extra), func(t *testing.T) {
					mgr := newTestManager(t, func(cfg *config.Config) {
						cfg.Timeout = config.NoLimit
						cfg.ActiveTimeout = 60
						cfg.IsShare, cfg.IsConcurrent, cfg.MaxLoginCount = false, true, config.NoLimit
					})
					const loginID = "inactive-retirement"
					opts := LoginOptions{LoginID: loginID, Device: "web", DeviceID: "0"}
					if extra {
						opts.Extra = map[string]any{"tenant": "test"}
					}
					pair, err := mgr.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: opts})
					if err != nil {
						t.Fatal(err)
					}
					record, err := mgr.getTokenRecord(ctx, pair.AccessToken)
					if err != nil {
						t.Fatal(err)
					}
					detailKey := mgr.getTokenDetailKey(record.AccessID)
					if ttl, err := mgr.storage.TTL(ctx, detailKey); err != nil || ttl != adapter.TTLNoExpire {
						t.Fatalf("detail TTL = %v, %v, want permanent", ttl, err)
					}
					otherToken, err := mgr.Login(ctx, loginID, "mobile", "1")
					if err != nil {
						t.Fatal(err)
					}
					otherRecord, err := mgr.getTokenRecord(ctx, otherToken)
					if err != nil {
						t.Fatal(err)
					}

					// Age only activity so the permanent primary and detail still exist at retirement. 仅回拨活跃时间，确保下线时永久主键和详情仍然存在。
					if err = mgr.storage.Set(ctx, mgr.getActiveKey(pair.AccessToken), time.Now().Add(-2*time.Minute).Unix(), 0); err != nil {
						t.Fatal(err)
					}
					storage := &retirementCostStorage{Storage: mgr.storage, gets: make(map[string]int), sessionKey: mgr.getSessionKey(loginID)}
					mgr.storage = storage
					events := registerTerminalLifecycleEvents(mgr)
					run := retirementOperation(mgr, ctx, operation, scope, loginID, pair.AccessToken)
					if err = run(); err != nil {
						t.Fatal(err)
					}

					// Cleanup must reuse the checked record rather than fetch credentials or extensions again. 清理必须复用已核对记录，不再次获取凭据或扩展数据。
					extraKey := mgr.getTokenExtraKey(record.AccessID)
					if storage.gets[mgr.getTokenKey(pair.AccessToken)] != 1 || storage.gets[detailKey] != 1 || storage.gets[extraKey] != 0 {
						t.Fatalf("primary/detail/extra reads = %d/%d/%d, want 1/1/0", storage.gets[mgr.getTokenKey(pair.AccessToken)], storage.gets[detailKey], storage.gets[extraKey])
					}
					for _, key := range []string{mgr.getTokenKey(pair.AccessToken), detailKey, extraKey, mgr.getActiveKey(pair.AccessToken), mgr.getRenewKey(pair.AccessToken), mgr.getTokenRefreshKey(pair.AccessToken), mgr.getRefreshTokenKey(pair.RefreshToken)} {
						if storage.Exists(ctx, key) {
							t.Fatalf("retained inactive credential key %q", key)
						}
					}

					wantEvents := 0
					if scope == "account" {
						wantErr, wantEvent := derror.ErrTokenKickout, listener.EventKickout
						if operation == "replace" {
							wantErr, wantEvent = derror.ErrTokenReplaced, listener.EventReplace
						}
						if _, err = mgr.getTokenRecord(ctx, otherToken); !errors.Is(err, wantErr) {
							t.Fatalf("active terminal state = %v, want %v", err, wantErr)
						}
						if storage.Exists(ctx, mgr.getSessionKey(loginID)) || storage.Exists(ctx, mgr.getTokenDetailKey(otherRecord.AccessID)) {
							t.Fatal("account retirement retained Session or active terminal detail")
						}
						gotEvents := events()
						wantEvents = 2
						if len(gotEvents) != wantEvents || gotEvents[0].Event != listener.EventDestroySession || gotEvents[1].Event != wantEvent || gotEvents[1].Token != otherToken {
							t.Fatalf("account events = %+v, want destroy and one active terminal event", gotEvents)
						}
					} else {
						current, err := mgr.getTokenRecord(ctx, otherToken)
						if err != nil || current.AccessID != otherRecord.AccessID || current.Revoked {
							t.Fatalf("unselected lifecycle changed: record=%+v, error=%v", current, err)
						}
						tokens, err := mgr.GetTokenValueListByLoginID(ctx, loginID)
						if err != nil || len(tokens) != 1 || tokens[0] != otherToken {
							t.Fatalf("remaining terminals = %v, %v, want only unselected token", tokens, err)
						}
					}

					// Already inactive entries emit no new terminal transition, including repeated cleanup. 已不活跃条目不产生新的终端迁移事件，重复清理同样如此。
					if len(events()) != wantEvents {
						t.Fatalf("events = %+v, want %d", events(), wantEvents)
					}
					if err = run(); err != nil || len(events()) != wantEvents {
						t.Fatalf("repeat retirement = %v, events=%d, want %d", err, len(events()), wantEvents)
					}
				})
			}
		}
	}
}
