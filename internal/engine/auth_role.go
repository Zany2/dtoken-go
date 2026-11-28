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

	// Validate token and load context 校验 Token 并加载上下文
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		return nil, err
	}

	// Resolve roles by token 根据 Token 解析角色
	return m.loadRoles(ctx, &sess, AccessSubject{
		LoginID:  tokenInfo.LoginID,
		Device:   tokenInfo.Device,
		DeviceID: tokenInfo.DeviceID,
		Token:    tokenValue,
	})
}

// HasRole checks if a user has a specific role HasRole 检查用户是否拥有指定角色。
func (m *Manager) HasRole(ctx context.Context, loginID string, role string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate required parameters 校验必要参数
	if loginID == "" || role == "" {
		return false
	}

	// Load roles 加载角色
	roles, err := m.loadRolesByLoginID(ctx, loginID)
	if err != nil {
		m.logger.Errorf("manager.HasRole: failed to load roles, loginID=%s, error=%v", loginID, err)
		return false
	}

	// Calculate role result 计算角色结果
	hasRole := m.hasRoleInList(roles, role)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, loginID, "", "", "", map[string]any{
			listener.ExtraKeyRole:   role,
			listener.ExtraKeyResult: hasRole,
		})
	}

	return hasRole
}

// HasRoleByToken checks if a user has a specific role by token HasRoleByToken 根据 Token 检查用户是否拥有指定角色。
func (m *Manager) HasRoleByToken(ctx context.Context, tokenValue string, role string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate role 校验角色
	if role == "" {
		return false
	}

	// Validate token and load context 校验 Token 并加载上下文
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		m.logger.Errorf("manager.HasRoleByToken: failed to get token info, token=%s, error=%v", tokenValue, err)
		return false
	}

	// Build access subject 构建访问主体
	device, deviceID := tokenInfo.Device, tokenInfo.DeviceID

	// Load roles by token 根据 Token 加载角色
	roles, err := m.loadRoles(ctx, &sess, AccessSubject{
		LoginID:  tokenInfo.LoginID,
		Device:   device,
		DeviceID: deviceID,
		Token:    tokenValue,
	})
	if err != nil {
		m.logger.Errorf("manager.HasRoleByToken: failed to load roles, loginID=%s, error=%v", tokenInfo.LoginID, err)
		return false
	}

	// Calculate role result 计算角色结果
	hasRole := m.hasRoleInList(roles, role)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, tokenInfo.LoginID, device, deviceID, tokenValue, map[string]any{
			listener.ExtraKeyRole:   role,
			listener.ExtraKeyResult: hasRole,
		})
	}

	return hasRole
}

// HasRolesAnd checks if a user has all specified roles HasRolesAnd 检查用户是否拥有全部指定角色。
func (m *Manager) HasRolesAnd(ctx context.Context, loginID string, roles []string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return false
	}

	// Load roles 加载角色
	roleList, err := m.loadRolesByLoginID(ctx, loginID)
	if err != nil {
		m.logger.Errorf("manager.HasRolesAnd: failed to load roles, loginID=%s, error=%v", loginID, err)
		return false
	}

	// Calculate AND result 计算 AND 结果
	hasAll := m.hasAllRoles(roleList, roles)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, loginID, "", "", "", map[string]any{
			listener.ExtraKeyRoles:  roles,
			listener.ExtraKeyLogic:  listener.LogicAnd,
			listener.ExtraKeyResult: hasAll,
		})
	}

	return hasAll
}

// HasRolesAndByToken checks if a token user has all specified roles HasRolesAndByToken 根据 Token 检查全部角色。
func (m *Manager) HasRolesAndByToken(ctx context.Context, tokenValue string, roles []string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate token and load context 校验 Token 并加载上下文
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		m.logger.Errorf("manager.HasRolesAndByToken: failed to get token info, token=%s, error=%v", tokenValue, err)
		return false
	}

	// Build access subject 构建访问主体
	device, deviceID := tokenInfo.Device, tokenInfo.DeviceID

	// Load roles by token 根据 Token 加载角色
	roleList, err := m.loadRoles(ctx, &sess, AccessSubject{
		LoginID:  tokenInfo.LoginID,
		Device:   device,
		DeviceID: deviceID,
		Token:    tokenValue,
	})
	if err != nil {
		m.logger.Errorf("manager.HasRolesAndByToken: failed to load roles, loginID=%s, error=%v", tokenInfo.LoginID, err)
		return false
	}

	// Calculate AND result 计算 AND 结果
	hasAll := m.hasAllRoles(roleList, roles)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, tokenInfo.LoginID, device, deviceID, tokenValue, map[string]any{
			listener.ExtraKeyRoles:  roles,
			listener.ExtraKeyLogic:  listener.LogicAnd,
			listener.ExtraKeyResult: hasAll,
		})
	}

	return hasAll
}

