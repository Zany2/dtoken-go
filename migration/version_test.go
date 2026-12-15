package migration

import (
	"context"
	"errors"
	"testing"
	"time"

	dtoken "github.com/Zany2/dtoken-go"
	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/nonce"
	"github.com/Zany2/dtoken-go/storage/memory"
)

func TestAuthUpgradeSamePrefixMatchesRuntimeAndCapabilities(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	codec := jsoncodec.NewJSONSerializer()
	putEncoded(t, store, codec, "same:user:token:legacy", adapter.TokenInfo{AuthType: "user:", LoginID: "account", Timeout: -1, ActiveTimeout: -1}, 0)
	putEncoded(t, store, codec, "same:user:disable:banned", adapter.DisableInfo{DisableReason: "keep"}, 0)
	put(t, store, "same:user:nonce:challenge", time.Now().Unix(), time.Hour)
	auth, err := dtoken.NewBuilder().AuthType("user").KeyPrefix("same:").Storage(store).SetCodec(codec).AutoRenew(false).DynamicActiveTimeout(true).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	challenges, err := nonce.NewDefaultNonceManager("user:", "same:", store)
	if err != nil {
		t.Fatal(err)
	}
	if auth.IsLogin(ctx, "legacy") || auth.IsDisable(ctx, "banned") || challenges.Verify(ctx, "challenge") {
		t.Fatal("runtime read the unversioned namespace")
	}
	if !store.Exists(ctx, "same:user:nonce:challenge") {
		t.Fatal("legacy nonce consumed before migration")
	}

	plan, err := PrepareAuthUpgrade(ctx, store, Options{AuthType: "user", SourcePrefix: "same:", TargetPrefix: "same:"}, codec)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got.SourceNamespace != "same:user:" || got.TargetNamespace != "same:user:v2:" || got.Records != 5 {
		t.Fatalf("summary = %+v", got)
	}
	if result, err := plan.Apply(ctx); err != nil || result.Written != 5 {
		t.Fatalf("Apply = %+v, %v", result, err)
	}
	if !auth.IsLogin(ctx, "legacy") || !auth.IsDisable(ctx, "banned") || !challenges.Verify(ctx, "challenge") {
		t.Fatal("runtime cannot read migrated auth/capability data")
	}
	if challenges.Verify(ctx, "challenge") || !store.Exists(ctx, "same:user:nonce:challenge") {
		t.Fatal("nonce consumed the source or allowed a replay")
	}
	token, err := auth.LoginID(ctx, "new-account")
	if err != nil {
		t.Fatal(err)
	}
	if !store.Exists(ctx, "same:user:v2:token:"+token) || store.Exists(ctx, "same:user:token:"+token) {
		t.Fatal("login wrote an unversioned key")
	}
}

func TestAuthUpgradeRejectsOccupiedVersionedTarget(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	codec := jsoncodec.NewJSONSerializer()
	put(t, store, "same:user:v2:custom:value", "keep", 0)
	plan, err := PrepareAuthUpgrade(ctx, store, Options{AuthType: "user", SourcePrefix: "same:", TargetPrefix: "same:"}, codec)
	if !errors.Is(err, ErrDestinationNotEmpty) || plan != nil {
		t.Fatalf("occupied target = %v, %v", plan, err)
	}
	value, err := store.Get(ctx, "same:user:v2:custom:value")
	if err != nil || value != "keep" {
		t.Fatalf("occupied data changed: %v, %v", value, err)
	}
}

func TestAuthUpgradeExcludesCurrentSourceSubtree(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	codec := jsoncodec.NewJSONSerializer()
	putEncoded(t, store, codec, "old:user:token:legacy", adapter.TokenInfo{LoginID: "account"}, time.Hour)
	put(t, store, "old:user:v2:custom:value", "current", 0)
	plan, err := PrepareAuthUpgrade(ctx, store, copyOptions(), codec)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got.Records != 2 {
		t.Fatalf("copied versioned source data: %+v", got)
	}
	if result, err := plan.Apply(ctx); err != nil || result.Written != 2 {
		t.Fatalf("Apply = %+v, %v", result, err)
	}
	if store.Exists(ctx, "new:user:v2:v2:custom:value") || !store.Exists(ctx, "old:user:v2:custom:value") {
		t.Fatal("current source subtree moved or nested")
	}
}

// TestRuntimeTokenUpgradeRejectsSameNamespace rejects equivalent prefixes before scanning. TestRuntimeTokenUpgradeRejectsSameNamespace 验证扫描前拒绝等价前缀。
func TestRuntimeTokenUpgradeRejectsSameNamespace(t *testing.T) {
	store := &plainStorage{keys: func(context.Context, string) ([]string, error) {
		t.Fatal("scanned overlapping namespaces")
		return nil, nil
	}}
	opts := Options{AuthType: "user", SourcePrefix: " old ", TargetPrefix: "old:"}
	plan, err := PrepareRuntimeTokenUpgrade(context.Background(), store, opts, jsoncodec.NewJSONSerializer())
	if !errors.Is(err, derror.ErrInvalidParam) || plan != nil {
		t.Fatalf("plan=%v err=%v", plan, err)
	}
}

