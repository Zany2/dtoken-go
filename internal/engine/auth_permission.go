// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"fmt"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// AddPermissions adds permissions to a user. AddPermissions 为用户添加权限。
func (m *Manager) AddPermissions(ctx context.Context, loginID string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByLoginID(ctx, loginID, permissions, accessChange{
		apply:  sessionAddPermissions,
		event:  listener.EventPermissionChange,
		key:    listener.ExtraKeyPermissions,
		action: listener.ActionAdd,
	})
}

// AddPermissionsByToken adds permissions to a user by token. AddPermissionsByToken 根据 Token 为用户添加权限。
func (m *Manager) AddPermissionsByToken(ctx context.Context, tokenValue string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByToken(ctx, tokenValue, permissions, accessChange{
		apply:  sessionAddPermissions,
		event:  listener.EventPermissionChange,
		key:    listener.ExtraKeyPermissions,
		action: listener.ActionAdd,
	})
}

// RemovePermissions removes permissions from a user. RemovePermissions 删除用户的指定权限。
func (m *Manager) RemovePermissions(ctx context.Context, loginID string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByLoginID(ctx, loginID, permissions, accessChange{
		apply:  sessionRemovePermissions,
		event:  listener.EventPermissionChange,
		key:    listener.ExtraKeyPermissions,
		action: listener.ActionRemove,
	})
}

// RemovePermissionsByToken removes permissions from a user by token. RemovePermissionsByToken 根据 Token 删除用户的指定权限。
func (m *Manager) RemovePermissionsByToken(ctx context.Context, tokenValue string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.mutateAccessByToken(ctx, tokenValue, permissions, accessChange{
		apply:  sessionRemovePermissions,
		event:  listener.EventPermissionChange,
		key:    listener.ExtraKeyPermissions,
		action: listener.ActionRemove,
	})
}

// GetPermissions retrieves the permission list for a user. GetPermissions 获取用户的权限列表。
func (m *Manager) GetPermissions(ctx context.Context, loginID string) ([]string, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Load permissions by login ID 按登录 ID 加载权限。
	return m.loadPermissionsByLoginID(ctx, loginID)
}

// GetPermissionsByToken retrieves the permission list by token. GetPermissionsByToken 根据 Token 获取权限列表。
func (m *Manager) GetPermissionsByToken(ctx context.Context, tokenValue string) ([]string, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return nil, err
	}
	return m.loadPermissions(ctx, nil, subject)
}

// HasPermission checks if a user has a specific permission. HasPermission 检查用户是否拥有指定权限。
func (m *Manager) HasPermission(ctx context.Context, loginID string, permission string) bool {
	if m.IsClosed() || loginID == "" || permission == "" {
		return false
	}
	subject := AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}
	allowed, err := m.matchPermission(ctx, subject, permission)
	if err != nil {
		m.logger.Errorf("manager.HasPermission: failed to load permissions, loginID=%s, error=%v", subject.LoginID, err)
	}
	return allowed
}

// HasPermissionByToken checks if a user has a specific permission by token. HasPermissionByToken 根据 Token 检查用户是否拥有指定权限。
func (m *Manager) HasPermissionByToken(ctx context.Context, tokenValue string, permission string) bool {
	if m.IsClosed() || permission == "" {
		return false
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		m.logger.Errorf("manager.HasPermissionByToken: failed to load token info, error=%v", err)
		return false
	}
	allowed, err := m.matchPermission(ctx, subject, permission)
	if err != nil {
		m.logger.Errorf("manager.HasPermissionByToken: failed to load permissions, loginID=%s, error=%v", subject.LoginID, err)
	}
	return allowed
}

// HasPermissionsAnd checks if a user has all specified permissions. HasPermissionsAnd 检查用户是否拥有全部指定权限。
func (m *Manager) HasPermissionsAnd(ctx context.Context, loginID string, permissions []string) bool {
	err := m.CheckPermissionAnd(ctx, loginID, permissions)
	return m.accessListAllowed("HasPermissionsAnd", err, derror.ErrPermissionDenied)
}

// HasPermissionsAndByToken checks if a token user has all specified permissions. HasPermissionsAndByToken 根据 Token 检查全部权限。
func (m *Manager) HasPermissionsAndByToken(ctx context.Context, tokenValue string, permissions []string) bool {
	err := m.CheckPermissionAndByToken(ctx, tokenValue, permissions)
	return m.accessListAllowed("HasPermissionsAndByToken", err, derror.ErrPermissionDenied)
}

// HasPermissionsOr checks if a user has any specified permission. HasPermissionsOr 检查用户是否拥有任一指定权限。
func (m *Manager) HasPermissionsOr(ctx context.Context, loginID string, permissions []string) bool {
	err := m.CheckPermissionOr(ctx, loginID, permissions)
	return m.accessListAllowed("HasPermissionsOr", err, derror.ErrPermissionDenied)
}

