package gf

import (
	"net/http/httptest"
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	"github.com/gogf/gf/v2/net/ghttp"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		c := &ghttp.Request{Request: httptest.NewRequest("GET", "/", nil)}
		c.Header.Set(name, token)
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			return getDContext(c, mgr)
		}
	})
}