// TestRuntimeTokenUpgradeKeepsDetailTTL preserves an independent detail deadline when filling in AuthType. TestRuntimeTokenUpgradeKeepsDetailTTL 验证补齐 AuthType 时保留详情独立的截止时间。
func TestRuntimeTokenUpgradeKeepsDetailTTL(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	const original = "dtk:2:0:7:account3:web0:4:life0:3600:0:1:0:"
	put(t, store, "old:user:v2:token:a", "dtm:1:i:life\naccount", 0)
	put(t, store, "old:user:v2:token-detail:life", original, time.Hour)
	plan, err := PrepareRuntimeTokenUpgrade(ctx, store, copyOptions(), jsoncodec.NewJSONSerializer())
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got.Records != 2 || got.UpgradedTokens != 1 || got.Expiring != 1 || got.Permanent != 1 {
		t.Fatalf("summary = %+v", got)
	}
	if result, err := plan.Apply(ctx); err != nil || result.Written != 2 {
		t.Fatalf("Apply = %+v, %v", result, err)
	}
	if ttl, err := store.TTL(ctx, "new:user:v2:token-detail:life"); err != nil || ttl <= 0 || ttl > time.Hour {
		t.Fatalf("detail TTL = %v, %v", ttl, err)
	}
	if value, err := store.Get(ctx, "new:user:v2:token-detail:life"); err != nil || value != "dtk:2:5:user:7:account3:web0:4:life0:3600:0:1:0:" {
		t.Fatalf("converted detail = %v, %v", value, err)
	}
	if value, err := store.Get(ctx, "old:user:v2:token-detail:life"); err != nil || value != original {
		t.Fatalf("source detail = %v, %v", value, err)
	}
}

// TestRuntimeTokenUpgradeSplitsExistingCompactCredentials verifies stopped-writer upgrades from the previous versioned layout. TestRuntimeTokenUpgradeSplitsExistingCompactCredentials 验证停写后升级原有版本空间内的紧凑凭据。
func TestRuntimeTokenUpgradeSplitsExistingCompactCredentials(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	codec := jsoncodec.NewJSONSerializer()
	const old = "dtk:2:5:user:7:account3:web0:4:life0:3600:30:1:0:"
	put(t, store, "old:user:v2:token:legacy", old, time.Hour)
	put(t, store, "old:user:v2:active:legacy", time.Now().Unix(), time.Hour)
	plan, err := PrepareRuntimeTokenUpgrade(ctx, store, copyOptions(), codec)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got.Records != 3 || got.UpgradedTokens != 1 || got.UpdatedRefreshTokens != 0 {
		t.Fatalf("summary = %+v", got)
	}
	if _, err := plan.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if !store.Exists(ctx, "old:user:v2:token:legacy") || !store.Exists(ctx, "new:user:v2:token-detail:life") {
		t.Fatal("source lost or details missing")
	}
	auth, err := dtoken.NewBuilder().AuthType("user").KeyPrefix("new:").Storage(store).AutoRenew(false).DynamicActiveTimeout(true).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	if err := auth.CheckLogin(ctx, "legacy"); err != nil {
		t.Fatal(err)
	}
	if info, err := auth.GetTokenInfo(ctx, "legacy"); err != nil || info.LoginID != "account" || info.ActiveTimeout != 30 {
		t.Fatalf("detail = %+v, %v", info, err)
	}
	if _, err := PrepareRuntimeTokenUpgrade(ctx, store, copyOptions(), codec); !errors.Is(err, ErrDestinationNotEmpty) {
		t.Fatalf("occupied destination = %v", err)
	}
}

func TestTokenUpgradeRemainsUnversionedStaging(t *testing.T) {
	ctx := context.Background()
	store := memory.NewStorage()
	codec := jsoncodec.NewJSONSerializer()
	putEncoded(t, store, codec, "old:user:token:legacy", adapter.TokenInfo{LoginID: "account"}, time.Hour)
	plan, err := PrepareTokenUpgrade(ctx, store, copyOptions(), codec)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got.TargetNamespace != "new:user:" {
		t.Fatalf("staging namespace = %+v", got)
	}
	if _, err := plan.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if !store.Exists(ctx, "new:user:token:legacy") || store.Exists(ctx, "new:user:v2:token:legacy") {
		t.Fatal("staging unexpectedly performed runtime cutover")
	}
}
