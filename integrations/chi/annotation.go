// @Author daixk 2025/12/22 15:56:00
package chi

import (
	"context"
	"net/http"
	"slices"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	chiRouter "github.com/go-chi/chi/v5"
)

// Annotation defines annotation config Annotation 定义注解配置
type Annotation struct {
	// ManagerResolver explicitly selects a registry for this annotation. ManagerResolver 为此注解显式选择注册表。
	ManagerResolver authcheck.ManagerResolver `json:"-"`
	// AuthType specifies auth type AuthType 指定认证类型
	AuthType string `json:"authType"`
	// CheckLogin indicates login check CheckLogin 表示是否检查登录
	CheckLogin bool `json:"checkLogin"`
	// CheckRole lists required roles CheckRole 列出需要校验的角色
	CheckRole []string `json:"checkRole"`
	// CheckPermission lists required permissions CheckPermission 列出需要校验的权限
	CheckPermission []string `json:"checkPermission"`
	// CheckDisable indicates disable check CheckDisable 表示是否检查封禁
	CheckDisable bool `json:"checkDisable"`
	// Ignore bypasses authentication Ignore 表示是否忽略认证
	Ignore bool `json:"ignore"`
	// LogicType sets logic mode LogicType 指定逻辑类型
	LogicType LogicType `json:"logicType"`
}

// GetHandler gets annotation handler GetHandler 获取注解处理器
func GetHandler(handler http.HandlerFunc, annotations ...*Annotation) http.HandlerFunc {
	// Snapshot static rules before the handler is shared by requests. 在请求共享处理器之前保存静态规则快照。
	invalid := len(annotations) > 0 && annotations[0] == nil
	var options AuthOptions
	var req authcheck.Request
	if len(annotations) > 0 && !invalid && !annotations[0].Ignore {
		ann := annotations[0]
		options.AuthType, options.ManagerResolver = ann.AuthType, ann.ManagerResolver
		req = authcheck.Request{
			CheckLogin: ann.CheckLogin, CheckDisable: ann.CheckDisable,
			Permissions: slices.Clone(ann.CheckPermission), Roles: slices.Clone(ann.CheckRole),
			LogicType: ann.LogicType, LoginError: derror.ErrNotLogin,
		}
	}
	req.CheckLogin = authcheck.NeedAuth(req)

	return func(w http.ResponseWriter, r *http.Request) {
		c := prepareRequestContext(w, r)
		if c.IsAborted() {
			return
		}
		if invalid {
			writeErrorResponse(w, derror.ErrInvalidParam)
			return
		}
		if req.CheckLogin {
			if err := checkRequest(c, &options, options.AuthType, req); err != nil {
				writeErrorResponse(w, err)
				return
			}
		}
		if handler != nil {
			handler(w, c.GetRawRequest())
		}
	}
}

// CheckLoginHandler creates login check handler CheckLoginHandler 创建登录检查处理器
func CheckLoginHandler(authType ...string) http.HandlerFunc {
	ann := &Annotation{CheckLogin: true}
	if len(authType) > 0 {
		ann.AuthType = authType[0]
	}
	return GetHandler(nil, ann)
}

// CheckRoleHandler creates role check handler CheckRoleHandler 创建角色检查处理器
func CheckRoleHandler(roles ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckRole: roles})
}

// CheckRoleHandlerWithAuthType creates role check handler CheckRoleHandlerWithAuthType 创建带认证类型的角色检查处理器
func CheckRoleHandlerWithAuthType(authType string, roles ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckRole: roles, AuthType: authType})
}

// CheckPermissionHandler creates permission check handler CheckPermissionHandler 创建权限检查处理器
func CheckPermissionHandler(perms ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckPermission: perms})
}

// CheckPermissionHandlerWithAuthType creates permission check handler CheckPermissionHandlerWithAuthType 创建带认证类型的权限检查处理器
func CheckPermissionHandlerWithAuthType(authType string, perms ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckPermission: perms, AuthType: authType})
}

// CheckDisableHandler creates disable check handler CheckDisableHandler 创建封禁检查处理器
func CheckDisableHandler(authType ...string) http.HandlerFunc {
	ann := &Annotation{CheckDisable: true}
	if len(authType) > 0 {
		ann.AuthType = authType[0]
	}
	return GetHandler(nil, ann)
}

// IgnoreHandler creates ignore auth handler IgnoreHandler 创建忽略认证处理器
func IgnoreHandler() http.HandlerFunc {
	return GetHandler(nil, &Annotation{Ignore: true})
}

// CheckLoginAndRoleHandler creates login and role handler CheckLoginAndRoleHandler 创建登录与角色检查处理器
func CheckLoginAndRoleHandler(roles ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckLogin: true, CheckRole: roles})
}

