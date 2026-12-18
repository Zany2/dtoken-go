// @Author daixk 2025/12/22 15:56:00
package httpauth

import (
	"context"
	"errors"
	"reflect"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"
)

// LogicType defines auth check logic type LogicType 定义认证检查逻辑类型。
type LogicType string

const (
	// LogicOr means any permission or role is enough LogicOr 表示任一权限或角色满足即可。
	LogicOr LogicType = "OR"
	// LogicAnd means all permissions or roles are required LogicAnd 表示必须满足全部权限或角色。
	LogicAnd LogicType = "AND"
)

// Request describes one integration auth check Request 描述一次集成层认证检查。
type Request struct {
	// TokenValue is the request token TokenValue 是当前请求携带的 Token。
	TokenValue string
	// CheckLogin indicates whether login state must be checked CheckLogin 表示是否必须校验登录态。
	CheckLogin bool
	// CheckDisable explicitly checks account, device type and concrete device restrictions. CheckDisable 显式检查账号、设备类型与具体设备封禁。
	CheckDisable bool
	// Permissions lists required permissions Permissions 表示本次请求需要的权限列表。
	Permissions []string
	// Roles lists required roles Roles 表示本次请求需要的角色列表。
	Roles []string
	// LogicType controls AND/OR checks; empty defaults to OR. LogicType 控制权限和角色的 AND/OR 逻辑，空值默认 OR。
	LogicType LogicType
	// LoginError replaces invalid or inactive token errors, while operational and disable errors are preserved. LoginError 替换无效或非活跃 Token 错误，保留运行故障及封禁错误。
	LoginError error
}

// AccessOptions adds independent grant modes and an optional service check to a request. AccessOptions 为请求补充独立的授权匹配方式与可选的服务封禁检查。
type AccessOptions struct {
	// PermissionLogic defaults to Request.LogicType. PermissionLogic 默认沿用 Request.LogicType。
	PermissionLogic LogicType
	// RoleLogic defaults to Request.LogicType. RoleLogic 默认沿用 Request.LogicType。
	RoleLogic LogicType
	// Service requires login and checks the named service when set. Service 非空时要求登录并检查指定服务封禁。
	Service string
	// Level defaults to zero, matching any active service restriction. Level 默认是零，匹配任意等级的有效服务封禁。
	Level int
}

// Result stores useful auth check output Result 保存认证检查后可复用的结果。
type Result struct {
	// LoginID is resolved lazily only when needed LoginID 仅在需要时才解析。
	LoginID string
}

// ManagerResolver selects a manager from an explicitly configured registry; pass dtoken.GetManager to opt into the global registry. ManagerResolver 从显式配置的注册表选择管理器，传入 dtoken.GetManager 可显式启用全局注册表。
type ManagerResolver = func(authType ...string) (*manager.Manager, error)

// ResolveManager validates an explicitly selected manager. ResolveManager 验证显式选择的管理器。
func ResolveManager(explicit *manager.Manager, _ string) (*manager.Manager, error) {
	if explicit == nil || explicit.IsClosed() || manager.RuntimeConfig(explicit) == nil {
		return nil, derror.ErrManagerNotFound
	}
	return explicit, nil
}

// ResolveManagerFromContext inherits request scope or uses an explicit resolver without silently replacing missing or closed request managers. ResolveManagerFromContext 继承请求作用域或使用显式解析器，不静默替换缺失或已关闭的请求管理器。
func ResolveManagerFromContext(authType string, cached any, resolvers ...ManagerResolver) (*manager.Manager, error) {
	var resolver ManagerResolver
	if len(resolvers) > 0 {
		resolver = resolvers[0]
	}
	source, ok := cached.(interface{ GetManager() *manager.Manager })
	if ok {
		value := reflect.ValueOf(source)
		switch value.Kind() {
		case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
			if value.IsNil() {
				ok = false
			}
		}
	}
	if ok {
		if strings.TrimSpace(authType) == "" {
			return ResolveManager(source.GetManager(), authType)
		}
		if resolver == nil {
			if scoped, ok := cached.(interface{ GetManagerResolver() ManagerResolver }); ok {
				resolver = scoped.GetManagerResolver()
			}
		}
		if resolver == nil {
			mgr, err := ResolveManager(source.GetManager(), authType)
			if err != nil {
				return nil, err
			}
			if strings.TrimSuffix(strings.TrimSpace(authType), ":") == strings.TrimSuffix(manager.RuntimeConfig(mgr).AuthType, ":") {
				return mgr, nil
			}
		}
	}
	if resolver == nil {
		return nil, derror.ErrManagerNotFound
	}
	mgr, err := resolver(authType)
	if err != nil {
		return nil, err
	}
	return ResolveManager(mgr, authType)
}

