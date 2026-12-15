// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"fmt"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// AddRoles adds roles to a user AddRoles 为用户添加角色。
func (m *Manager) AddRoles(ctx context.Context, loginID string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByLoginID(ctx, loginID, roles, accessChange{
		apply:  sessionAddRoles,
		event:  listener.EventRoleChange,
		key:    listener.ExtraKeyRoles,
		action: listener.ActionAdd,
	})
}

// AddRolesByToken adds roles to a user by token AddRolesByToken 根据 Token 为用户添加角色。
func (m *Manager) AddRolesByToken(ctx context.Context, tokenValue string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByToken(ctx, tokenValue, roles, accessChange{
		apply:  sessionAddRoles,
		event:  listener.EventRoleChange,
		key:    listener.ExtraKeyRoles,
		action: listener.ActionAdd,
	})
}

// RemoveRoles removes roles from a user RemoveRoles 删除用户的指定角色。
func (m *Manager) RemoveRoles(ctx context.Context, loginID string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByLoginID(ctx, loginID, roles, accessChange{
		apply:  sessionRemoveRoles,
		event:  listener.EventRoleChange,
		key:    listener.ExtraKeyRoles,
		action: listener.ActionRemove,
	})
}

// RemoveRolesByToken removes roles from a user by token RemoveRolesByToken 根据 Token 删除用户的指定角色。
func (m *Manager) RemoveRolesByToken(ctx context.Context, tokenValue string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByToken(ctx, tokenValue, roles, accessChange{
		apply:  sessionRemoveRoles,
		event:  listener.EventRoleChange,
		key:    listener.ExtraKeyRoles,
		action: listener.ActionRemove,
	})
}

// GetRoles retrieves the role list for a user GetRoles 获取用户的角色列表。
func (m *Manager) GetRoles(ctx context.Context, loginID string) ([]string, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Load roles by login ID 按登录 ID 加载角色
	return m.loadRolesByLoginID(ctx, loginID)
}

// GetRolesByToken retrieves the role list by token GetRolesByToken 根据 Token 获取角色列表
func (m *Manager) GetRolesByToken(ctx context.Context, tokenValue string) ([]string, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return nil, err
	}
	return m.loadRoles(ctx, nil, subject)
}

// HasRole checks if a user has a specific role HasRole 检查用户是否拥有指定角色。
func (m *Manager) HasRole(ctx context.Context, loginID string, role string) bool {
	if m.IsClosed() || loginID == "" || role == "" {
		return false
	}
	subject := AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}
	allowed, err := m.matchRole(ctx, subject, role)
	if err != nil {
		m.logger.Errorf("manager.HasRole: failed to load roles, loginID=%s, error=%v", subject.LoginID, err)
	}
	return allowed
}

// HasRoleByToken checks if a user has a specific role by token HasRoleByToken 根据 Token 检查用户是否拥有指定角色。
func (m *Manager) HasRoleByToken(ctx context.Context, tokenValue string, role string) bool {
	if m.IsClosed() || role == "" {
		return false
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		m.logger.Errorf("manager.HasRoleByToken: failed to load token info, error=%v", err)
		return false
	}
	allowed, err := m.matchRole(ctx, subject, role)
	if err != nil {
		m.logger.Errorf("manager.HasRoleByToken: failed to load roles, loginID=%s, error=%v", subject.LoginID, err)
	}
	return allowed
}

// HasRolesAnd checks if a user has all specified roles HasRolesAnd 检查用户是否拥有全部指定角色。
func (m *Manager) HasRolesAnd(ctx context.Context, loginID string, roles []string) bool {
	err := m.CheckRoleAnd(ctx, loginID, roles)
	return m.accessListAllowed("HasRolesAnd", err, derror.ErrRoleDenied)
}

// HasRolesAndByToken checks if a token user has all specified roles HasRolesAndByToken 根据 Token 检查全部角色。
func (m *Manager) HasRolesAndByToken(ctx context.Context, tokenValue string, roles []string) bool {
	err := m.CheckRoleAndByToken(ctx, tokenValue, roles)
	return m.accessListAllowed("HasRolesAndByToken", err, derror.ErrRoleDenied)
}

