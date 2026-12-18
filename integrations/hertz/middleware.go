// @Author daixk 2025/12/22 15:56:00
package hertz

import (
	"context"
	"net/http"
	"slices"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	corecontext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	hertzapp "github.com/cloudwego/hertz/pkg/app"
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

// AuthOption defines auth option setter AuthOption 定义认证选项设置器
type AuthOption func(*AuthOptions)

// BeforeAuthHandler observes check metadata and may call Next or Exit; use RouteAccessHandler to change rules. BeforeAuthHandler 查看校验元数据并可调用 Next 或 Exit；动态规则使用 RouteAccessHandler。
type BeforeAuthHandler func(c context.Context, ctx *hertzapp.RequestContext, req *AuthHandleRequest)

// RouteAccessHandler resolves route auth, permission, and role rules RouteAccessHandler 解析路由认证、权限、角色规则
type RouteAccessHandler func(c context.Context, ctx *hertzapp.RequestContext, req *RouteAccessRequest)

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

	next    func()
	exit    func()
	handled bool
}

// Next continues request and stops dtoken checks Next 放行请求并停止 dtoken 校验
func (req *AuthHandleRequest) Next() {
	if req.handled {
		return
	}
	req.handled = true
	if req.next != nil {
		req.next()
	}
}

// Exit stops dtoken checks after custom handling Exit 自定义处理后停止 dtoken 校验
func (req *AuthHandleRequest) Exit() {
	if req.handled {
		return
	}
	req.handled = true
	if req.exit != nil {
		req.exit()
	}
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
	FailFunc func(c context.Context, ctx *hertzapp.RequestContext, err error)
	// BeforeAuthHandler runs before authentication checks. BeforeAuthHandler 在认证校验前执行。
	BeforeAuthHandler BeforeAuthHandler
	// RouteAccessHandler resolves route-specific access rules. RouteAccessHandler 解析路由级访问规则。
	RouteAccessHandler RouteAccessHandler
}

// defaultAuthOptions returns default auth options defaultAuthOptions 返回默认认证选项
func defaultAuthOptions() *AuthOptions {
	return &AuthOptions{LogicType: LogicAnd}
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
func WithFailFunc(fn func(c context.Context, ctx *hertzapp.RequestContext, err error)) AuthOption {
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
func RegisterDTokenContextMiddleware(ctx context.Context, opts ...AuthOption) hertzapp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(c context.Context, reqCtx *hertzapp.RequestContext) {
		if reqCtx.IsAborted() {
			return
		}
		defer bindRequestContext(c, reqCtx)()

		mgr, err := resolveRequestManager(reqCtx, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			failAuthentication(c, reqCtx, err, options.FailFunc)
			return
		}

		_ = getDTokenContext(reqCtx, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		reqCtx.Next(c)
	}
}

// AuthMiddleware checks login status. AuthMiddleware 校验登录状态。
func AuthMiddleware(ctx context.Context, opts ...AuthOption) hertzapp.HandlerFunc {
	return staticMiddleware(authcheck.Request{CheckLogin: true, LoginError: derror.ErrTokenExpired}, opts...)
}

// PermissionMiddleware checks the permissions captured at registration. PermissionMiddleware 校验注册时指定的权限。
func PermissionMiddleware(ctx context.Context, permissions []string, opts ...AuthOption) hertzapp.HandlerFunc {
	return staticMiddleware(authcheck.Request{Permissions: permissions}, opts...)
}

// RoleMiddleware checks the roles captured at registration. RoleMiddleware 校验注册时指定的角色。
func RoleMiddleware(ctx context.Context, roles []string, opts ...AuthOption) hertzapp.HandlerFunc {
	return staticMiddleware(authcheck.Request{Roles: roles}, opts...)
}

// staticMiddleware owns its rules and only builds mutable hook metadata when a hook is installed. staticMiddleware 持有独立规则，仅在配置钩子时创建可修改的元数据。
func staticMiddleware(req authcheck.Request, opts ...AuthOption) hertzapp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}
	req.Permissions = slices.Clone(req.Permissions)
	req.Roles = slices.Clone(req.Roles)
	req.LogicType = options.LogicType
	needAuth := authcheck.NeedAuth(req)

	return func(c context.Context, reqCtx *hertzapp.RequestContext) {
		if reqCtx.IsAborted() {
			return
		}
		defer bindRequestContext(c, reqCtx)()

		if options.BeforeAuthHandler != nil {
			hook := newAuthHandleRequest(options, func() {
				if !reqCtx.IsAborted() {
					reqCtx.Next(c)
				}
			}, reqCtx.Abort)
			hook.CheckLogin = req.CheckLogin
			hook.Permissions = slices.Clone(req.Permissions)
			hook.Roles = slices.Clone(req.Roles)
			if runBeforeAuthHandler(c, reqCtx, options, hook) {
				return
			}
		}

		if needAuth {
			if err := checkRequest(c, reqCtx, options, options.AuthType, req); err != nil {
				failAuthentication(c, reqCtx, err, options.FailFunc)
				return
			}
		}
		reqCtx.Next(c)
	}
}

