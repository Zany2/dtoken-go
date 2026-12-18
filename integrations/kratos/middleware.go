// @Author daixk 2025/12/22 15:56:00
package kratos

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/go-kratos/kratos/v2/middleware"
)

// LogicType defines middleware logic type LogicType 定义中间件逻辑类型
type LogicType = authcheck.LogicType

const (
	// DTokenCtxKey stores request scoped DToken context DTokenCtxKey 存储请求级 DToken 上下文
	DTokenCtxKey = "DCtx"

	// LogicOr represents OR logic LogicOr 表示或逻辑
	LogicOr LogicType = authcheck.LogicOr
	// LogicAnd represents AND logic LogicAnd 表示与逻辑
	LogicAnd LogicType = authcheck.LogicAnd
)

// FailFunc defines auth failure callback FailFunc 定义认证失败回调
type FailFunc func(ctx context.Context, err error) error

// AuthOption defines auth option setter AuthOption 定义认证选项设置器
type AuthOption func(*AuthOptions)

// BeforeAuthHandler observes check metadata and may call Next or Exit; use RouteAccessHandler to change rules. BeforeAuthHandler 查看校验元数据并可调用 Next 或 Exit；动态规则使用 RouteAccessHandler。
type BeforeAuthHandler func(ctx context.Context, req any, authReq *AuthHandleRequest)

// RouteAccessHandler resolves route auth, permission, and role rules RouteAccessHandler 解析路由认证、权限、角色规则
type RouteAccessHandler func(ctx context.Context, req any, accessReq *RouteAccessRequest)

// AuthHandleRequest carries check metadata and flow controls; changing metadata does not change subsequent checks. AuthHandleRequest 携带校验元数据和流程控制方法；修改元数据不会改变后续校验。
type AuthHandleRequest struct {
	// AuthType describes the configured auth type. AuthType 描述配置的认证类型。
	AuthType string
	// CheckLogin describes login-state validation. CheckLogin 描述登录状态校验。
	CheckLogin bool
	// CheckDisable requires account, device type and concrete device restriction checks. CheckDisable 要求校验账号、设备类型与具体设备封禁。
	CheckDisable bool
	// Permissions snapshots the required permissions. Permissions 保存所需权限的快照。
	Permissions []string
	// Roles snapshots the required roles. Roles 保存所需角色的快照。
	Roles []string
	// LogicType describes permission and role matching. LogicType 描述权限和角色的匹配逻辑。
	LogicType LogicType

	next    func() (any, error)
	result  any
	err     error
	handled bool
}

// Next continues request and stops dtoken checks Next 放行请求并停止 dtoken 校验
func (req *AuthHandleRequest) Next() {
	if req.handled {
		return
	}
	req.handled = true
	if req.next != nil {
		req.result, req.err = req.next()
	}
}

// Exit stops dtoken checks after custom handling Exit 自定义处理后停止 dtoken 校验
func (req *AuthHandleRequest) Exit() {
	req.handled = true
}

// IsHandled reports whether request has been handled IsHandled 判断请求是否已处理
func (req *AuthHandleRequest) IsHandled() bool {
	return req.handled
}

// RouteAccessRequest carries route access rules RouteAccessRequest 携带路由访问规则
type RouteAccessRequest struct {
	// AuthType selects the auth type. AuthType 指定认证类型。
	AuthType string
	// LogicType controls permission and role matching. LogicType 控制权限和角色的匹配逻辑。
	LogicType LogicType
	// CheckDisable requires account, device type and concrete device restriction checks. CheckDisable 要求校验账号、设备类型与具体设备封禁。
	CheckDisable bool
	// Permissions lists route-required permissions. Permissions 保存路由所需权限列表。
	Permissions []string
	// Roles lists route-required roles. Roles 保存路由所需角色列表。
	Roles []string

	skipAuth       bool
	skipPermission bool
}

// SkipAuth skips login, permission, and role checks SkipAuth 跳过登录、权限、角色校验
func (req *RouteAccessRequest) SkipAuth() {
	req.skipAuth = true
}

// SkipPermission skips permission and role checks after login SkipPermission 登录后跳过权限和角色校验
func (req *RouteAccessRequest) SkipPermission() {
	req.skipPermission = true
	req.Permissions = nil
	req.Roles = nil
}

// RequirePermissions appends required permissions RequirePermissions 追加当前路由所需权限
func (req *RouteAccessRequest) RequirePermissions(permissions ...string) {
	req.skipPermission = false
	req.Permissions = append(req.Permissions, permissions...)
}

