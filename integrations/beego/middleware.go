// @Author daixk 2026/06/06
package beego

import (
	"context"
	"net/http"
	"slices"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	DContext "github.com/Zany2/dtoken-go/httpauth/context"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	web "github.com/beego/beego/v2/server/web"
	beegocontext "github.com/beego/beego/v2/server/web/context"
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
type BeforeAuthHandler func(ctx context.Context, c *beegocontext.Context, req *AuthHandleRequest)

// RouteAccessHandler resolves route auth, permission, and role rules RouteAccessHandler 解析路由认证、权限、角色规则
type RouteAccessHandler func(ctx context.Context, c *beegocontext.Context, req *RouteAccessRequest)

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
	err            error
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
	FailFunc func(c *beegocontext.Context, err error)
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
func WithFailFunc(fn func(c *beegocontext.Context, err error)) AuthOption {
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

// RegisterDTokenContextMiddleware registers DToken context middleware RegisterDTokenContextMiddleware 注册 DToken 上下文过滤器
func RegisterDTokenContextMiddleware(ctx context.Context, opts ...AuthOption) web.FilterFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(c *beegocontext.Context) {
		if isRequestAborted(c) {
			return
		}

		mgr, err := resolveRequestManager(c, options.Manager, options.AuthType, options.ManagerResolver)
		if err != nil {
			dispatchFail(c, options, err)
			return
		}

		_ = getDContext(c, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
	}
}

// AuthMiddleware checks login status AuthMiddleware 校验登录状态
func AuthMiddleware(ctx context.Context, opts ...AuthOption) web.FilterFunc {
	return staticMiddleware(authcheck.Request{CheckLogin: true, LoginError: derror.ErrTokenExpired}, false, opts...)
}

// PermissionMiddleware checks permissions PermissionMiddleware 校验权限
func PermissionMiddleware(ctx context.Context, permissions []string, opts ...AuthOption) web.FilterFunc {
	return staticMiddleware(authcheck.Request{Permissions: permissions}, false, opts...)
}

// PermissionPathMiddleware checks path permissions PermissionPathMiddleware 基于路径校验权限
func PermissionPathMiddleware(ctx context.Context, permissions []string, opts ...AuthOption) web.FilterFunc {
	return staticMiddleware(authcheck.Request{Permissions: permissions}, true, opts...)
}

// RoleMiddleware checks roles RoleMiddleware 校验角色
func RoleMiddleware(ctx context.Context, roles []string, opts ...AuthOption) web.FilterFunc {
	return staticMiddleware(authcheck.Request{Roles: roles}, false, opts...)
}

// staticMiddleware snapshots rules at registration and isolates hook metadata. staticMiddleware 在注册时固定规则，并隔离钩子元数据。
func staticMiddleware(rules authcheck.Request, includePath bool, opts ...AuthOption) web.FilterFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}
	rules.Permissions = slices.Clone(rules.Permissions)
	rules.Roles = slices.Clone(rules.Roles)
	rules.LogicType = options.LogicType
	needAuth := includePath || authcheck.NeedAuth(rules)

	return func(c *beegocontext.Context) {
		if isRequestAborted(c) {
			return
		}

		if options.BeforeAuthHandler != nil {
			hook := newAuthHandleRequest(options, nil, func() { markAborted(c) })
			hook.CheckLogin = rules.CheckLogin
			hook.Roles = slices.Clone(rules.Roles)
			hook.Permissions = slices.Clone(rules.Permissions)
			if includePath {
				hook.Permissions = append(hook.Permissions, requestPath(c))
			}
			if runBeforeAuthHandler(requestContext(c), c, options, hook) {
				return
			}
		}
		if !needAuth {
			return
		}

		check := rules
		if includePath {
			// Beego matches the controller after BeforeRouter filters. Beego 在 BeforeRouter 过滤器执行后按当前路径匹配控制器。
			path := requestPath(c)
			if strings.TrimSpace(path) == "" {
				dispatchFail(c, options, derror.ErrInvalidParam)
				return
			}
			check.Permissions = append(slices.Clip(rules.Permissions), path)
		}
		checkRequest(c, options, options.AuthType, check)
	}
}

// requestPath returns an empty path for incomplete requests. requestPath 在请求信息不完整时返回空路径。
func requestPath(c *beegocontext.Context) string {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return ""
	}
	return c.Request.URL.Path
}

// AccessMiddleware resolves route rules and checks login, permissions, and roles AccessMiddleware 解析路由规则并校验登录、权限、角色
func AccessMiddleware(ctx context.Context, opts ...AuthOption) web.FilterFunc {
	options := defaultAuthOptions()
	for _, opt := range opts {
		opt(options)
	}

	return func(c *beegocontext.Context) {
		if isRequestAborted(c) {
			return
		}

		access := newRouteAccessRequest(options)
		if options.RouteAccessHandler != nil {
			options.RouteAccessHandler(requestContext(c), c, access)
			if isRequestAborted(c) {
				return
			}
		}
		if access.err != nil {
			dispatchFail(c, options, access.err)
			return
		}
		if access.skipAuth {
			return
		}

		check := authcheck.Request{CheckLogin: true, CheckDisable: access.CheckDisable, LoginError: derror.ErrTokenExpired}
		if !access.skipPermission {
			check.Permissions, check.Roles, check.LogicType = access.Permissions, access.Roles, access.LogicType
		}
		checkRequest(c, options, access.AuthType, check)
	}
}