// AccessMiddleware resolves dynamic rules once per request. AccessMiddleware 每次请求解析一次动态规则。
func AccessMiddleware(ctx context.Context, opts ...AuthOption) hertzapp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(c context.Context, reqCtx *hertzapp.RequestContext) {
		if reqCtx.IsAborted() {
			return
		}
		defer bindRequestContext(c, reqCtx)()

		access := newRouteAccessRequest(options)
		if options.RouteAccessHandler != nil {
			options.RouteAccessHandler(c, reqCtx, access)
			if reqCtx.IsAborted() {
				return
			}
		}
		if !access.skipAuth {
			req := authcheck.Request{CheckLogin: true, CheckDisable: access.CheckDisable, LoginError: derror.ErrTokenExpired}
			if !access.skipPermission {
				req.Permissions, req.Roles, req.LogicType = access.Permissions, access.Roles, access.LogicType
			}
			if err := checkRequest(c, reqCtx, options, access.AuthType, req); err != nil {
				failAuthentication(c, reqCtx, err, options.FailFunc)
				return
			}
		}
		reqCtx.Next(c)
	}
}

// checkRequest binds the selected manager and fills only the request-local copy with the token. checkRequest 绑定选定的 Manager，仅在本次请求的规则副本中填入 Token。
func checkRequest(c context.Context, reqCtx *hertzapp.RequestContext, options *AuthOptions, authType string, req authcheck.Request) error {
	mgr, err := resolveRequestManager(reqCtx, options.Manager, authType, options.ManagerResolver)
	if err != nil {
		return err
	}
	scope := getDTokenContext(reqCtx, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
	req.TokenValue = scope.GetTokenValue()
	_, err = authcheck.CheckAndGetLoginID(c, mgr, req, authcheck.AccessOptions{})
	return err
}

// newAuthHandleRequest creates auth handle request newAuthHandleRequest 创建认证处理请求
func newAuthHandleRequest(options *AuthOptions, next func(), exit func()) *AuthHandleRequest {
	return &AuthHandleRequest{
		AuthType:  options.AuthType,
		LogicType: options.LogicType,
		next:      next,
		exit:      exit,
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
func runBeforeAuthHandler(c context.Context, ctx *hertzapp.RequestContext, options *AuthOptions, req *AuthHandleRequest) bool {
	if options.BeforeAuthHandler == nil {
		return false
	}

	options.BeforeAuthHandler(c, ctx, req)
	return req.IsHandled() || ctx.IsAborted()
}

// GetDTokenContext gets cached DToken context GetDTokenContext 获取缓存的 DToken 上下文
func GetDTokenContext(ctx *hertzapp.RequestContext) (*corecontext.DTokenContext, bool) {
	if ctx == nil {
		return nil, false
	}

	value, exists := ctx.Get(DTokenCtxKey)
	if !exists {
		return nil, false
	}

	dCtx, ok := value.(*corecontext.DTokenContext)
	return dCtx, ok && dCtx != nil
}

// getDTokenContext gets or creates dtoken context getDTokenContext 获取或创建 DToken 上下文
func getDTokenContext(ctx *hertzapp.RequestContext, mgr *manager.Manager) *corecontext.DTokenContext {
	previous, ok := GetDTokenContext(ctx)
	if ok && previous.GetManager() == mgr {
		return previous
	}

	dCtx := corecontext.NewContext(NewHertzContext(ctx), mgr)
	if ok {
		dCtx.WithManagerResolver(previous.GetManagerResolver())
	}
	ctx.Set(DTokenCtxKey, dCtx)
	return dCtx
}

// resolveRequestManager honors explicit selection before inheriting the request manager. resolveRequestManager 优先使用显式配置，否则继承请求 Manager。
func resolveRequestManager(ctx *hertzapp.RequestContext, explicit *manager.Manager, authType string, resolvers ...authcheck.ManagerResolver) (*manager.Manager, error) {
	if explicit != nil {
		return authcheck.ResolveManager(explicit, authType)
	}
	cached, _ := GetDTokenContext(ctx)
	return authcheck.ResolveManagerFromContext(authType, cached, resolvers...)
}

// failAuthentication aborts before invoking callbacks so Next cannot bypass failure. failAuthentication 先中止处理链再执行回调，避免 Next 绕过鉴权失败。
func failAuthentication(c context.Context, ctx *hertzapp.RequestContext, err error, failFunc func(context.Context, *hertzapp.RequestContext, error)) {
	ctx.Abort()
	if failFunc != nil {
		failFunc(c, ctx, err)
		return
	}
	writeErrorResponse(ctx, err)
}

// writeErrorResponse writes error response writeErrorResponse 写入错误响应
func writeErrorResponse(ctx *hertzapp.RequestContext, err error) {
	code, message := authcheck.GetErrorCodeAndMessage(err)
	httpStatus := getHTTPStatusFromCode(code)

	ctx.JSON(httpStatus, map[string]interface{}{
		"code":    code,
		"message": message,
		"data":    message,
	})
}

// writeSuccessResponse writes success response writeSuccessResponse 写入成功响应
func writeSuccessResponse(ctx *hertzapp.RequestContext, data interface{}) {
	ctx.JSON(http.StatusOK, map[string]interface{}{
		"code":    derror.CodeSuccess,
		"message": "success",
		"data":    data,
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