// RequireRoles appends required roles RequireRoles 追加当前路由所需角色
func (req *RouteAccessRequest) RequireRoles(roles ...string) {
	req.skipPermission = false
	req.Roles = append(req.Roles, roles...)
}

// SetLogicType sets permission and role logic type SetLogicType 设置权限和角色逻辑类型
func (req *RouteAccessRequest) SetLogicType(logicType LogicType) {
	req.LogicType = logicType
}

// AuthOptions defines middleware auth options AuthOptions 定义中间件认证选项
type AuthOptions struct {
	// AuthType selects the auth type. AuthType 指定认证类型。
	AuthType string
	// Manager overrides auth type, request cache and global selection. Manager 优先于认证类型、请求缓存及全局选择。
	Manager *manager.Manager
	// ManagerResolver explicitly enables registry lookup. ManagerResolver 显式启用注册表查找。
	ManagerResolver authcheck.ManagerResolver
	// Capabilities binds independently composed services to this request scope. Capabilities 为请求作用域绑定独立组合的服务。
	Capabilities *corecontext.Capabilities
	// LogicType controls permission and role matching. LogicType 控制权限和角色的匹配逻辑。
	LogicType LogicType
	// FailFunc handles authentication failures. FailFunc 处理认证失败。
	FailFunc FailFunc
	// BeforeAuthHandler runs before authentication checks. BeforeAuthHandler 在认证校验前执行。
	BeforeAuthHandler BeforeAuthHandler
	// RouteAccessHandler resolves route-specific access rules. RouteAccessHandler 解析路由级访问规则。
	RouteAccessHandler RouteAccessHandler
}

// defaultAuthOptions returns default auth options defaultAuthOptions 返回默认认证选项
func defaultAuthOptions() *AuthOptions {
	return &AuthOptions{LogicType: LogicAnd}
}

// authMiddlewareLoginError returns auth middleware login failure error authMiddlewareLoginError 返回认证中间件登录失败错误
func authMiddlewareLoginError() error {
	return derror.ErrTokenExpired
}

// WithAuthType selects a namespace through the configured resolver or matches the current scope. WithAuthType 通过已配置的解析器选择命名空间，或匹配当前作用域。
func WithAuthType(authType string) AuthOption {
	return func(o *AuthOptions) {
		o.AuthType = authType
	}
}

// WithManager sets the manager used by middleware. WithManager 设置中间件使用的 Manager。
func WithManager(mgr *manager.Manager) AuthOption {
	return func(o *AuthOptions) {
		if mgr != nil {
			o.Manager = mgr
		}
	}
}

// WithManagerResolver selects a registry, such as dtoken.GetManager. WithManagerResolver 选择注册表，例如 dtoken.GetManager。
func WithManagerResolver(resolver authcheck.ManagerResolver) AuthOption {
	return func(o *AuthOptions) {
		o.ManagerResolver = resolver
	}
}

// WithCapabilities binds services composed for the selected authentication instance. WithCapabilities 绑定为所选认证实例组合的服务。
func WithCapabilities(capabilities corecontext.Capabilities) AuthOption {
	return func(o *AuthOptions) {
		bindings := capabilities
		o.Capabilities = &bindings
	}
}

// WithLogicType sets logic type WithLogicType 设置逻辑类型
func WithLogicType(logicType LogicType) AuthOption {
	return func(o *AuthOptions) {
		o.LogicType = logicType
	}
}

// WithFailFunc sets auth failure callback WithFailFunc 设置认证失败回调
func WithFailFunc(fn FailFunc) AuthOption {
	return func(o *AuthOptions) {
		o.FailFunc = fn
	}
}

// WithBeforeAuthHandler sets pre auth handler WithBeforeAuthHandler 设置认证前置处理器
func WithBeforeAuthHandler(fn BeforeAuthHandler) AuthOption {
	return func(o *AuthOptions) {
		o.BeforeAuthHandler = fn
	}
}

// WithRouteAccessHandler sets route access handler WithRouteAccessHandler 设置路由访问处理器
func WithRouteAccessHandler(fn RouteAccessHandler) AuthOption {
	return func(o *AuthOptions) {
		o.RouteAccessHandler = fn
	}
}

// RegisterDTokenContextMiddleware registers DToken context middleware RegisterDTokenContextMiddleware 注册 DToken 上下文中间件
func RegisterDTokenContextMiddleware(opts ...AuthOption) middleware.Middleware {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, req any) (any, error) {
			if isRequestAborted(ctx) {
				return nil, nil
			}

			mgr, err := resolveRequestManager(ctx, options.Manager, options.AuthType, options.ManagerResolver)
			if err != nil {
				return nil, dispatchFail(ctx, options.FailFunc, err)
			}

			dCtx, scopedCtx := getDTokenContext(ctx, mgr)
			dCtx.WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
			ctx = scopedCtx
			return next(ctx, req)
		}
	}
}

