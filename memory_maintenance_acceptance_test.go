package dtoken

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/pool/ants"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemoryRealPoolMaintenance checks all related records after an actual worker finishes. TestMemoryRealPoolMaintenance 在真实工作线程完成后检查全部关联记录。
func TestMemoryRealPoolMaintenance(t *testing.T) {
	for _, scenario := range []string{"short session", "long session", "permanent session", "disabled activity", "above threshold", "interval blocked", "missing detail", "expired before worker"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			worker, err := ants.NewRenewPoolManagerWithConfig(ants.DefaultRenewPoolConfig().SetMinSize(1).SetMaxSize(1))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(worker.Stop)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			pool := &memoryWorkerBarrier{Pool: worker, gate: gate, started: make(chan struct{}), done: make(chan struct{})}
			storage := memory.NewStorage()
			auth, err := NewBuilder().Storage(storage).SetPool(pool).IsPrintBanner(false).IsLog(false).
				IsShare(false).Timeout(300).ActiveTimeout(60).DynamicActiveTimeout(true).
				AutoRenew(true).RenewMaxRefresh(60).RenewInterval(30).BuildInstance()
			if err != nil {
				release()
				t.Fatal(err)
			}
			t.Cleanup(auth.Close)
			t.Cleanup(release)
			opts := LoginOptions{LoginID: "worker", Token: "worker-token", Extra: map[string]any{"payload": "preserve"}}
			if scenario == "disabled activity" {
				opts.ActiveTimeout = -1
			}
			token, err := auth.Login(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			cfg := auth.Config()
			ns := utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType)
			keys, err := storage.Keys(ctx, ns+"*")
			if err != nil || len(keys) != 6 {
				t.Fatalf("initial records = %v, %v", keys, err)
			}
			initialTTL := 30 * time.Second
			if scenario == "above threshold" {
				initialTTL = 2 * time.Minute
			}
			for _, key := range keys {
				if err := storage.Expire(ctx, key, initialTTL); err != nil {
					t.Fatal(err)
				}
			}
			sessionTTL := initialTTL
			if scenario == "long session" {
				sessionTTL = time.Hour
				if err := storage.Expire(ctx, ns+"session:worker", sessionTTL); err != nil {
					t.Fatal(err)
				}
			} else if scenario == "permanent session" {
				sessionTTL = contract.TTLNoExpire
				if err := storage.Persist(ctx, ns+"session:worker"); err != nil {
					t.Fatal(err)
				}
			}
			old := time.Now().Add(-10 * time.Second).Unix()
			var activity any = old
			if scenario == "disabled activity" {
				activity = fmt.Sprintf("%d,-1", old)
			}
			if err := storage.Set(ctx, ns+"active:"+token, activity, initialTTL); err != nil {
				t.Fatal(err)
			}
			if scenario != "interval blocked" {
				if err := storage.Delete(ctx, ns+"renew:"+token); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "missing detail" {
				for _, key := range keys {
					if strings.HasPrefix(key, ns+"token-detail:") {
						if err := storage.Delete(ctx, key); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			var renewals atomic.Int64
			auth.EventManager().RegisterFunc(listener.EventRenew, func(*listener.EventData) { renewals.Add(1) })
			before := captureMemoryNamespace(t, storage, ns)
			if err := auth.CheckLogin(ctx, token); err != nil {
				t.Fatal(err)
			}
			select {
			case <-pool.started:
			case <-time.After(5 * time.Second):
				t.Fatal("real worker did not start")
			}
			assertMemoryNamespaceUnchanged(t, storage, ns, before)
			if renewals.Load() != 0 {
				t.Fatal("renewal was reported before maintenance ran")
			}
			if scenario == "expired before worker" {
				if err := storage.Expire(ctx, ns+"token:"+token, 0); err != nil {
					t.Fatal(err)
				}
				before = captureMemoryNamespace(t, storage, ns)
			}
			release()
			select {
			case <-pool.done:
			case <-time.After(5 * time.Second):
				t.Fatal("real maintenance task did not finish")
			}
			renewed := scenario == "short session" || scenario == "long session" || scenario == "permanent session" || scenario == "disabled activity"
			wantEvents := int64(0)
			if renewed {
				wantEvents = 1
			}
			if renewals.Load() != wantEvents {
				t.Fatalf("renewal events = %d, want %d", renewals.Load(), wantEvents)
			}
			if scenario == "expired before worker" {
				assertMemoryNamespaceUnchanged(t, storage, ns, before)
				if auth.IsLogin(ctx, token) {
					t.Fatal("worker revived an expired primary record")
				}
				return
			}
			after := captureMemoryNamespace(t, storage, ns)
			for key, value := range before.values {
				wantTTL := before.ttls[key]
				if renewed {
					wantTTL = 5 * time.Minute
					if key == ns+"session:worker" && (sessionTTL == contract.TTLNoExpire || sessionTTL > wantTTL) {
						wantTTL = sessionTTL
					}
				}
				assertMemoryLifetime(t, storage, key, wantTTL, before.at)
				if key != ns+"active:"+token && !reflect.DeepEqual(value, after.values[key]) {
					t.Fatalf("maintenance rewrote %s", key)
				}
			}
			active := after.values[ns+"active:"+token]
			if scenario == "disabled activity" {
				if active != activity {
					t.Fatalf("disabled activity changed: %v -> %v", activity, active)
				}
			} else if at, err := utils.ToInt64(active); err != nil || at < before.at.Unix() {
				t.Fatalf("accepted activity not recorded: %v, %v", active, err)
			}
			if renewed {
				assertMemoryLifetime(t, storage, ns+"renew:"+token, 30*time.Second, before.at)
			}
			wantKeys := len(before.values)
			if renewed {
				// Successful renewal recreates the removed interval marker. 成功续期重建已删除的间隔标记。
				wantKeys++
			}
			if len(after.values) != wantKeys {
				t.Fatalf("unexpected records after maintenance: %v", after.values)
			}
		})
	}
}

// memoryWorkerBarrier controls an actual worker and reports completion after the task returns. memoryWorkerBarrier 控制真实工作线程，并在任务返回后报告完成。
type memoryWorkerBarrier struct {
	contract.Pool
	gate    <-chan struct{}
	started chan struct{}
	done    chan struct{}
}

// Submit delegates admission to the real pool and observes its single test task. Submit 将接收交给真实池，并观察单个测试任务。
func (p *memoryWorkerBarrier) Submit(task func()) error {
	return p.Pool.Submit(func() {
		close(p.started)
		<-p.gate
		task()
		close(p.done)
	})
}