// NeedAuth reports whether request needs auth checks NeedAuth 判断请求是否需要执行认证检查。
func NeedAuth(req Request) bool {
	return req.CheckLogin || req.CheckDisable || len(req.Permissions) > 0 || len(req.Roles) > 0
}

// Check performs common integration auth checks Check 执行集成层公共认证检查。
func Check(ctx context.Context, mgr *manager.Manager, req Request) (*Result, error) {
	return CheckWithOptions(ctx, mgr, req, AccessOptions{})
}

// CheckWithOptions requires all configured groups and restrictions to pass. CheckWithOptions 要求配置的各组授权和封禁检查均通过。
func CheckWithOptions(ctx context.Context, mgr *manager.Manager, req Request, opts AccessOptions) (*Result, error) {
	loginID, err := CheckAndGetLoginID(ctx, mgr, req, opts)
	if err != nil {
		return nil, err
	}

	// Preserve the existing lazy identity result for callers of Check and CheckWithOptions. 为 Check 和 CheckWithOptions 保留原有的按需返回身份约定。
	result := &Result{}
	if req.CheckDisable || opts.Service != "" || (req.CheckLogin && (len(req.Permissions) > 0 || len(req.Roles) > 0)) {
		result.LoginID = loginID
	}
	return result, nil
}

// CheckAndGetLoginID returns the verified account ID only after all checks pass, or an empty ID when no checks apply. CheckAndGetLoginID 仅在所有检查通过后返回已验证的账号 ID，无检查项时返回空 ID。
func CheckAndGetLoginID(ctx context.Context, mgr *manager.Manager, req Request, opts AccessOptions) (string, error) {
	if opts.Service != "" {
		if strings.TrimSpace(opts.Service) == "" || opts.Level < 0 {
			return "", derror.ErrInvalidParam
		}
		req.CheckLogin = true
	} else if opts.Level != 0 {
		return "", derror.ErrInvalidParam
	}

	if !NeedAuth(req) {
		return "", nil
	}

	if _, err := ResolveManager(mgr, ""); err != nil {
		return "", err
	}

	// Reject misspelled access logic instead of silently weakening it to OR. 拒绝错误的权限逻辑配置，避免静默放宽为 OR。
	if len(req.Permissions) > 0 || len(req.Roles) > 0 {
		if opts.PermissionLogic == "" {
			opts.PermissionLogic = req.LogicType
		}
		if opts.RoleLogic == "" {
			opts.RoleLogic = req.LogicType
		}
		for _, logic := range [...]LogicType{opts.PermissionLogic, opts.RoleLogic} {
			switch logic {
			case "", LogicOr, LogicAnd:
			default:
				return "", derror.ErrInvalidParam
			}
		}
	}

	if req.LoginError == nil {
		req.LoginError = derror.ErrNotLogin
	}

	// One check reuses the token identity and optional session across all access rules. 单次检查在全部访问规则之间复用 Token 身份及可选 Session。
	loginID, err := manager.CheckTokenAccessWithRules(ctx, mgr, req.TokenValue, manager.TokenAccessRules{
		Permissions: req.Permissions, Roles: req.Roles,
		AllPermissions: opts.PermissionLogic == LogicAnd, AllRoles: opts.RoleLogic == LogicAnd,
		CheckDisable: req.CheckDisable, Service: opts.Service, Level: opts.Level,
	})
	if err != nil {
		// Only initial credential failures use LoginError; provider and session errors retain their causes. 仅初始凭证失败映射 LoginError，提供器与 Session 错误保留原始原因。
		if req.CheckLogin && loginID == "" {
			switch {
			case errors.Is(err, derror.ErrNotLogin), errors.Is(err, derror.ErrInvalidToken),
				errors.Is(err, derror.ErrTokenExpired), errors.Is(err, derror.ErrActiveTimeout),
				errors.Is(err, derror.ErrTokenKickout), errors.Is(err, derror.ErrTokenReplaced),
				errors.Is(err, derror.ErrSessionNotFound):
				return "", req.LoginError
			}
		}
		return "", err
	}
	return loginID, nil
}