// AuthMiddleware checks login status. AuthMiddleware 校验登录状态。
func AuthMiddleware(opts ...AuthOption) middleware.Middleware {
	return staticMiddleware(authcheck.Request{CheckLogin: true, LoginError: authMiddlewareLoginError()}, false, opts...)
}

// PermissionMiddleware checks the permissions captured at registration. PermissionMiddleware 校验注册时指定的权限。
func PermissionMiddleware(permissions []string, opts ...AuthOption) middleware.Middleware {
	return staticMiddleware(authcheck.Request{Permissions: permissions}, false, opts...)
}

// PermissionPathMiddleware requires the current HTTP path or RPC operation. PermissionPathMiddleware 要求提供当前 HTTP 路径或 RPC 操作名。
func PermissionPathMiddleware(permissions []string, opts ...AuthOption) middleware.Middleware {
	return staticMiddleware(authcheck.Request{Permissions: permissions}, true, opts...)
}

// RoleMiddleware checks the roles captured at registration. RoleMiddleware 校验注册时指定的角色。
func RoleMiddleware(roles []string, opts ...AuthOption) middleware.Middleware {
	return staticMiddleware(authcheck.Request{Roles: roles}, false, opts...)
}

// staticMiddleware shares fixed rules while keeping hook metadata and path checks request-local. staticMiddleware 共享固定规则，仅在请求内构建钩子元数据与路径权限。
func staticMiddleware(rules authcheck.Request, includePath bool, opts ...AuthOption) middleware.Middleware {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}
	rules.Permissions = slices.Clone(rules.Permissions)
	rules.Roles = slices.Clone(rules.Roles)
	rules.LogicType = options.LogicType
	needAuth := includePath || authcheck.NeedAuth(rules)

	return func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, req any) (any, error) {
			if isRequestAborted(ctx) {
				return nil, nil
			}
			if options.BeforeAuthHandler != nil {
				hook := newAuthHandleRequest(options, func() (any, error) {
					if isRequestAborted(ctx) {
						return nil, nil
					}
					return next(ctx, req)
				})
				hook.CheckLogin = rules.CheckLogin
				hook.Roles = slices.Clone(rules.Roles)
				hook.Permissions = slices.Clone(rules.Permissions)
				if includePath {
					if path := requestPath(ctx); path != "" {
						hook.Permissions = append(hook.Permissions, path)
					}
				}
				if runBeforeAuthHandler(ctx, req, options, hook) {
					return hook.result, hook.err
				}
			}

			check := rules
			if includePath {
				// Read again after hooks and never silently drop a required path. 钩子执行后按当前路径校验，路径缺失时不得静默移除该条件。
				path := requestPath(ctx)
				if strings.TrimSpace(path) == "" {
					return nil, dispatchFail(ctx, options.FailFunc, derror.ErrInvalidParam)
				}
				check.Permissions = make([]string, len(rules.Permissions)+1)
				copy(check.Permissions, rules.Permissions)
				check.Permissions[len(rules.Permissions)] = path
			}
			if needAuth {
				var err error
				ctx, err = checkRequest(ctx, options, options.AuthType, check)
				if err != nil {
					return nil, dispatchFail(ctx, options.FailFunc, err)
				}
			}
			return next(ctx, req)
		}
	}
}

// requestPath respects registered custom adapters as well as native transports. requestPath 同时支持已注册的自定义适配器和原生传输。
func requestPath(ctx context.Context) string {
	if scoped, ok := GetDTokenContext(ctx); ok && scoped.GetRequestContext() != nil {
		return scoped.GetRequestContext().GetPath()
	}
	return NewKratosContext(ctx).GetPath()
}

// AccessMiddleware resolves dynamic rules once per request. AccessMiddleware 每次请求解析一次动态规则。
func AccessMiddleware(opts ...AuthOption) middleware.Middleware {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(next middleware.Handler) middleware.Handler {
		return func(ctx context.Context, req any) (any, error) {
			if isRequestAborted(ctx) {
				return nil, nil
			}
			access := newRouteAccessRequest(options)
			if options.RouteAccessHandler != nil {
				options.RouteAccessHandler(ctx, req, access)
				if isRequestAborted(ctx) {
					return nil, nil
				}
			}
			if !access.skipAuth {
				check := authcheck.Request{CheckLogin: true, CheckDisable: access.CheckDisable, LoginError: authMiddlewareLoginError()}
				if !access.skipPermission {
					check.Permissions, check.Roles, check.LogicType = access.Permissions, access.Roles, access.LogicType
				}
				var err error
				ctx, err = checkRequest(ctx, options, access.AuthType, check)
				if err != nil {
					return nil, dispatchFail(ctx, options.FailFunc, err)
				}
			}
			return next(ctx, req)
		}
	}
}

