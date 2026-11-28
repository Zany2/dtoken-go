package dtoken

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/contract"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestMemorySameTokenNamespaceMaintenance verifies registry, queued renewal and retirement against shared storage. TestMemorySameTokenNamespaceMaintenance 使用共享存储验证注册表、排队续期与下线隔离。
func TestMemorySameTokenNamespaceMaintenance(t *testing.T) {
	DeleteAllManager()
	t.Cleanup(CloseAll)
	ctx := context.Background()
	storage := memory.NewStorage()
	userPool, adminPool := &memoryAcceptancePool{}, &memoryAcceptancePool{}
	base := NewBuilder().Storage(storage).IsPrintBanner(false).IsLog(false).IsShare(false).
		AutoRenew(true).RenewMaxRefresh(60).RenewInterval(30).ActiveTimeout(60).
		UseManagerOption(WithComponentOwnership(ComponentOwnership{Logger: true, Pool: true}))
	user, err := base.Clone().SetPool(userPool).Timeout(300).Build()
	if err != nil {
		t.Fatal(err)
	}
	// Drain queues before CloseAll waits for accepted tasks, even on assertion failure. 即使断言失败，也先执行队列再由 CloseAll 等待任务。
	t.Cleanup(userPool.runAll)
	admin, err := base.Clone().AuthType("admin").SetPool(adminPool).Timeout(600).DynamicActiveTimeout(true).Build()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(adminPool.runAll)
	const token = "identical-token"
	const loginID = "same-account"
	for _, tc := range []struct {
		name     string
		login    func(context.Context, LoginOptions) (string, error)
		override time.Duration
	}{
		{"user", Login, 0},
		{"admin", AuthType("admin").Login, -1},
	} {
		got, err := tc.login(ctx, LoginOptions{LoginID: loginID, Token: token, Device: "web", DeviceID: "browser", ActiveTimeout: tc.override, Extra: map[string]any{"owner": tc.name}})
		if err != nil || got != token {
			t.Fatalf("%s Login = %q, %v", tc.name, got, err)
		}
	}
	userNamespace := utils.StorageNamespace(user.Config().KeyPrefix, user.Config().AuthType)
	adminNamespace := utils.StorageNamespace(admin.Config().KeyPrefix, admin.Config().AuthType)
	if userNamespace == adminNamespace {
		t.Fatal("authentication namespaces collided")
	}
	userKeys, err := storage.Keys(ctx, userNamespace+"*")
	if err != nil {
		t.Fatal(err)
	}
	adminKeys, err := storage.Keys(ctx, adminNamespace+"*")
	if err != nil {
		t.Fatal(err)
	}
	if len(userKeys) != 6 || len(adminKeys) != 6 {
		t.Fatalf("login record counts = %d/%d, want 6/6", len(userKeys), len(adminKeys))
	}
	for _, tc := range []struct {
		auth  *Auth
		owner string
	}{{user, "user"}, {AuthType("admin"), "admin"}} {
		info, err := tc.auth.GetTokenInfo(ctx, token)
		if err != nil || info == nil || info.Extra["owner"] != tc.owner {
			t.Fatalf("%s identity = %+v, %v", tc.owner, info, err)
		}
	}
	userPool.runAll()
	adminPool.runAll()

	// Shorten credentials while preserving a longer user Session and a permanent admin Session. 缩短凭据有效期，保留更长的用户会话和永久管理员会话。
	for _, key := range append(append([]string{}, userKeys...), adminKeys...) {
		if err := storage.Expire(ctx, key, 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.Expire(ctx, userNamespace+"session:"+loginID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := storage.Persist(ctx, adminNamespace+"session:"+loginID); err != nil {
		t.Fatal(err)
	}
	oldActivity := time.Now().Add(-10 * time.Second).Unix()
	if err := storage.Set(ctx, userNamespace+"active:"+token, oldActivity, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	adminActivity := fmt.Sprintf("%d,-1", oldActivity)
	if err := storage.Set(ctx, adminNamespace+"active:"+token, adminActivity, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := storage.Delete(ctx, userNamespace+"renew:"+token, adminNamespace+"renew:"+token); err != nil {
		t.Fatal(err)
	}
	userRenewals, adminRenewals := 0, 0
	user.EventManager().RegisterFunc(listener.EventRenew, func(*listener.EventData) { userRenewals++ })
	admin.EventManager().RegisterFunc(listener.EventRenew, func(*listener.EventData) { adminRenewals++ })
	beforeAdmin := captureMemoryNamespace(t, storage, adminNamespace)
	started := time.Now()
	if err := CheckLogin(ctx, token); err != nil {
		t.Fatal(err)
	}
	if err := AuthType("admin").CheckLogin(ctx, token); err != nil {
		t.Fatal(err)
	}
	if pending, _, _ := userPool.Stats(); pending != 1 {
		t.Fatalf("user pending tasks = %d, want 1", pending)
	}
	if pending, _, _ := adminPool.Stats(); pending != 1 {
		t.Fatalf("admin pending tasks = %d, want 1", pending)
	}
	userPool.runAll()
	assertMemoryNamespaceUnchanged(t, storage, adminNamespace, beforeAdmin)
	for _, key := range userKeys {
		want := 5 * time.Minute
		if strings.HasPrefix(key, userNamespace+"session:") {
			want = time.Hour
		} else if strings.HasPrefix(key, userNamespace+"renew:") {
			want = 30 * time.Second
		}
		assertMemoryLifetime(t, storage, key, want, started)
	}
	if value, err := storage.Get(ctx, userNamespace+"active:"+token); err != nil || value == oldActivity {
		t.Fatalf("user activity did not advance: %v, %v", value, err)
	}
	if userRenewals != 1 || adminRenewals != 0 {
		t.Fatalf("renew events = %d/%d, want 1/0", userRenewals, adminRenewals)
	}

	// Logout invalidates queued work without touching another manager's same-token task. 注销使排队任务失效，不影响另一管理器的同值 Token 任务。
	if err := storage.Delete(ctx, userNamespace+"renew:"+token); err != nil {
		t.Fatal(err)
	}
	if err := storage.Expire(ctx, userNamespace+"token:"+token, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := CheckLogin(ctx, token); err != nil {
		t.Fatal(err)
	}
	if pending, _, _ := userPool.Stats(); pending != 1 {
		t.Fatalf("pending before logout = %d, want 1", pending)
	}
	if err := LogoutByToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	userPool.runAll()
	user.Close()
	assertMemoryNamespaceUnchanged(t, storage, adminNamespace, beforeAdmin)
	for _, key := range userKeys {
		if storage.Exists(ctx, key) {
			t.Fatalf("logout or stale maintenance retained %s", key)
		}
	}
	if !user.IsClosed() || admin.IsClosed() || userRenewals != 1 {
		t.Fatal("closing user affected admin or stale renewal emitted success")
	}
	adminPool.runAll()
	for _, key := range adminKeys {
		want := 10 * time.Minute
		if strings.HasPrefix(key, adminNamespace+"session:") {
			want = contract.TTLNoExpire
		} else if strings.HasPrefix(key, adminNamespace+"renew:") {
			want = 30 * time.Second
		}
		assertMemoryLifetime(t, storage, key, want, started)
	}
	if value, err := storage.Get(ctx, adminNamespace+"active:"+token); err != nil || value != adminActivity {
		t.Fatalf("disabled activity policy changed: %v, %v", value, err)
	}
	if adminRenewals != 1 || !AuthType("admin").IsLogin(ctx, token) || IsLogin(ctx, token) {
		t.Fatal("surviving namespace lost its renewal or registry routing")
	}
}

// memoryNamespaceSnapshot captures values and deadlines without retaining mutable byte buffers. memoryNamespaceSnapshot 记录值与截止时间，不保留可变字节缓冲区。
type memoryNamespaceSnapshot struct {
	values map[string]any
	ttls   map[string]time.Duration
	at     time.Time
}

// captureMemoryNamespace snapshots stored state to detect unintended writes across auth scopes. captureMemoryNamespace 获取存储快照，用于检测认证作用域间的意外写入。
func captureMemoryNamespace(t *testing.T, storage *memory.Storage, namespace string) memoryNamespaceSnapshot {
	t.Helper()
	ctx := context.Background()
	keys, err := storage.Keys(ctx, namespace+"*")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := memoryNamespaceSnapshot{values: make(map[string]any), ttls: make(map[string]time.Duration), at: time.Now()}
	for _, key := range keys {
		value, err := storage.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if data, ok := value.([]byte); ok {
			value = append([]byte(nil), data...)
		}
		snapshot.values[key] = value
		ttl, err := storage.TTL(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		snapshot.ttls[key] = ttl
	}
	return snapshot
}

// assertMemoryNamespaceUnchanged checks both values and remaining lifetimes after unrelated operations. assertMemoryNamespaceUnchanged 在无关操作后检查值与剩余有效期均未改变。
func assertMemoryNamespaceUnchanged(t *testing.T, storage *memory.Storage, namespace string, before memoryNamespaceSnapshot) {
	t.Helper()
	after := captureMemoryNamespace(t, storage, namespace)
	if !reflect.DeepEqual(before.values, after.values) {
		t.Fatalf("namespace %s changed: before=%v after=%v", namespace, before.values, after.values)
	}
	for key, ttl := range before.ttls {
		assertMemoryLifetime(t, storage, key, ttl, before.at)
	}
}
