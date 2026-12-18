// @Author daixk 2025/12/22 15:56:00
package gf

import (
	"context"
	"net/http"

	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"

	authcheck "github.com/Zany2/dtoken-go/httpauth"
	DContext "github.com/Zany2/dtoken-go/httpauth/context"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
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
type BeforeAuthHandler func(ctx context.Context, r *ghttp.Request, req *AuthHandleRequest)

// RouteAccessHandler resolves route auth, permission, and role rules RouteAccessHandler 解析路由认证、权限、角色规则
type RouteAccessHandler func(ctx context.Context, r *ghttp.Request, req *RouteAccessRequest)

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
	Capabilities *DContext.Capabilities
	// LogicType controls permission and role matching. LogicType 控制权限和角色的匹配逻辑。
	LogicType LogicType
	// FailFunc handles authentication failures. FailFunc 处理认证失败。
	FailFunc func(r *ghttp.Request, err error)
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
func WithCapabilities(capabilities DContext.Capabilities) AuthOption {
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
func WithFailFunc(fn func(r *ghttp.Request, err error)) AuthOption {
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
func RegisterDTokenContextMiddleware(ctx context.Context, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		_ = getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		nextRequest(r)
	}
}

// AuthMiddleware checks login status AuthMiddleware 校验登录状态
func AuthMiddleware(ctx context.Context, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		authReq := newAuthHandleRequest(options, func() {
			nextRequest(r)
		}, func() {
			r.ExitAll()
		})
		authReq.CheckLogin = true
		if runBeforeAuthHandler(r.Context(), r, options, authReq) {
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		dCtx := getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		tokenValue := dCtx.GetTokenValue()

		_, err = authcheck.Check(r.Context(), mgr, authcheck.Request{
			TokenValue: tokenValue,
			CheckLogin: true,
			LoginError: derror.ErrTokenExpired,
		})
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		nextRequest(r)
	}
}

// AccessMiddleware resolves route rules and checks login, permissions, and roles AccessMiddleware 解析路由规则并校验登录、权限、角色
func AccessMiddleware(ctx context.Context, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		accessReq := newRouteAccessRequest(options)
		if options.RouteAccessHandler != nil {
			options.RouteAccessHandler(r.Context(), r, accessReq)
		}

		if isRequestAborted(r) {
			return
		}

		if accessReq.skipAuth {
			nextRequest(r)
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, accessReq.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		req := authcheck.Request{
			CheckLogin:   true,
			CheckDisable: accessReq.CheckDisable,
		}

		if !accessReq.skipPermission {
			req.Permissions = append([]string{}, accessReq.Permissions...)
			req.Roles = append([]string{}, accessReq.Roles...)
			req.LogicType = accessReq.LogicType
		}

		runAccessCheck(r, options, mgr, req, authcheck.AccessOptions{})
	}
}

// runAccessCheck binds the request and checks all rules against one token identity. runAccessCheck 绑定请求上下文，用同一 Token 身份校验所有规则。
func runAccessCheck(r *ghttp.Request, options *AuthOptions, mgr *manager.Manager, req authcheck.Request, access authcheck.AccessOptions) {
	dCtx := getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
	if authcheck.NeedAuth(req) {
		req.TokenValue = dCtx.GetTokenValue()
		req.LoginError = derror.ErrTokenExpired
		if _, err := authcheck.CheckWithOptions(r.Context(), mgr, req, access); err != nil {
			dispatchFail(r, options, err)
			return
		}
	}
	nextRequest(r)
}

// PermissionMiddleware checks permissions PermissionMiddleware 校验权限
func PermissionMiddleware(ctx context.Context, permissions []string, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		authReq := newAuthHandleRequest(options, func() {
			nextRequest(r)
		}, func() {
			r.ExitAll()
		})
		authReq.Permissions = append([]string{}, permissions...)
		if runBeforeAuthHandler(r.Context(), r, options, authReq) {
			return
		}

		if len(permissions) == 0 {
			nextRequest(r)
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		dCtx := getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		tokenValue := dCtx.GetTokenValue()

		_, err = authcheck.Check(r.Context(), mgr, authcheck.Request{
			TokenValue:  tokenValue,
			Permissions: permissions,
			LogicType:   options.LogicType,
		})
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		nextRequest(r)
	}
}

// PermissionPathMiddleware checks path permissions PermissionPathMiddleware 基于路径校验权限
func PermissionPathMiddleware(ctx context.Context, permissions []string, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		reqPermissions := append([]string{}, permissions...)
		reqPermissions = append(reqPermissions, r.URL.Path)

		authReq := newAuthHandleRequest(options, func() {
			nextRequest(r)
		}, func() {
			r.ExitAll()
		})
		authReq.Permissions = append([]string{}, reqPermissions...)
		if runBeforeAuthHandler(r.Context(), r, options, authReq) {
			return
		}

		if len(reqPermissions) == 0 {
			nextRequest(r)
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		dCtx := getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		tokenValue := dCtx.GetTokenValue()

		_, err = authcheck.Check(r.Context(), mgr, authcheck.Request{
			TokenValue:  tokenValue,
			Permissions: reqPermissions,
			LogicType:   options.LogicType,
		})
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		nextRequest(r)
	}
}

// RoleMiddleware checks roles RoleMiddleware 校验角色
func RoleMiddleware(ctx context.Context, roles []string, opts ...AuthOption) ghttp.HandlerFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(r *ghttp.Request) {
		if isRequestAborted(r) {
			return
		}

		authReq := newAuthHandleRequest(options, func() {
			nextRequest(r)
		}, func() {
			r.ExitAll()
		})
		authReq.Roles = append([]string{}, roles...)
		if runBeforeAuthHandler(r.Context(), r, options, authReq) {
			return
		}

		if len(roles) == 0 {
			nextRequest(r)
			return
		}

		mgr, err := resolveRequestManager(r, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		dCtx := getDContext(r, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
		tokenValue := dCtx.GetTokenValue()

		_, err = authcheck.Check(r.Context(), mgr, authcheck.Request{
			TokenValue: tokenValue,
			Roles:      roles,
			LogicType:  options.LogicType,
		})
		if err != nil {
			dispatchFail(r, options, err)
			return
		}

		nextRequest(r)
	}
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
func runBeforeAuthHandler(ctx context.Context, r *ghttp.Request, options *AuthOptions, req *AuthHandleRequest) bool {
	if options.BeforeAuthHandler == nil {
		return false
	}

	options.BeforeAuthHandler(ctx, r, req)
	return req.IsHandled() || isRequestAborted(r)
}

// dispatchFail writes or dispatches auth failure dispatchFail 写入或分发认证失败响应
func dispatchFail(r *ghttp.Request, options *AuthOptions, err error) {
	respond := func() {
		if options.FailFunc != nil {
			options.FailFunc(r, err)
			return
		}
		writeErrorResponse(r, err)
	}
	if r == nil {
		respond()
		return
	}

	// ExitAll marks the chain before unwinding into the callback, so Next cannot bypass failure. ExitAll 先标记整条链再通过 defer 执行回调，避免回调中的 Next 绕过失败。
	defer respond()
	r.ExitAll()
}

// GetDTokenContext gets cached DToken context GetDTokenContext 获取缓存的 DToken 上下文
func GetDTokenContext(r *ghttp.Request) (*DContext.DTokenContext, bool) {
	if r == nil {
		return nil, false
	}

	v := r.GetCtxVar(DTokenCtxKey)
	if v == nil {
		return nil, false
	}

	ctx, ok := v.Val().(*DContext.DTokenContext)
	return ctx, ok && ctx != nil
}

// GetDTokenContextByCtx gets DToken context by context GetDTokenContextByCtx 从上下文获取 DToken 上下文
func GetDTokenContextByCtx(ctx context.Context) (*DContext.DTokenContext, bool) {
	if ctx == nil {
		return nil, false
	}

	request := g.RequestFromCtx(ctx)
	if request == nil {
		return nil, false
	}
	ctxVar := request.GetCtxVar(DTokenCtxKey)
	if ctxVar == nil {
		return nil, false
	}

	tokenContext, ok := ctxVar.Val().(*DContext.DTokenContext)
	return tokenContext, ok && tokenContext != nil
}

// getDContext gets or creates DToken context getDContext 获取或创建 DToken 上下文
func getDContext(r *ghttp.Request, mgr *manager.Manager) *DContext.DTokenContext {
	if v := r.GetCtxVar(DTokenCtxKey); v != nil {
		if dCtx, ok := v.Val().(*DContext.DTokenContext); ok {
			if dCtx != nil && dCtx.GetManager() == mgr {
				return dCtx
			}
		}
	}

	dCtx := DContext.NewContext(NewGFContext(r), mgr)
	if previous, ok := GetDTokenContext(r); ok {
		dCtx.WithManagerResolver(previous.GetManagerResolver())
	}
	r.SetCtxVar(DTokenCtxKey, dCtx)

	return dCtx
}

// resolveRequestManager honors explicit selection before inheriting the request manager. resolveRequestManager 优先使用显式配置，否则继承请求 Manager。
func resolveRequestManager(r *ghttp.Request, explicit *manager.Manager, authType string, resolvers ...authcheck.ManagerResolver) (*manager.Manager, error) {
	if explicit != nil {
		return authcheck.ResolveManager(explicit, authType)
	}
	cached, _ := GetDTokenContext(r)
	return authcheck.ResolveManagerFromContext(authType, cached, resolvers...)
}

// isRequestAborted checks native exit state and the shared adapter. isRequestAborted 检查框架退出状态和共享适配器的终止标记。
func isRequestAborted(r *ghttp.Request) bool {
	if r == nil {
		return false
	}
	if r.IsExited() {
		return true
	}
	if cached, ok := GetDTokenContext(r); ok {
		if reqCtx := cached.GetRequestContext(); reqCtx != nil {
			return reqCtx.IsAborted()
		}
	}
	return false
}

// nextRequest respects the adapter abort flag before continuing GoFrame middleware. nextRequest 继续 GoFrame 中间件前检查适配器终止标记。
func nextRequest(r *ghttp.Request) {
	if !isRequestAborted(r) {
		r.Middleware.Next()
	}
}

// writeErrorResponse writes error response writeErrorResponse 写入错误响应
func writeErrorResponse(r *ghttp.Request, err error) {
	code, message := authcheck.GetErrorCodeAndMessage(err)
	httpStatus := getHTTPStatusFromCode(code)

	r.Response.WriteHeader(httpStatus)
	r.Response.WriteJson(g.Map{
		"code":    code,
		"message": message,
		"data":    message,
	})
}

// writeSuccessResponse writes success response writeSuccessResponse 写入成功响应
func writeSuccessResponse(r *ghttp.Request, data interface{}) {
	r.Response.WriteStatusExit(http.StatusOK, g.Map{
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

// firstAuthType returns the optional auth type firstAuthType 返回可选认证类型
func firstAuthType(authType ...string) string {
	if len(authType) == 0 {
		return ""
	}
	return authType[0]
}
