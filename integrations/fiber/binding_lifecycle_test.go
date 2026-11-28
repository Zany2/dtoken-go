package fiber

import (
	"testing"

	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
	native "github.com/gofiber/fiber/v2"
	"github.com/valyala/fasthttp"
)

// TestMemoryCapabilityRebinding checks native request ownership and service isolation. TestMemoryCapabilityRebinding 验证原生请求归属与服务隔离。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*manager.Manager) *corecontext.DTokenContext {
		app := native.New()
		raw := &fasthttp.RequestCtx{}
		raw.Request.SetRequestURI("/")
		raw.Request.Header.Set(name, token)
		c := app.AcquireCtx(raw)
		t.Cleanup(func() { app.ReleaseCtx(c) })
		return func(mgr *manager.Manager) *corecontext.DTokenContext {
			return getDTokenContext(c, mgr)
		}
	})
}
