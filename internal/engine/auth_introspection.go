// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"

	derror "github.com/Zany2/dtoken-go/errors"
)

// TokenIntrospection describes token introspection result. TokenIntrospection 描述令牌自省结果。
type TokenIntrospection struct {
	// Active reports whether token can access protected resources. Active 表示令牌是否可访问受保护资源。
	Active bool `json:"active"`
	// AuthType stores auth namespace. AuthType 存储认证命名空间。
	AuthType string `json:"authType,omitempty"`
	// LoginID stores subject identifier. LoginID 存储主体标识。
	LoginID string `json:"loginId,omitempty"`
	// Device stores device type. Device 存储设备类型。
	Device string `json:"device,omitempty"`
	// DeviceID stores concrete device id. DeviceID 存储具体设备 ID。
	DeviceID string `json:"deviceId,omitempty"`
	// CreateTime stores token creation time. CreateTime 存储令牌创建时间。
	CreateTime int64 `json:"createTime,omitempty"`
	// ExpiresIn stores remaining token lifetime seconds. ExpiresIn 存储令牌剩余有效秒数。
	ExpiresIn int64 `json:"expiresIn,omitempty"`
	// Timeout stores configured token timeout seconds. Timeout 存储令牌配置超时秒数。
	Timeout int64 `json:"timeout,omitempty"`
	// ActiveTimeout stores resolved inactive timeout seconds. ActiveTimeout 存储解析后生效的不活跃超时秒数。
	ActiveTimeout int64 `json:"activeTimeout,omitempty"`
	// Permissions stores resolved permissions. Permissions 存储解析后的权限列表。
	Permissions []string `json:"permissions,omitempty"`
	// Roles stores resolved roles. Roles 存储解析后的角色列表。
	Roles []string `json:"roles,omitempty"`
	// Extra stores token extension data. Extra 存储令牌扩展数据。
	Extra map[string]any `json:"extra,omitempty"`
	// Error stores inactive reason. Error 存储非活跃原因。
	Error string `json:"error,omitempty"`
}

// IntrospectToken inspects token validity without renewal side effects. IntrospectToken 无续期副作用地检查令牌状态。
func (m *Manager) IntrospectToken(ctx context.Context, tokenValue string) (*TokenIntrospection, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	result := &TokenIntrospection{Active: false}
	if tokenValue == "" {
		result.Error = "invalid_token"
		return result, nil
	}

	// Reuse the canonical login-state validation so detached terminal records do not cause false inactive results. 复用统一登录态校验，避免终端记录脱离时误判为非活跃。
	sess, record, activeTimeout, err := m.checkLoginContextWithTimeout(ctx, tokenValue, checkLoginOptions{checkDisable: true})
	if err != nil {
		if isTokenInactiveError(err) || errors.Is(err, derror.ErrSessionNotFound) ||
			errors.Is(err, derror.ErrAccountDisabled) || errors.Is(err, derror.ErrDeviceDisabled) {
			result.Error = err.Error()
			return result, nil
		}
		return nil, err
	}

	ttl, err := m.GetTokenTTL(ctx, tokenValue)
	if err != nil {
		return nil, err
	}
	if ttl == -2 {
		// Treat expiry between validation and TTL lookup as inactive. 校验与 TTL 查询之间发生过期时按非活跃处理。
		result.Error = "invalid_token"
		return result, nil
	}

	// Skip extension reads and decoding when the token disappeared during inspection. 自省期间 Token 已失效时跳过扩展数据读取和解码。
	if err := m.loadTokenExtra(ctx, record); err != nil {
		// Retirement can remove Extra after the TTL check. A live login with missing Extra is still an error. TTL 检查后下线可能删除扩展数据，登录仍有效时缺失扩展数据仍应报错。
		if errors.Is(err, derror.ErrKeyNotFound) {
			if stateErr := m.checkTokenRecordMapping(ctx, tokenValue, record); stateErr != nil {
				return introspectionStateChange(stateErr)
			}
		}
		return nil, err
	}
	tokenInfo := &record.TokenInfo
	subject := AccessSubject{
		AuthType: m.config.AuthType,
		LoginID:  tokenInfo.LoginID,
		Device:   tokenInfo.Device,
		DeviceID: tokenInfo.DeviceID,
		Token:    tokenValue,
	}

	permissions, err := m.loadPermissions(ctx, &sess, subject)
	if err != nil {
		return nil, err
	}
	roles, err := m.loadRoles(ctx, &sess, subject)
	if err != nil {
		return nil, err
	}

	// Provider calls may outlive the login. Do not return data from a retired or reused credential. 提供器查询期间登录可能失效，不能返回已下线或已复用凭据的旧数据。
	if err := m.checkTokenRecordMapping(ctx, tokenValue, record); err != nil {
		return introspectionStateChange(err)
	}

	result.Active = true
	result.AuthType = m.config.AuthType
	result.LoginID = tokenInfo.LoginID
	result.Device = tokenInfo.Device
	result.DeviceID = tokenInfo.DeviceID
	result.CreateTime = tokenInfo.CreateTime
	result.ExpiresIn = ttl
	result.Timeout = tokenInfo.Timeout
	result.ActiveTimeout = activeTimeout
	result.Permissions = permissions
	result.Roles = roles
	result.Extra = tokenInfo.Extra
	return result, nil
}

// introspectionStateChange returns only the late inactive reason, preserving storage failures as errors. introspectionStateChange 仅返回自省期间的失效原因，存储故障仍作为错误返回。
func introspectionStateChange(err error) (*TokenIntrospection, error) {
	if !isTokenInactiveError(err) {
		return nil, err
	}
	if errors.Is(err, derror.ErrInvalidToken) {
		return &TokenIntrospection{Error: "invalid_token"}, nil
	}
	return &TokenIntrospection{Error: err.Error()}, nil
}

// isTokenInactiveError reports whether an error should become inactive introspection. isTokenInactiveError 判断错误是否应映射为非活跃自省结果。
func isTokenInactiveError(err error) bool {
	return errors.Is(err, derror.ErrInvalidToken) ||
		errors.Is(err, derror.ErrTokenExpired) ||
		errors.Is(err, derror.ErrActiveTimeout) ||
		errors.Is(err, derror.ErrTokenKickout) ||
		errors.Is(err, derror.ErrTokenReplaced)
}