// checkRequest binds the selected manager and checks all rules together. checkRequest 绑定选定的 Manager 并合并校验全部规则。
func checkRequest(c *beegocontext.Context, options *AuthOptions, authType string, check authcheck.Request) {
	mgr, err := resolveRequestManager(c, options.Manager, authType, options.ManagerResolver)
	if err != nil {
		dispatchFail(c, options, err)
		return
	}

	scope := getDContext(c, mgr).WithCapabilities(options.Capabilities).WithManagerResolver(options.ManagerResolver)
	check.TokenValue = scope.GetTokenValue()
	if _, err := authcheck.CheckAndGetLoginID(requestContext(c), mgr, check, authcheck.AccessOptions{}); err != nil {
		dispatchFail(c, options, err)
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
func runBeforeAuthHandler(ctx context.Context, c *beegocontext.Context, options *AuthOptions, req *AuthHandleRequest) bool {
	if options.BeforeAuthHandler == nil {
		return false
	}

	options.BeforeAuthHandler(ctx, c, req)
	return req.IsHandled() || isRequestAborted(c)
}

// dispatchFail writes or dispatches auth failure dispatchFail 写入或分发认证失败响应
func dispatchFail(c *beegocontext.Context, options *AuthOptions, err error) {
	// Started stops return-on-output filters without committing a response status. Started 可停止遇输出即返回的过滤器，且不会提前提交响应状态码。
	markAborted(c)

	if options.FailFunc != nil {
		options.FailFunc(c, err)
		return
	}
	writeErrorResponse(c, err)
}

// isRequestAborted recognizes native output and request-adapter aborts. isRequestAborted 识别原生响应及请求适配器的中止状态。
func isRequestAborted(c *beegocontext.Context) bool {
	if c != nil && c.ResponseWriter != nil && c.ResponseWriter.Started {
		return true
	}
	dCtx, ok := GetDTokenContext(c)
	return ok && dCtx.GetRequestContext() != nil && dCtx.GetRequestContext().IsAborted()
}

// resolveRequestManager honors explicit selection before inheriting the request manager. resolveRequestManager 优先使用显式配置，否则继承请求 Manager。
func resolveRequestManager(c *beegocontext.Context, explicit *manager.Manager, authType string, resolvers ...authcheck.ManagerResolver) (*manager.Manager, error) {
	if explicit != nil {
		return authcheck.ResolveManager(explicit, authType)
	}
	cached, _ := GetDTokenContext(c)
	if authType == "" && cached != nil && cached.GetManager() == nil {
		return nil, derror.ErrManagerNotFound
	}
	return authcheck.ResolveManagerFromContext(authType, cached, resolvers...)
}

// GetDTokenContext gets cached DToken context GetDTokenContext 获取缓存的 DToken 上下文
func GetDTokenContext(c *beegocontext.Context) (*DContext.DTokenContext, bool) {
	if c == nil || c.Input == nil {
		return nil, false
	}

	v := c.Input.GetData(DTokenCtxKey)
	ctx, ok := v.(*DContext.DTokenContext)
	if !ok || ctx == nil {
		return nil, false
	}
	return ctx, ok
}

// getDContext gets or creates DToken context getDContext 获取或创建 DToken 上下文
func getDContext(c *beegocontext.Context, mgr *manager.Manager) *DContext.DTokenContext {
	previous, ok := GetDTokenContext(c)
	if ok && previous.GetManager() == mgr {
		return previous
	}

	dCtx := DContext.NewContext(NewBeegoContext(c), mgr)
	if ok {
		dCtx.WithManagerResolver(previous.GetManagerResolver())
	}
	c.Input.SetData(DTokenCtxKey, dCtx)

	return dCtx
}

// writeErrorResponse writes error response writeErrorResponse 写入错误响应
func writeErrorResponse(c *beegocontext.Context, err error) {
	code, message := authcheck.GetErrorCodeAndMessage(err)
	httpStatus := getHTTPStatusFromCode(code)

	writeJSON(c, httpStatus, map[string]any{
		"code":    code,
		"message": message,
		"data":    message,
	})
}

// writeSuccessResponse writes success response writeSuccessResponse 写入成功响应
func writeSuccessResponse(c *beegocontext.Context, data interface{}) {
	writeJSON(c, http.StatusOK, map[string]any{
		"code":    derror.CodeSuccess,
		"message": "success",
		"data":    data,
	})
}

// markAborted marks current request as handled markAborted 标记当前请求已处理
func markAborted(c *beegocontext.Context) {
	if c != nil && c.ResponseWriter != nil && !c.ResponseWriter.Started {
		c.ResponseWriter.Started = true
	}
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
