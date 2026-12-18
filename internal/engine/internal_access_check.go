package engine

import (
	"context"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// TokenAccessRules groups checks that share one token identity. TokenAccessRules 汇总复用同一 Token 身份的检查条件。
type TokenAccessRules struct {
	// Permissions lists required permissions. Permissions 列出所需权限。
	Permissions []string
	// Roles lists required roles. Roles 列出所需角色。
	Roles []string
	// AllPermissions requires every listed permission. AllPermissions 要求满足全部权限。
	AllPermissions bool
	// AllRoles requires every listed role. AllRoles 要求满足全部角色。
	AllRoles bool
	// CheckDisable checks account and device restrictions. CheckDisable 检查账号与设备封禁。
	CheckDisable bool
	// Service selects an optional service restriction. Service 指定可选的封禁检查服务。
	Service string
	// Level is the minimum service restriction level that denies access. Level 是拒绝访问的最低服务封禁等级。
	Level int
}

// CheckTokenAccess validates a token once for a combined check; a nonempty login ID distinguishes subsequent session or provider errors from credential failures. CheckTokenAccess 为组合检查单次校验 Token；非空登录 ID 用于区分后续 Session、提供器错误与凭证失败。
func CheckTokenAccess(ctx context.Context, m *Manager, tokenValue string, permissions, roles []string, matchAll, checkDisable bool) (string, error) {
	return CheckTokenAccessWithRules(ctx, m, tokenValue, TokenAccessRules{
		Permissions: permissions, Roles: roles, AllPermissions: matchAll, AllRoles: matchAll, CheckDisable: checkDisable,
	})
}

// CheckTokenAccessWithRules checks restrictions before loading grants. CheckTokenAccessWithRules 在加载授权数据之前检查封禁。
func CheckTokenAccessWithRules(ctx context.Context, m *Manager, tokenValue string, rules TokenAccessRules) (string, error) {
	var subject AccessSubject
	var err error

	// Service checks only need the account ID, so keep the lightweight login path. 单独检查服务封禁只需账号 ID，沿用轻量登录校验。
	if !rules.CheckDisable && len(rules.Permissions) == 0 && len(rules.Roles) == 0 {
		subject.LoginID, err = m.checkLogin(ctx, tokenValue)
		if rules.Service == "" {
			return subject.LoginID, err
		}
	} else {
		if m.IsClosed() {
			return "", derror.ErrManagerNotFound
		}
		subject, err = m.tokenAccessSubject(ctx, tokenValue, rules.CheckDisable)
	}
	if err != nil {
		return "", err
	}
	loginID := subject.LoginID
	if rules.Service != "" {
		if err := m.CheckDisableServiceLevel(ctx, loginID, rules.Service, rules.Level); err != nil {
			return loginID, err
		}
	}

	// Share fallback only within this operation, preserving permission-first short circuiting. 仅在本次操作内共享回退数据，保留权限优先的短路顺序。
	var sess *Session
	if len(rules.Permissions) > 0 {
		if err := m.checkPermissionList(ctx, subject, &sess, rules.Permissions, rules.AllPermissions); err != nil {
			return loginID, err
		}
	}
	if len(rules.Roles) > 0 {
		if err := m.checkRoleList(ctx, subject, &sess, rules.Roles, rules.AllRoles); err != nil {
			return loginID, err
		}
	}
	return loginID, nil
}

// tokenAccessSubject resolves the same device and namespace for all token-based access checks. tokenAccessSubject 为所有按 Token 鉴权的入口统一解析设备与认证体系。
func (m *Manager) tokenAccessSubject(ctx context.Context, token string, checkDisable bool) (AccessSubject, error) {
	_, info, err := m.checkLoginAndGetContextWithOptions(ctx, token, checkLoginOptions{tokenOnly: true, allowRenew: true, checkDisable: checkDisable})
	if err != nil {
		return AccessSubject{}, err
	}
	return AccessSubject{
		AuthType: m.config.AuthType,
		LoginID:  info.LoginID,
		Device:   info.Device,
		DeviceID: info.DeviceID,
		Token:    token,
	}, nil
}

// accessListAllowed logs lookup failures while treating an ordinary denial as a boolean result. accessListAllowed 记录查询故障，正常拒绝只返回布尔结果。
func (m *Manager) accessListAllowed(operation string, err, denied error) bool {
	if err == nil {
		return true
	}
	if err != denied && err != derror.ErrManagerNotFound && err != derror.ErrIDIsEmpty {
		m.logger.Errorf("manager.%s: access check failed, error=%v", operation, err)
	}
	return false
}

// checkPermissionList applies permission policy to an already validated subject. checkPermissionList 对已校验的主体应用权限策略。
func (m *Manager) checkPermissionList(ctx context.Context, subject AccessSubject, cached **Session, permissions []string, matchAll bool) error {
	values, err := m.loadPermissions(ctx, cached, subject)
	if err != nil {
		return err
	}
	var allowed bool
	logic := listener.LogicOr
	if matchAll {
		allowed = m.hasAllPermissions(values, permissions)
		logic = listener.LogicAnd
	} else {
		allowed = m.hasAnyPermission(values, permissions)
	}
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventPermissionCheck) {
		m.triggerEvent(listener.EventPermissionCheck, subject.LoginID, subject.Device, subject.DeviceID, subject.Token, map[string]any{
			listener.ExtraKeyPermissions: permissions,
			listener.ExtraKeyLogic:       logic,
			listener.ExtraKeyResult:      allowed,
		})
	}
	if !allowed {
		return derror.ErrPermissionDenied
	}
	return nil
}

// checkRoleList applies role policy to an already validated subject. checkRoleList 对已校验的主体应用角色策略。
func (m *Manager) checkRoleList(ctx context.Context, subject AccessSubject, cached **Session, roles []string, matchAll bool) error {
	values, err := m.loadRoles(ctx, cached, subject)
	if err != nil {
		return err
	}
	var allowed bool
	logic := listener.LogicOr
	if matchAll {
		allowed = m.hasAllRoles(values, roles)
		logic = listener.LogicAnd
	} else {
		allowed = m.hasAnyRole(values, roles)
	}
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, subject.LoginID, subject.Device, subject.DeviceID, subject.Token, map[string]any{
			listener.ExtraKeyRoles:  roles,
			listener.ExtraKeyLogic:  logic,
			listener.ExtraKeyResult: allowed,
		})
	}
	if !allowed {
		return derror.ErrRoleDenied
	}
	return nil
}