// HasPermissionsOrByToken checks if a token user has any specified permission. HasPermissionsOrByToken 根据 Token 检查任一权限。
func (m *Manager) HasPermissionsOrByToken(ctx context.Context, tokenValue string, permissions []string) bool {
	err := m.CheckPermissionOrByToken(ctx, tokenValue, permissions)
	return m.accessListAllowed("HasPermissionsOrByToken", err, derror.ErrPermissionDenied)
}

// CheckPermission checks if a user has a specific permission. CheckPermission 校验用户是否拥有指定权限。
func (m *Manager) CheckPermission(ctx context.Context, loginID string, permission string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}
	if permission == "" {
		return derror.ErrInvalidParam
	}
	subject := AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}
	allowed, err := m.matchPermission(ctx, subject, permission)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: %s", derror.ErrPermissionDenied, permission)
	}
	return nil
}

// CheckPermissionByToken checks if a token user has a specific permission. CheckPermissionByToken 根据 Token 校验用户是否拥有指定权限。
func (m *Manager) CheckPermissionByToken(ctx context.Context, tokenValue string, permission string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	if permission == "" {
		return derror.ErrInvalidParam
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	allowed, err := m.matchPermission(ctx, subject, permission)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("%w: %s", derror.ErrPermissionDenied, permission)
	}
	return nil
}

// CheckPermissionAnd checks if a user has all specified permissions. CheckPermissionAnd 校验用户是否拥有全部权限。
func (m *Manager) CheckPermissionAnd(ctx context.Context, loginID string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	return m.checkPermissionList(ctx, AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}, nil, permissions, true)
}

// CheckPermissionAndByToken checks if a token user has all specified permissions. CheckPermissionAndByToken 根据 Token 校验用户是否拥有全部权限。
func (m *Manager) CheckPermissionAndByToken(ctx context.Context, tokenValue string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	return m.checkPermissionList(ctx, subject, nil, permissions, true)
}

// CheckPermissionOr checks if a user has any specified permission. CheckPermissionOr 校验用户是否拥有任一权限。
func (m *Manager) CheckPermissionOr(ctx context.Context, loginID string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	return m.checkPermissionList(ctx, AccessSubject{AuthType: m.config.AuthType, LoginID: loginID}, nil, permissions, false)
}

// CheckPermissionOrByToken checks if a token user has any specified permission. CheckPermissionOrByToken 根据 Token 校验用户是否拥有任一权限。
func (m *Manager) CheckPermissionOrByToken(ctx context.Context, tokenValue string, permissions []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}
	subject, err := m.tokenAccessSubject(ctx, tokenValue, false)
	if err != nil {
		return err
	}
	return m.checkPermissionList(ctx, subject, nil, permissions, false)
}

// matchPermission shares the decision and event without formatting a denial for boolean calls. matchPermission 统一单项权限判断和事件，布尔查询无需构造拒绝错误。
func (m *Manager) matchPermission(ctx context.Context, subject AccessSubject, permission string) (bool, error) {
	values, err := m.loadPermissions(ctx, nil, subject)
	if err != nil {
		return false, err
	}
	allowed := m.hasPermissionInList(values, permission)
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventPermissionCheck) {
		m.triggerEvent(listener.EventPermissionCheck, subject.LoginID, subject.Device, subject.DeviceID, subject.Token, map[string]any{
			listener.ExtraKeyPermission: permission,
			listener.ExtraKeyResult:     allowed,
		})
	}
	return allowed, nil
}

// hasPermissionInList checks if permission exists in permission list. hasPermissionInList 判断权限是否存在。
func (m *Manager) hasPermissionInList(perms []string, permission string) bool {
	matcher := m.strategy.PermissionMatcher

	// Check each permission 逐个检查权限。
	for _, p := range perms {
		if matcher(p, permission) {
			return true
		}
	}
	return false
}

// hasAllPermissions checks whether all permissions exist. hasAllPermissions 检查是否拥有全部权限。
func (m *Manager) hasAllPermissions(perms []string, required []string) bool {
	// Reject empty requirement 空需求直接拒绝。
	if len(required) == 0 {
		return false
	}

	// Check each required permission 逐个检查必需权限。
	for _, need := range required {
		if need == "" {
			return false
		}
		if !m.hasPermissionInList(perms, need) {
			return false
		}
	}
	return true
}

// hasAnyPermission checks whether any permission exists. hasAnyPermission 检查是否拥有任一权限。
func (m *Manager) hasAnyPermission(perms []string, required []string) bool {
	// Check each candidate 逐个检查候选权限。
	for _, need := range required {
		if need == "" {
			continue
		}
		if m.hasPermissionInList(perms, need) {
			return true
		}
	}
	return false
}