// CheckLoginAndPermissionHandler creates login and permission handler CheckLoginAndPermissionHandler 创建登录与权限检查处理器
func CheckLoginAndPermissionHandler(perms ...string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{CheckLogin: true, CheckPermission: perms})
}

// CheckAllHandler creates combined auth handler CheckAllHandler 创建组合认证检查处理器
func CheckAllHandler(roles []string, perms []string) http.HandlerFunc {
	return GetHandler(nil, &Annotation{
		CheckLogin:      true,
		CheckRole:       roles,
		CheckPermission: perms,
		CheckDisable:    true,
	})
}

// AuthGroup creates auth route group AuthGroup 创建认证路由组
func AuthGroup(group chiRouter.Router, opts ...AuthOption) chiRouter.Router {
	group.Use(AuthMiddleware(opts...))
	return group
}

// RoleGroup creates a login and role group. RoleGroup 创建登录和角色校验路由组。
func RoleGroup(group chiRouter.Router, roles []string, opts ...AuthOption) chiRouter.Router {
	return useGroupChecks(group, defaultAuthOptions(opts...), authcheck.Request{Roles: roles})
}

// PermissionGroup creates a login and permission group. PermissionGroup 创建登录和权限校验路由组。
func PermissionGroup(group chiRouter.Router, perms []string, opts ...AuthOption) chiRouter.Router {
	return useGroupChecks(group, defaultAuthOptions(opts...), authcheck.Request{Permissions: perms})
}

// RoleAndPermissionGroup checks login, roles and permissions. RoleAndPermissionGroup 校验登录、角色与权限。
func RoleAndPermissionGroup(group chiRouter.Router, roles []string, perms []string, opts ...AuthOption) chiRouter.Router {
	return useGroupChecks(group, defaultAuthOptions(opts...), authcheck.Request{Roles: roles}, authcheck.Request{Permissions: perms})
}

// useGroupChecks preserves per-stage hook decisions and otherwise shares a single engine check. useGroupChecks 保留钩子对各阶段的独立控制，无钩子时合并为一次引擎校验。
func useGroupChecks(group chiRouter.Router, options *AuthOptions, stages ...authcheck.Request) chiRouter.Router {
	login := authcheck.Request{CheckLogin: true, LoginError: derror.ErrTokenExpired}
	if options.BeforeAuthHandler != nil {
		group.Use(staticMiddleware(options, login, false))
		for _, stage := range stages {
			group.Use(staticMiddleware(options, stage, false))
		}
		return group
	}

	for _, stage := range stages {
		if stage.Roles != nil {
			login.Roles = stage.Roles
		}
		if stage.Permissions != nil {
			login.Permissions = stage.Permissions
		}
	}
	group.Use(staticMiddleware(options, login, false))
	return group
}

// requestScope binds a helper to the supplied request without replacing the parent scope. requestScope 为辅助方法绑定当前请求，保留父请求的作用域。
func requestScope(w http.ResponseWriter, r *http.Request, authType ...string) (*DTokenContext, context.Context, error) {
	mgr, err := resolveRequestManager(r, nil, firstAuthType(authType...))
	if err != nil {
		return nil, nil, err
	}
	c := NewChiContext(w, r).(*ChiContext)
	scope := getDTokenContext(c, mgr)
	return scope, c.GetRawRequest().Context(), nil
}

// GetLoginIDFromRequest gets login ID from request GetLoginIDFromRequest 从请求获取登录 ID
func GetLoginIDFromRequest(w http.ResponseWriter, r *http.Request, authType ...string) (string, error) {
	dCtx, ctx, err := requestScope(w, r, authType...)
	if err != nil {
		return "", err
	}
	return dCtx.Auth().GetLoginID(ctx)
}

// IsLoginFromRequest checks login state from request IsLoginFromRequest 从请求检查登录状态
func IsLoginFromRequest(w http.ResponseWriter, r *http.Request, authType ...string) bool {
	dCtx, ctx, err := requestScope(w, r, authType...)
	return err == nil && dCtx.Auth().IsLogin(ctx)
}

// GetTokenFromRequest gets token from request GetTokenFromRequest 从请求获取 Token
func GetTokenFromRequest(w http.ResponseWriter, r *http.Request, authType ...string) string {
	dCtx, _, err := requestScope(w, r, authType...)
	if err != nil {
		return ""
	}
	return dCtx.GetTokenValue()
}

// WithContext returns request context WithContext 返回请求上下文
func WithContext(r *http.Request, authType ...string) context.Context {
	return r.Context()
}

// firstAuthType returns the optional auth type firstAuthType 返回可选认证类型
func firstAuthType(authType ...string) string {
	if len(authType) == 0 {
		return ""
	}
	return authType[0]
}
