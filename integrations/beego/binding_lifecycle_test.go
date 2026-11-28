package beego

import (
	"net/http/httptest"
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	native "github.com/beego/beego/v2/server/web/context"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(name, token)
		c := native.NewContext()
		c.Reset(httptest.NewRecorder(), req)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			return getDContext(c, mgr)
		}
	})
}
