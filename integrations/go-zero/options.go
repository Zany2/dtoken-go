package gozero

import (
	"net/http"
	"strings"

	"github.com/Zany2/dtoken-go"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/httpauth"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/zeromicro/go-zero/rest"
)

// LogicType selects how a grant group is evaluated. LogicType 指定一组授权条件的匹配方式。
type LogicType = httpauth.LogicType

const (
	// LogicAnd requires every grant. LogicAnd 要求满足全部授权条件。
	LogicAnd = httpauth.LogicAnd
	// LogicOr requires any grant. LogicOr 要求满足任一授权条件。
	LogicOr = httpauth.LogicOr
)

// AuthOption configures a go-zero middleware. AuthOption 配置 go-zero 中间件。
type AuthOption func(*options)

type options struct {
	err          error
	mgr          *manager.Manager
	resolver     httpauth.ManagerResolver
	name         string
	capabilities *Capabilities
	fail         func(http.ResponseWriter, *http.Request, error)
	logic        LogicType
}

func configure(opts []AuthOption) options {
	o := options{logic: LogicAnd}
	for _, opt := range opts {
		if opt == nil {
			o.err = derror.ErrInvalidParam
			continue
		}
		opt(&o)
	}
	o.name = strings.TrimSpace(o.name)
	if o.logic == "" {
		o.logic = LogicAnd
	}
	return o
}

// WithManager selects a fixed manager. WithManager 绑定固定的认证管理器。
func WithManager(mgr *manager.Manager) AuthOption {
	return func(o *options) {
		// An unavailable explicit instance must not fall back to a different namespace. 显式指定的实例不可用时禁止回退到其他体系。
		if mgr == nil {
			o.err = derror.ErrManagerNotFound
			return
		}
		o.mgr = mgr
	}
}

// WithManagerResolver enables explicit namespace lookup. WithManagerResolver 显式启用认证体系查找。
func WithManagerResolver(resolve httpauth.ManagerResolver) AuthOption {
	return func(o *options) { o.resolver = resolve }
}

// WithAuthType sets the fallback namespace for the middleware. WithAuthType 指定中间件的默认认证体系。
func WithAuthType(name string) AuthOption { return func(o *options) { o.name = name } }

// WithCapabilities attaches independently composed services. WithCapabilities 绑定独立组合的服务。
func WithCapabilities(c Capabilities) AuthOption { return func(o *options) { o.capabilities = &c } }

// WithFailFunc replaces the default JSON error response. WithFailFunc 替换默认的 JSON 错误响应。
func WithFailFunc(f func(http.ResponseWriter, *http.Request, error)) AuthOption {
	return func(o *options) { o.fail = f }
}

// WithLogicType sets the default grant logic for native middleware. WithLogicType 设置原生中间件的默认授权匹配方式。
func WithLogicType(logic LogicType) AuthOption { return func(o *options) { o.logic = logic } }

// WithAuth selects an open authentication instance or returns ErrManagerNotFound. WithAuth 选择未关闭的认证实例，否则返回 ErrManagerNotFound。
func WithAuth(auth *dtoken.Auth) (AuthOption, error) {
	manager := auth.Manager()
	if manager == nil {
		return nil, derror.ErrManagerNotFound
	}
	return WithManager(manager), nil
}

// Context creates request middleware or returns an invalid-instance error. Context 创建请求中间件，实例无效时返回错误。
func Context(auth *dtoken.Auth) (rest.Middleware, error) {
	option, err := WithAuth(auth)
	if err != nil {
		return nil, err
	}
	return RegisterDTokenContextMiddleware(option), nil
}

// RequireLogin validates credentials from the current request. RequireLogin 校验当前请求的登录凭证。
func RequireLogin() rest.Middleware { return AuthMiddleware() }
