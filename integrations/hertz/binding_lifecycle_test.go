package hertz

import (
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	native "github.com/cloudwego/hertz/pkg/app"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		c := native.NewContext(0)
		c.Request.SetRequestURI("/")
		c.Request.Header.Set(name, token)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			return getDTokenContext(c, mgr)
		}
	})
}
