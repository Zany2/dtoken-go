// Package gozero integrates DToken with go-zero REST middleware and generated route rules. gozero 包将 DToken 接入 go-zero REST 中间件与生成的路由规则。
package gozero

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	requestcontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/zeromicro/go-zero/rest"
)

// RegisterDTokenContextMiddleware binds a scope without requiring credentials. RegisterDTokenContextMiddleware 绑定请求作用域，不要求登录。
func RegisterDTokenContextMiddleware(opts ...AuthOption) rest.Middleware {
	return AccessMiddleware(RouteRule{}, opts...)
}

// AuthMiddleware verifies the current token. AuthMiddleware 校验当前 Token。
func AuthMiddleware(opts ...AuthOption) rest.Middleware {
	return AccessMiddleware(RouteRule{Auth: true}, opts...)
}

// RoleMiddleware checks login and roles. RoleMiddleware 校验登录和角色。
func RoleMiddleware(roles []string, opts ...AuthOption) rest.Middleware {
	return AccessMiddleware(RouteRule{Auth: true, Roles: roles}, opts...)
}

// PermissionMiddleware checks login and permissions. PermissionMiddleware 校验登录和权限。
func PermissionMiddleware(permissions []string, opts ...AuthOption) rest.Middleware {
	return AccessMiddleware(RouteRule{Auth: true, Permissions: permissions}, opts...)
}

// AccessMiddleware snapshots the requirements for a route or group. AccessMiddleware 在注册时保存路由或路由组的鉴权条件。
func AccessMiddleware(rule RouteRule, opts ...AuthOption) rest.Middleware {
	o := configure(opts)
	p, err := rule.compile()
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if err != nil {
				o.reject(w, r, err)
				return
			}
			o.serve(w, r, next, p)
		}
	}
}

// DynamicAccessMiddleware resolves requirements once per request. DynamicAccessMiddleware 每次请求解析一次动态鉴权条件。
func DynamicAccessMiddleware(resolve func(*http.Request) (RouteRule, error), opts ...AuthOption) rest.Middleware {
	o := configure(opts)
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if prior := requestBinding(r.Context()); prior != nil && prior.scope.GetRequestContext().IsAborted() {
				return
			}
			if o.err != nil {
				o.reject(w, r, o.err)
				return
			}
			if resolve == nil {
				o.reject(w, r, derror.ErrInvalidParam)
				return
			}
			rule, err := resolve(r)
			if err != nil {
				o.reject(w, r, err)
				return
			}
			p, err := rule.compile()
			if err != nil {
				o.reject(w, r, err)
				return
			}
			o.serve(w, r, next, p)
		}
	}
}

func (o options) reject(w http.ResponseWriter, r *http.Request, err error) {
	// A failed inner check must not present an outer identity to the failure handler. 内层校验失败时，失败回调不能继续读取外层身份。
	if prior := requestBinding(r.Context()); prior != nil {
		c := prior.scope.GetRequestContext()
		if c.IsAborted() {
			return
		}
		c.Abort()
	}
	if o.fail != nil {
		o.fail(w, r, err)
		return
	}
	writeErrorResponse(w, err)
}

// serve binds services only to the selected manager and publishes identity after all checks pass. serve 仅为选定管理器绑定服务，全部校验通过后才传递身份。
func (o options) serve(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, p *policy) {
	prior := requestBinding(r.Context())
	var previous *DTokenContext
	if prior != nil {
		previous = prior.scope
		if previous.GetRequestContext().IsAborted() {
			return
		}
	}
	if o.err != nil {
		o.reject(w, r, o.err)
		return
	}
	if p == nil {
		next(w, r)
		return
	}

	name := p.name
	if name == "" {
		name = o.name
	}
	var mgr *manager.Manager
	var err error
	if o.mgr != nil {
		mgr, err = authcheck.ResolveManager(o.mgr, name)
	} else {
		mgr, err = authcheck.ResolveManagerFromContext(name, previous, o.resolver)
	}
	if err != nil {
		o.reject(w, r, err)
		return
	}
	if name != "" && strings.TrimSuffix(manager.RuntimeConfig(mgr).AuthType, ":") != strings.TrimSuffix(name, ":") {
		o.reject(w, r, derror.ErrManagerNotFound)
		return
	}

	// The adapter and Logic must see the same derived request. 适配器与 Logic 使用同一个派生请求。
	b := &binding{}
	bound := r.WithContext(context.WithValue(r.Context(), requestKey{}, b))
	c := NewGoZeroContext(w, bound)
	var scope *DTokenContext
	if previous != nil && previous.GetManager() == mgr {
		scope = previous.WithRequestContext(c)
	} else {
		scope = requestcontext.NewContext(c, mgr)
		if previous != nil {
			scope.WithManagerResolver(previous.GetManagerResolver())
		}
	}
	scope.WithCapabilities(o.capabilities).WithManagerResolver(o.resolver)
	b.scope = scope

	if p.request.CheckLogin {
		// Hide a parent identity while checking the selected namespace. 校验当前体系时隔离上层中间件已验证的身份。
		checkCtx := r.Context()
		if prior != nil {
			checkCtx = context.WithValue(checkCtx, requestKey{}, (*binding)(nil))
		}

		req := p.request
		req.LogicType = o.logic
		req.TokenValue = scope.GetTokenValue()
		loginID, err := authcheck.CheckAndGetLoginID(checkCtx, mgr, req, p.access)
		if err != nil {
			o.reject(w, r, err)
			return
		}
		b.loginID, b.token = loginID, req.TokenValue
	} else if prior != nil && previous.GetManager() == mgr && prior.loginID != "" && prior.token == scope.GetTokenValue() {
		b.loginID, b.token = prior.loginID, prior.token
	}
	if c.IsAborted() {
		return
	}
	next(w, c.GetRawRequest())
}

// writeErrorResponse writes error response writeErrorResponse 写入错误响应
func writeErrorResponse(w http.ResponseWriter, err error) {
	code, message := authcheck.GetErrorCodeAndMessage(err)
	httpStatus := getHTTPStatusFromCode(code)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"code":    code,
		"message": message,
		"data":    message,
	})
}

// getHTTPStatusFromCode maps error code to HTTP status getHTTPStatusFromCode 映射错误码到 HTTP 状态码
func getHTTPStatusFromCode(code int) int {
	switch code {
	case derror.CodeNotLogin, derror.CodeTokenInvalid, derror.CodeTokenExpired, derror.CodeActiveTimeout, derror.CodeKickedOut:
		return http.StatusUnauthorized
	case derror.CodePermissionDenied, derror.CodeAccountDisabled:
		return http.StatusForbidden
	case derror.CodeBadRequest:
		return http.StatusBadRequest
	case derror.CodeNotFound:
		return http.StatusNotFound
	case derror.CodeServerError:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}