// checkRequest returns the selected scope for both downstream and failure handlers. checkRequest 为下游和失败回调返回选定的请求作用域。
func checkRequest(ctx context.Context, options *AuthOptions, authType string, check authcheck.Request) (context.Context, error) {
	mgr, err := resolveRequestManager(ctx, options.Manager, authType, options.ManagerResolver)
	if err != nil {
		return ctx, err
	}
	scope, ctx := getDTokenContext(ctx, mgr)
	scope.WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
	check.TokenValue = scope.GetTokenValue()
	_, err = authcheck.CheckAndGetLoginID(ctx, mgr, check, authcheck.AccessOptions{})
	return ctx, err
}

// newAuthHandleRequest creates auth handle request newAuthHandleRequest 创建认证处理请求
func newAuthHandleRequest(options *AuthOptions, next func() (any, error)) *AuthHandleRequest {
	return &AuthHandleRequest{
		AuthType:  options.AuthType,
		LogicType: options.LogicType,
		next:      next,
	}
}

// newRouteAccessRequest creates route access request newRouteAccessRequest 创建路由访问请求
func newRouteAccessRequest(options *AuthOptions) *RouteAccessRequest {
	return &RouteAccessRequest{
		AuthType:  options.AuthType,
		LogicType: options.LogicType,
	}
}

// runBeforeAuthHandler executes pre auth handler runBeforeAuthHandler 执行认证前置处理器
func runBeforeAuthHandler(ctx context.Context, req any, options *AuthOptions, authReq *AuthHandleRequest) bool {
	if options.BeforeAuthHandler == nil {
		return false
	}

	options.BeforeAuthHandler(ctx, req, authReq)
	return authReq.IsHandled() || isRequestAborted(ctx)
}

// isRequestAborted checks the registered adapter's request state. isRequestAborted 检查已注册适配器的请求中止状态。
func isRequestAborted(ctx context.Context) bool {
	dCtx, ok := cachedScope(ctx)
	return ok && dCtx.GetRequestContext() != nil && dCtx.GetRequestContext().IsAborted()
}

// resolveRequestManager honors explicit selection before inheriting the request manager. resolveRequestManager 优先使用显式配置，否则继承请求 Manager。
func resolveRequestManager(ctx context.Context, explicit *manager.Manager, authType string, resolvers ...authcheck.ManagerResolver) (*manager.Manager, error) {
	if explicit != nil {
		return authcheck.ResolveManager(explicit, authType)
	}
	cached, _ := cachedScope(ctx)
	return authcheck.ResolveManagerFromContext(authType, cached, resolvers...)
}

// cachedScope reads the request binding without adapting the transport. cachedScope 仅获取请求绑定，不重新适配传输。
func cachedScope(ctx context.Context) (*corecontext.DTokenContext, bool) {
	if ctx == nil {
		return nil, false
	}
	scope, ok := ctx.Value(DTokenCtxKey).(*corecontext.DTokenContext)
	return scope, ok && scope != nil
}

// GetDTokenContext uses the current transport without mutating the parent scope. GetDTokenContext 使用当前传输，不修改父作用域。
func GetDTokenContext(ctx context.Context) (*corecontext.DTokenContext, bool) {
	scope, ok := cachedScope(ctx)
	if !ok {
		return nil, false
	}
	// Compare identity without requiring custom context implementations to be comparable. 比较上下文身份，不要求自定义上下文类型可比较。
	if native, ok := scope.GetRequestContext().(*KratosContext); ok && native != nil && reflect.ValueOf(native.ctx) != reflect.ValueOf(ctx) {
		scope = scope.WithRequestContext(&KratosContext{ctx: ctx, shared: native.requestState()})
	}
	return scope, true
}

// GetDTokenContextByCtx gets cached DToken context by ctx GetDTokenContextByCtx 从上下文获取 DToken 上下文
func GetDTokenContextByCtx(ctx context.Context) (*corecontext.DTokenContext, bool) {
	return GetDTokenContext(ctx)
}

// requestScope selects one manager for the current request helper. requestScope 为当前请求辅助方法选择认证实例。
func requestScope(ctx context.Context, authType ...string) (*corecontext.DTokenContext, context.Context, error) {
	if ctx == nil {
		return nil, nil, derror.ErrNotLogin
	}
	mgr, err := resolveRequestManager(ctx, nil, firstAuthType(authType...))
	if err != nil {
		return nil, ctx, err
	}
	scope, ctx := getDTokenContext(ctx, mgr)
	return scope, ctx, nil
}

