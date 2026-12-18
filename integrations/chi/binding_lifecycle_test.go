package chi

import (
	"net/http/httptest"
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(name, token)
		c := NewChiContext(httptest.NewRecorder(), req).(*ChiContext)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			c = NewChiContext(c.GetRawResponseWriter(), c.GetRawRequest()).(*ChiContext)
			return getDTokenContext(c, mgr)
		}
	})
}