// HasRolesOr checks if a user has any specified role HasRolesOr 检查用户是否拥有任一指定角色
func (m *Manager) HasRolesOr(ctx context.Context, loginID string, roles []string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return false
	}

	// Load roles 加载角色
	roleList, err := m.loadRolesByLoginID(ctx, loginID)
	if err != nil {
		m.logger.Errorf("manager.HasRolesOr: failed to load roles, loginID=%s, error=%v", loginID, err)
		return false
	}

	// Calculate OR result 计算 OR 结果
	hasAny := m.hasAnyRole(roleList, roles)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, loginID, "", "", "", map[string]any{
			listener.ExtraKeyRoles:  roles,
			listener.ExtraKeyLogic:  listener.LogicOr,
			listener.ExtraKeyResult: hasAny,
		})
	}

	return hasAny
}

// HasRolesOrByToken checks if a token user has any specified role HasRolesOrByToken 根据 Token 检查任一角色
func (m *Manager) HasRolesOrByToken(ctx context.Context, tokenValue string, roles []string) bool {
	if m.IsClosed() {
		return false
	}

	// Validate token and load context 校验 Token 并加载上下文
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		m.logger.Errorf("manager.HasRolesOrByToken: failed to get token info, token=%s, error=%v", tokenValue, err)
		return false
	}

	// Build access subject 构建访问主体
	device, deviceID := tokenInfo.Device, tokenInfo.DeviceID

	// Load roles by token 根据 Token 加载角色
	roleList, err := m.loadRoles(ctx, &sess, AccessSubject{
		LoginID:  tokenInfo.LoginID,
		Device:   device,
		DeviceID: deviceID,
		Token:    tokenValue,
	})
	if err != nil {
		m.logger.Errorf("manager.HasRolesOrByToken: failed to load roles, loginID=%s, error=%v", tokenInfo.LoginID, err)
		return false
	}

	// Calculate OR result 计算 OR 结果
	hasAny := m.hasAnyRole(roleList, roles)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, tokenInfo.LoginID, device, deviceID, tokenValue, map[string]any{
			listener.ExtraKeyRoles:  roles,
			listener.ExtraKeyLogic:  listener.LogicOr,
			listener.ExtraKeyResult: hasAny,
		})
	}

	return hasAny
}

// CheckRole checks if a user has a specific role CheckRole 校验用户是否拥有指定角色
func (m *Manager) CheckRole(ctx context.Context, loginID string, role string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Validate role is not empty 校验角色不为空。
	if role == "" {
		return derror.ErrInvalidParam
	}

	// Load roles 加载角色
	roles, err := m.loadRolesByLoginID(ctx, loginID)
	if err != nil {
		return err
	}

	// Calculate role result 计算角色结果
	hasRole := m.hasRoleInList(roles, role)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, loginID, "", "", "", map[string]any{
			listener.ExtraKeyRole:   role,
			listener.ExtraKeyResult: hasRole,
		})
	}

	if !hasRole {
		return fmt.Errorf("%w: %s", derror.ErrRoleDenied, role)
	}
	return nil
}

// CheckRoleByToken checks if a token user has a specific role CheckRoleByToken 根据 Token 校验用户是否拥有指定角色
func (m *Manager) CheckRoleByToken(ctx context.Context, tokenValue string, role string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate role is not empty 校验角色不为空。
	if role == "" {
		return derror.ErrInvalidParam
	}

	// Validate token and load context 校验 Token 并加载上下文
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		return err
	}

	// Build access subject 构建访问主体
	device, deviceID := tokenInfo.Device, tokenInfo.DeviceID

	// Load roles by token 根据 Token 加载角色
	roles, err := m.loadRoles(ctx, &sess, AccessSubject{
		LoginID:  tokenInfo.LoginID,
		Device:   device,
		DeviceID: deviceID,
		Token:    tokenValue,
	})
	if err != nil {
		return err
	}

	// Calculate role result 计算角色结果
	hasRole := m.hasRoleInList(roles, role)

	// Trigger role check event 触发角色校验事件
	if m.eventManager != nil && m.eventManager.NeedsDispatch(listener.EventRoleCheck) {
		m.triggerEvent(listener.EventRoleCheck, tokenInfo.LoginID, device, deviceID, tokenValue, map[string]any{
			listener.ExtraKeyRole:   role,
			listener.ExtraKeyResult: hasRole,
		})
	}

	if !hasRole {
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

	// Validate once and share access matching with combined checks. 单次校验，并与组合检查共用权限匹配逻辑。
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		return err
	}
	return m.checkRoleList(ctx, AccessSubject{
		AuthType: m.config.AuthType,
		LoginID:  tokenInfo.LoginID,
		Device:   tokenInfo.Device,
		DeviceID: tokenInfo.DeviceID,
		Token:    tokenValue,
	}, &sess, roles, true)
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

	// Validate once and share access matching with combined checks. 单次校验，并与组合检查共用权限匹配逻辑。
	sess, tokenInfo, err := m.checkLoginAndGetContextWithOptions(ctx, tokenValue, checkLoginOptions{tokenOnly: true, allowRenew: true})
	if err != nil {
		return err
	}
	return m.checkRoleList(ctx, AccessSubject{
		AuthType: m.config.AuthType,
		LoginID:  tokenInfo.LoginID,
		Device:   tokenInfo.Device,
		DeviceID: tokenInfo.DeviceID,
		Token:    tokenValue,
	}, &sess, roles, false)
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