// GetLoginIDByCtx gets login ID by context GetLoginIDByCtx 从上下文获取登录 ID
func GetLoginIDByCtx(ctx context.Context, authType ...string) (string, error) {
	dCtx, ctx, err := requestScope(ctx, authType...)
	if err != nil {
		return "", err
	}

	return dCtx.Auth().GetLoginID(ctx)
}

// GetTokenInfoByCtx gets token info by context GetTokenInfoByCtx 从上下文获取 Token 信息
func GetTokenInfoByCtx(ctx context.Context, authType ...string) (*manager.TokenInfo, error) {
	dCtx, ctx, err := requestScope(ctx, authType...)
	if err != nil {
		return nil, err
	}

	return dCtx.Auth().GetTokenInfo(ctx)
}

// IntrospectTokenByCtx inspects current token without renewal side effects IntrospectTokenByCtx 无续期副作用地检查当前 token 状态
func IntrospectTokenByCtx(ctx context.Context, authType ...string) (*manager.TokenIntrospection, error) {
	dCtx, ctx, err := requestScope(ctx, authType...)
	if err != nil {
		return nil, err
	}

	return dCtx.Auth().IntrospectToken(ctx)
}

// getDTokenContext gets or creates dtoken context getDTokenContext 获取或创建 DToken 上下文
func getDTokenContext(ctx context.Context, mgr *manager.Manager) (*corecontext.DTokenContext, context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	previous, ok := cachedScope(ctx)
	if !ok {
		native := &KratosContext{}
		scope := corecontext.NewContext(native, mgr)
		native.ctx = context.WithValue(ctx, DTokenCtxKey, scope)
		return scope, native.ctx
	}

	// Keep per-manager capabilities isolated while sharing request values and abort state. 隔离不同 Manager 的能力绑定，同时共享请求值及中止状态。
	adapter := previous.GetRequestContext()
	native, _ := adapter.(*KratosContext)
	sameManager := previous.GetManager() == mgr
	if sameManager && (native == nil || reflect.ValueOf(native.ctx) == reflect.ValueOf(ctx)) {
		return previous, ctx
	}
	if native != nil {
		native = &KratosContext{shared: native.requestState()}
		adapter = native
	}
	var scope *corecontext.DTokenContext
	if sameManager {
		scope = previous.WithRequestContext(adapter)
	} else {
		scope = corecontext.NewContext(adapter, mgr).WithManagerResolver(previous.GetManagerResolver())
	}
	ctx = context.WithValue(ctx, DTokenCtxKey, scope)
	if native != nil {
		native.ctx = ctx
	}
	return scope, ctx
}

// dispatchFail dispatches auth failure dispatchFail 分发认证失败处理
func dispatchFail(ctx context.Context, failFunc FailFunc, err error) error {
	if dCtx, ok := cachedScope(ctx); ok && dCtx.GetRequestContext() != nil {
		dCtx.GetRequestContext().Abort()
	}

	if failFunc != nil {
		return failFunc(ctx, err)
	}
	return writeErrorResponse(err)
}

// writeErrorResponse converts error to kratos error writeErrorResponse 转换为 Kratos 错误
func writeErrorResponse(err error) error {
	code, message := getErrorCodeAndMessage(err)
	return kerrors.New(getHTTPStatusFromCode(code), getReasonFromCode(code), message).WithCause(err)
}

// getErrorCodeAndMessage gets error code and message getErrorCodeAndMessage 获取错误码和错误消息
func getErrorCodeAndMessage(err error) (int, string) {
	return authcheck.GetErrorCodeAndMessage(err)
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
	default:
		return http.StatusInternalServerError
	}
}

// getReasonFromCode maps error code to reason getReasonFromCode 映射错误码到错误原因
func getReasonFromCode(code int) string {
	switch code {
	case derror.CodeNotLogin, derror.CodeTokenInvalid, derror.CodeTokenExpired, derror.CodeActiveTimeout, derror.CodeKickedOut:
		return "UNAUTHORIZED"
	case derror.CodePermissionDenied:
		return "PERMISSION_DENIED"
	case derror.CodeAccountDisabled:
		return "ACCOUNT_DISABLED"
	case derror.CodeBadRequest:
		return "BAD_REQUEST"
	case derror.CodeNotFound:
		return "NOT_FOUND"
	default:
		return "INTERNAL_SERVER_ERROR"
	}
}
