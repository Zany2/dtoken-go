// @Author daixk 2025/12/22 15:56:00
package chi

import (
	"net/http"

	adapter "github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/internal/httpadapter"
)

// ChiContext adapts Chi's standard HTTP requests. ChiContext 适配 Chi 的标准 HTTP 请求。
type ChiContext struct{ httpadapter.Context }

// NewChiContext creates a request adapter. NewChiContext 创建请求上下文适配器。
func NewChiContext(w http.ResponseWriter, r *http.Request) adapter.RequestContext {
	return &ChiContext{httpadapter.NewContext(w, r)}
}
