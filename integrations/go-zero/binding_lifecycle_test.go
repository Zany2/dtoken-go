package gozero

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/internal/httpbindingtest"
)

// TestMemoryCapabilityRebinding checks service and resolver ownership across middleware bindings. TestMemoryCapabilityRebinding 检查中间件重新绑定时的服务与解析器归属。
func TestMemoryCapabilityRebinding(t *testing.T) {
	httpbindingtest.Run(t, func(t *testing.T, name, token string) func(*dtoken.Manager) *DTokenContext {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(name, token)
		var scope *DTokenContext
		return func(mgr *dtoken.Manager) *DTokenContext {
			if scope != nil {
				req = scope.GetRequestContext().(contract.RequestContextExt).GetRawRequest()
			}
			scope = nil
			RegisterDTokenContextMiddleware(WithManager(mgr))(func(w http.ResponseWriter, r *http.Request) {
				scope, _ = GetDTokenContext(r)
			})(httptest.NewRecorder(), req)
			if scope == nil {
				t.Fatal("missing scope")
			}
			return scope
		}
	})
}
