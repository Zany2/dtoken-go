// Package httpbindingtest shares binding assertions used only by framework integration tests. 包 httpbindingtest 共享仅供框架集成测试使用的绑定断言。
package httpbindingtest

import (
	"context"
	"errors"
	"testing"

	"github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/nonce"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// Run checks native request rebinding with real Memory authentication and Nonce services. Run 使用真实 Memory 认证及 Nonce 服务检查原生请求重新绑定。
func Run(t *testing.T, newBinding func(*testing.T, string, string) func(*manager.Manager) *corecontext.DTokenContext) {
	t.Helper()
	for _, action := range []string{"same_manager", "switch_manager", "replace_capabilities", "clear_capabilities"} {
		t.Run(action, func(t *testing.T) {
			ctx := context.Background()
			storage := memory.NewStorage()
			var auths []*dtoken.Auth
			var services []*nonce.Service
			for _, name := range []string{"first", "second"} {
				auth, err := dtoken.NewBuilder().AuthType(name).TokenName("X-Test-Token").Storage(storage).
					IsLog(false).IsPrintBanner(false).AsyncEvent(false).AutoRenew(false).ActiveTimeout(-1).BuildInstance()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(auth.Close)
				auths = append(auths, auth)
				if _, err := auth.Login(ctx, dtoken.LoginOptions{LoginID: name, Token: "same-token"}); err != nil {
					t.Fatal(err)
				}
				cfg := auth.Config()
				n, err := nonce.NewDefaultNonceManager(cfg.AuthType, cfg.KeyPrefix, storage)
				if err != nil {
					t.Fatal(err)
				}
				services = append(services, nonce.NewService(n, nil))
			}
			bind := newBinding(t, "X-Test-Token", "same-token")
			resolverCalls := 0
			resolver := func(names ...string) (*manager.Manager, error) {
				resolverCalls++
				if len(names) == 1 && names[0] == "second" {
					return auths[1].Manager(), nil
				}
				return nil, derror.ErrManagerNotFound
			}
			original := bind(auths[0].Manager()).WithCapabilities(&corecontext.Capabilities{Nonce: services[0]}).WithManagerResolver(resolver)
			original.GetRequestContext().Set("binding-marker", "keep")
			if id, err := original.Auth().GetLoginID(ctx); err != nil || id != "first" {
				t.Fatalf("initial identity = %q, %v", id, err)
			}
			target := auths[0]
			wantID := "first"
			wantService := services[0]
			if action == "switch_manager" || action == "replace_capabilities" {
				target = auths[1]
				wantID = "second"
				wantService = nil
			}
			scope := bind(target.Manager()).WithCapabilities(nil)
			if action == "replace_capabilities" {
				scope.WithCapabilities(&corecontext.Capabilities{Nonce: services[1]})
				wantService = services[1]
			} else if action == "clear_capabilities" {
				scope.WithCapabilities(&corecontext.Capabilities{})
				wantService = nil
			}
			if scope.GetManager() != target.Manager() {
				t.Fatal("wrong bound manager")
			}
			if id, err := scope.Auth().GetLoginID(ctx); err != nil || id != wantID {
				t.Fatalf("rebound identity = %q, %v", id, err)
			}
			if value, found := scope.GetRequestContext().Get("binding-marker"); !found || value != "keep" {
				t.Fatal("rebinding lost request values")
			}
			if scope.GetManagerResolver() == nil {
				t.Fatal("rebinding discarded resolver")
			}
			if got, err := scope.GetManagerResolver()("second"); err != nil || got != auths[1].Manager() || resolverCalls != 1 {
				t.Fatalf("resolver = %p, %v, calls=%d", got, err, resolverCalls)
			}
			value, err := scope.Nonce().Generate(ctx)
			if wantService == nil {
				if value != "" || !errors.Is(err, derror.ErrModuleNotEnabled) {
					t.Fatalf("unbound capability = %q, %v", value, err)
				}
			} else {
				if err != nil || !wantService.IsNonceValid(ctx, value) {
					t.Fatalf("bound capability = %q, %v", value, err)
				}
				foreign := services[1]
				if wantService == services[1] {
					foreign = services[0]
				}
				if foreign.IsNonceValid(ctx, value) {
					t.Fatal("nonce leaked across namespaces")
				}
				if ttl, err := scope.Nonce().GetTTL(ctx, value); err != nil || ttl <= 0 {
					t.Fatalf("persisted nonce TTL = %d, %v", ttl, err)
				}
				if err := scope.Nonce().VerifyAndConsume(ctx, value); err != nil {
					t.Fatal(err)
				}
				if wantService.IsNonceValid(ctx, value) {
					t.Fatal("consumed nonce survived")
				}
			}
			if target != auths[0] {
				if original.GetManager() != auths[0].Manager() {
					t.Fatal("switch mutated original manager")
				}
				value, err := original.Nonce().Generate(ctx)
				if err != nil || !services[0].VerifyNonce(ctx, value) {
					t.Fatalf("switch mutated original capability: %v", err)
				}
			}
		})
	}
}
