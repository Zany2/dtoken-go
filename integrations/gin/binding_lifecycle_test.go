package gin

import (
	"net/http/httptest"
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	native "github.com/gin-gonic/gin"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		c, _ := native.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/", nil)
		c.Request.Header.Set(name, token)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			return getDContext(c, mgr)
		}
	})
}
