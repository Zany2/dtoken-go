package gozero

import (
	"context"
	"net/http"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/httpadapter"
)

// GetTokenValueByCtx gets token value from current go-zero context GetTokenValueByCtx 从当前 go-zero 上下文获取 Token 值。
func GetTokenValueByCtx(ctx context.Context) (string, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return "", err
	}

	tokenValue := dCtx.GetTokenValue()
	if tokenValue == "" {
		return "", derror.ErrNotLogin
	}
	return tokenValue, nil
}

// GetRequestContextByCtx gets raw request context GetRequestContextByCtx 获取原始请求上下文。
func GetRequestContextByCtx(ctx context.Context) (adapter.RequestContext, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return dCtx.GetRequestContext(), nil
}

// GetManagerByCtx gets current DToken manager GetManagerByCtx 获取当前 DToken 管理器。
func GetManagerByCtx(ctx context.Context) (*manager.Manager, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return dCtx.GetManager(), nil
}

// HasRolesOrByCtx checks whether current user has any role HasRolesOrByCtx 检查当前用户是否拥有任一角色。
func HasRolesOrByCtx(ctx context.Context, roles []string) bool {
	return HasRolesByCtx(ctx, roles)
}

// HasPermissionsOrByCtx checks whether current user has any permission HasPermissionsOrByCtx 检查当前用户是否拥有任一权限。
func HasPermissionsOrByCtx(ctx context.Context, permissions []string) bool {
	return HasPermissionsByCtx(ctx, permissions)
}

// requireDTokenContextByCtx gets required DToken context requireDTokenContextByCtx 获取必需的 DToken 上下文。
func requireDTokenContextByCtx(ctx context.Context) (*DTokenContext, error) {
	dCtx, ok := GetDTokenContextByCtx(ctx)
	if !ok {
		return nil, derror.ErrNotLogin
	}
	if mgr := dCtx.GetManager(); mgr == nil || mgr.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}
	return dCtx, nil
}

// GoZeroContext adapts standard go-zero HTTP requests. GoZeroContext 适配 go-zero 的标准 HTTP 请求。
type GoZeroContext struct{ httpadapter.Context }

// NewGoZeroContext creates a request adapter. NewGoZeroContext 创建请求上下文适配器。
func NewGoZeroContext(w http.ResponseWriter, r *http.Request) *GoZeroContext {
	return &GoZeroContext{httpadapter.NewContext(w, r)}
}

// requestKey isolates the scope from application-defined string keys. requestKey 隔离业务定义的字符串键。
type requestKey struct{}

// binding captures one verified identity and its credential in this request. binding 保存当前请求的已验证身份及其凭证。
type binding struct {
	scope          *DTokenContext
	loginID, token string
}

// requestBinding also exposes aborted scopes to middleware so they cannot resume. requestBinding 允许中间件识别已中止作用域，避免恢复执行。
func requestBinding(ctx context.Context) *binding {
	if ctx == nil {
		return nil
	}
	b, _ := ctx.Value(requestKey{}).(*binding)
	return b
}

// GetDTokenContext retrieves the current request scope. GetDTokenContext 获取当前请求作用域。
func GetDTokenContext(r *http.Request) (*DTokenContext, bool) {
	if r == nil {
		return nil, false
	}
	return GetDTokenContextByCtx(r.Context())
}

// GetDTokenContextByCtx reads the scope passed to a go-zero Logic. GetDTokenContextByCtx 获取传入 go-zero Logic 的作用域。
func GetDTokenContextByCtx(ctx context.Context) (*DTokenContext, bool) {
	b := requestBinding(ctx)
	if b == nil || b.scope.GetRequestContext().IsAborted() {
		return nil, false
	}
	return b.scope, true
}

// GetCurrentIdentityByCtx returns the verified login ID and namespace without storage reads. GetCurrentIdentityByCtx 返回已验证的登录 ID 和认证体系，不读取存储。
func GetCurrentIdentityByCtx(ctx context.Context) (loginID, authType string, err error) {
	b := requestBinding(ctx)
	if b == nil || b.scope.GetRequestContext().IsAborted() {
		return "", "", derror.ErrNotLogin
	}
	mgr := b.scope.GetManager()
	if mgr.IsClosed() {
		return "", "", derror.ErrManagerNotFound
	}
	if b.loginID == "" || b.scope.GetTokenValue() != b.token {
		return "", "", derror.ErrNotLogin
	}
	return b.loginID, manager.RuntimeConfig(mgr).AuthType, nil
}

// GetCurrentLoginIDByCtx reads the middleware-verified ID. GetCurrentLoginIDByCtx 读取中间件已验证的账号 ID。
func GetCurrentLoginIDByCtx(ctx context.Context) (string, error) {
	id, _, err := GetCurrentIdentityByCtx(ctx)
	return id, err
}

// GetCurrentAuthTypeByCtx reads the verified namespace. GetCurrentAuthTypeByCtx 读取已验证身份所属的认证体系。
func GetCurrentAuthTypeByCtx(ctx context.Context) (string, error) {
	_, name, err := GetCurrentIdentityByCtx(ctx)
	return name, err
}

// GetLoginIDByCtx gets login ID by context GetLoginIDByCtx 从上下文获取登录 ID
func GetLoginIDByCtx(ctx context.Context) (string, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return "", err
	}
	return dCtx.Auth().GetLoginID(ctx)
}

// GetTokenInfoByCtx gets token info by context GetTokenInfoByCtx 从上下文获取 Token 信息
func GetTokenInfoByCtx(ctx context.Context) (*manager.TokenInfo, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return dCtx.Auth().GetTokenInfo(ctx)
}

// IntrospectTokenByCtx inspects current token without renewal side effects IntrospectTokenByCtx 无续期副作用地检查当前 token 状态
func IntrospectTokenByCtx(ctx context.Context) (*manager.TokenIntrospection, error) {
	dCtx, err := requireDTokenContextByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return dCtx.Auth().IntrospectToken(ctx)
}