// HasRolesOr checks if a user has any specified role HasRolesOr 检查用户是否拥有任一指定角色
func (m *Manager) HasRolesOr(ctx context.Context, loginID string, roles []string) bool {
	err := m.CheckRoleOr(ctx, loginID, roles)
	return m.accessListAllowed("HasRolesOr", err, derror.ErrRoleDenied)
}

// HasRolesOrByToken checks if a token user has any specified role HasRolesOrByToken 根据 Token 检查任一角色
func (m *Manager) HasRolesOrByToken(ctx context.Context, tokenValue string, roles []string) bool {
	err := m.CheckRoleOrByToken(ctx, tokenValue, roles)
	return m.accessListAllowed("HasRolesOrByToken", err, derror.ErrRoleDenied)
}

// CheckRole checks if a user has a specific role CheckRole 校验用户是否拥有指定角色
func (m *Manager) CheckRole(ctx context.Context, loginID string, role string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}
	if role == "" {
		return derror.ErrInvalidParam
	}
	subject := AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}
	allowed, err := m.matchRole(ctx, subject, role)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: %s", derror.ErrRoleDenied, role)
	}
	return nil
}

// CheckRoleByToken checks if a token user has a specific role CheckRoleByToken 根据 Token 校验用户是否拥有指定角色
func (m *Manager) CheckRoleByToken(ctx context.Context, tokenValue string, role string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	if role == "" {
		return derror.ErrInvalidParam
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	allowed, err := m.matchRole(ctx, subject, role)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: %s", derror.ErrRoleDenied, role)
	}
	return nil
}

// CheckRoleAnd checks if a user has all specified roles CheckRoleAnd 校验用户是否拥有全部角色
func (m *Manager) CheckRoleAnd(ctx context.Context, loginID string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	return m.checkRoleList(ctx, AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}, nil, roles, true)
}

// CheckRoleAndByToken checks if a token user has all specified roles CheckRoleAndByToken 根据 Token 校验用户是否拥有全部角色
func (m *Manager) CheckRoleAndByToken(ctx context.Context, tokenValue string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	return m.checkRoleList(ctx, subject, nil, roles, true)
}

// CheckRoleOr checks if a user has any specified role CheckRoleOr 校验用户是否拥有任一角色
func (m *Manager) CheckRoleOr(ctx context.Context, loginID string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	return m.checkRoleList(ctx, AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}, nil, roles, false)
}

// CheckRoleOrByToken checks if a token user has any specified role CheckRoleOrByToken 根据 Token 校验用户是否拥有任一角色
func (m *Manager) CheckRoleOrByToken(ctx context.Context, tokenValue string, roles []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	return m.checkRoleList(ctx, subject, nil, roles, false)
}

// matchRole shares the decision and event without formatting a denial for boolean calls. matchRole 统一单项角色判断和事件，布尔查询无需构造拒绝错误。
func (m *Manager) matchRole(ctx context.Context, subject AccessSubject, role string) (bool, error) {
	values, err := m.loadRoles(ctx, nil, subject)
	if err != nil {
		return false, err
	}
	allowed := m.hasRoleInList(values, role)
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, subject.LoginID, subject.Device, subject.DeviceID, subject.Token, map[string]any{
			listener.ExtraKeyRole:   role,
			listener.ExtraKeyResult: allowed,
		})
	}
	return allowed, nil
}

// hasRoleInList checks whether role exists hasRoleInList 检查角色是否存在。
func (m *Manager) hasRoleInList(roles []string, role string) bool {
	matcher := m.strategy.RoleMatcher

	// Check each role 逐个检查角色。
	for _, r := range roles {
		if matcher(r, role) {
			return true
		}
	}
	return false
}

// hasAllRoles checks whether all roles exist hasAllRoles 检查是否拥有全部角色。
func (m *Manager) hasAllRoles(roles []string, required []string) bool {
	// Reject empty requirement 拒绝空的角色要求
	if len(required) == 0 {
		return false
	}

	// Check each required role 逐个检查必需角色
	for _, need := range required {
		if need == "" {
			return false
		}
		if !m.hasRoleInList(roles, need) {
			return false
		}
	}
	return true
}

// hasAnyRole checks whether any role exists hasAnyRole 检查是否拥有任一角色
func (m *Manager) hasAnyRole(roles []string, required []string) bool {
	// Check each candidate 逐个检查候选角色。
	for _, need := range required {
		if need == "" {
			continue
		}
		if m.hasRoleInList(roles, need) {
			return true
		}
	}
	return false
}
