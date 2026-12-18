package gf

import (
	"sync"

	authcheck "github.com/Zany2/dtoken-go/httpauth"
	"github.com/Zany2/dtoken-go/internal/accessrule"
	"github.com/gogf/gf/v2/net/ghttp"
	"github.com/gogf/gf/v2/util/gmeta"
)

// metaRule contains only static route data, never a token or manager. metaRule 只保存静态路由规则，不保存 Token 或 Manager。
type metaRule struct {
	authType string
	request  authcheck.Request
	access   authcheck.AccessOptions
	err      error
}

// loadMetaRule caches static rules per registered handler, independent of path values. loadMetaRule 按注册的处理器缓存静态规则，不受路径参数影响。
func loadMetaRule(cache *sync.Map, route *ghttp.HandlerItemParsed) *metaRule {
	if route == nil || route.Handler == nil {
		return nil
	}
	handler := route.Handler
	cached, ok := cache.Load(handler)
	if !ok {
		// Publish the initializer before inspecting the signature so concurrent first requests share the work. 先发布初始化函数，让并发首请求共享一次反射解析。
		initRule := sync.OnceValue(func() *metaRule {
			fn := handler.Info.Type
			if fn == nil || fn.NumIn() != 2 {
				return nil
			}

			// GetMetaTag returns "" for both missing and explicitly empty tags. GetMetaTag 无法区分未声明和显式空值。
			return parseMetaRule(gmeta.Data(fn.In(1)))
		})
		cached, _ = cache.LoadOrStore(handler, initRule)
	}
	return cached.(func() *metaRule)()
}

// parseMetaRule infers login from any required grant or restriction check. parseMetaRule 在要求角色、权限或封禁检查时隐式启用登录校验。
func parseMetaRule(tags map[string]string) *metaRule {
	parsed, err := accessrule.Parse(tags, "g.Meta")
	return &metaRule{authType: parsed.AuthType, request: parsed.Request, access: parsed.Access, err: err}
}
