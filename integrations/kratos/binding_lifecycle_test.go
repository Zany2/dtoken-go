package kratos

import (
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	"github.com/go-kratos/kratos/v2/transport"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		ctx, _ := newKratosReviewContext(transport.KindHTTP, name, token)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			scope, next := getDTokenContext(ctx, mgr)
			ctx = next
			return scope
		}
	})
}
