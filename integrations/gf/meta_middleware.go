package gf

import (
	"context"
	"strings"
	"sync"

	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/gogf/gf/v2/net/ghttp"
)

// MetaAccessMiddleware enforces g.Meta auth, authType, role, permission, disable, service and level tags. MetaAccessMiddleware 读取 g.Meta 的 auth、authType、role、permission、disable、service 和 level 标签，未标记的路由公开访问。
func MetaAccessMiddleware(_ context.Context, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}
	defaultName := strings.TrimSpace(options.AuthType)
	var cache sync.Map
	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}
		rule := loadMetaRule(&cache, r.GetServeHandler())
		if rule == nil {
			nextRequest(r)
			return
		}
		if rule.err != nil {
			dispatchFail(r, options, rule.err)
			return
		}

		// An explicit authType alone binds a scope for public operations such as login. 单独指定 authType 时为登录等公开操作绑定体系。
		if !rule.request.CheckLogin && rule.authType == "" {
			nextRequest(r)
			return
		}
		name := rule.authType
		if name == "" {
			name = defaultName
		}
		mgr, err := resolveRequestManager(r, options.Manager, name, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		// Check the effective namespace whether selected by the route or by WithAuthType. 无论体系由路由还是 WithAuthType 指定，都要核对最终选择的名称。
		if name != "" && strings.TrimSuffix(manager.RuntimeConfig(mgr).AuthType, ":") != strings.TrimSuffix(name, ":") {
			dispatchFail(r, options, derror.ErrManagerNotFound)
			return
		}
		runAccessCheck(r, options, mgr, rule.request, rule.access)
	}
}
