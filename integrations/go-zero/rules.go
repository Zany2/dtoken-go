package gozero

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/httpauth"
	"github.com/Zany2/dtoken-go/internal/accessrule"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
	"github.com/zeromicro/go-zero/rest/router"
)

// RouteRule describes one registered HTTP route or a native middleware's requirements. RouteRule 描述已注册的 HTTP 路由或原生中间件的鉴权条件。
type RouteRule struct {
	// Method is the HTTP verb used for generated routes. Method 为生成路由使用的 HTTP 方法。
	Method string
	// Path includes the group prefix and parameter placeholders. Path 包含分组前缀和路径参数占位符。
	Path string
	// Auth requires login even without other checks. Auth 在没有其他检查时也要求登录。
	Auth bool
	// AuthType selects a namespace and alone only binds a scope. AuthType 指定认证体系，单独使用时仅绑定作用域。
	AuthType string
	// Roles lists required roles. Roles 指定所需角色。
	Roles []string
	// RoleLogic overrides role matching. RoleLogic 指定角色匹配方式。
	RoleLogic LogicType
	// Permissions lists required permissions. Permissions 指定所需权限。
	Permissions []string
	// PermissionLogic overrides permission matching. PermissionLogic 指定权限匹配方式。
	PermissionLogic LogicType
	// Disable checks account and device restrictions. Disable 检查账号与设备封禁。
	Disable bool
	// Service checks the specified service restriction. Service 指定待检查的封禁服务。
	Service string
	// Level is the service restriction threshold. Level 指定服务封禁等级阈值。
	Level int
}

type policy struct {
	name    string
	request httpauth.Request
	access  httpauth.AccessOptions
}

func (rule RouteRule) compile() (*policy, error) {
	name, service := strings.TrimSpace(rule.AuthType), strings.TrimSpace(rule.Service)
	if rule.AuthType != "" && strings.Trim(name, ":") == "" {
		return nil, derror.ErrInvalidParam
	}
	if rule.Service != "" && (service == "" || strings.ContainsAny(service, "&|(),")) {
		return nil, derror.ErrInvalidParam
	}
	if rule.Level < 0 || (service == "" && rule.Level != 0) {
		return nil, derror.ErrInvalidParam
	}
	for _, logic := range []LogicType{rule.RoleLogic, rule.PermissionLogic} {
		if logic != "" && logic != LogicAnd && logic != LogicOr {
			return nil, derror.ErrInvalidParam
		}
	}
	for _, group := range [][]string{rule.Roles, rule.Permissions} {
		for _, item := range group {
			if strings.TrimSpace(item) == "" {
				return nil, derror.ErrInvalidParam
			}
		}
	}
	req := httpauth.Request{
		CheckLogin: rule.Auth, CheckDisable: rule.Disable,
		Roles: slices.Clone(rule.Roles), Permissions: slices.Clone(rule.Permissions),
		LoginError: derror.ErrTokenExpired,
	}
	req.CheckLogin = service != "" || httpauth.NeedAuth(req)
	return &policy{
		name: name, request: req,
		access: httpauth.AccessOptions{
			Service: service, Level: rule.Level,
			RoleLogic: rule.RoleLogic, PermissionLogic: rule.PermissionLogic,
		},
	}, nil
}

type routeKey struct{ method, pattern string }

func key(method, pattern string) routeKey {
	return routeKey{method, path.Clean(pattern)}
}

func indexRules(rules []RouteRule) (map[routeKey]*policy, error) {
	index := make(map[routeKey]*policy, len(rules))
	seen := make(accessrule.GoZeroRoutes, len(rules))
	for _, rule := range rules {
		k := key(strings.ToUpper(rule.Method), rule.Path)
		if err := seen.Add(k.method, k.pattern); err != nil {
			return nil, err
		}
		p, err := rule.compile()
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", k.method, k.pattern, err)
		}
		// Public routes still need a table entry so a missing rule never means public. 公开路由也要占位，避免将缺失的规则当作公开访问。
		if !p.request.CheckLogin && p.name == "" {
			p = nil
		}
		index[k] = p
	}
	return index, nil
}

// ValidateRoutes checks both directions after handler registration and before Start. ValidateRoutes 在注册处理器后、启动前双向核对路由与规则。
func ValidateRoutes(routes []rest.Route, rules []RouteRule) error {
	index, err := indexRules(rules)
	if err != nil {
		return err
	}
	for _, route := range routes {
		k := key(route.Method, route.Path)
		if _, ok := index[k]; !ok {
			return fmt.Errorf("%w: missing rule or duplicate route for %s %s", derror.ErrInvalidParam, k.method, k.pattern)
		}
		delete(index, k)
	}
	for k := range index {
		return fmt.Errorf("%w: unused rule for %s %s", derror.ErrInvalidParam, k.method, k.pattern)
	}
	return nil
}

type ruleRouter struct {
	httpx.Router
	index map[routeKey]*policy
	err   error
}

// Handle binds the original template before go-zero substitutes path parameters. Handle 在 go-zero 解析路径参数前按原始模板绑定规则。
func (rt *ruleRouter) Handle(method, pattern string, handler http.Handler) error {
	if rt.err != nil {
		return rt.err
	}
	p, ok := rt.index[key(method, pattern)]
	if !ok {
		return fmt.Errorf("%w: missing rule for %s %s", derror.ErrInvalidParam, method, pattern)
	}
	return rt.Router.Handle(method, pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A typed nil identifies an explicitly public route. 带类型的空指针表示显式公开的路由。
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), rt, p)))
	}))
}

// WithAccessRules installs generated rules using the native router and middleware chain. WithAccessRules 通过原生路由与中间件链安装生成的规则。
func WithAccessRules(rules []RouteRule, opts ...AuthOption) rest.RunOption {
	index, err := indexRules(rules)
	o := configure(opts)
	if err == nil {
		err = o.err
	}
	return func(s *rest.Server) {
		rt := &ruleRouter{Router: router.NewRouter(), index: index, err: err}
		rest.WithRouter(rt)(s)
		rest.WithNotFoundHandler(nil)(s)
		// Run after go-zero's built-in request limits and recovery. 在 go-zero 内建请求限制与异常恢复之后执行鉴权。
		s.Use(func(next http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				p, ok := r.Context().Value(rt).(*policy)
				if !ok {
					o.reject(w, r, derror.ErrInvalidParam)
					return
				}
				o.serve(w, r, next, p)
			}
		})
	}
}
