// @Author daixk 2025/12/22 15:56:00
package dtoken

import (
	"time"

	"github.com/Zany2/dtoken-go/config"
)

// LoginOptions describes a typed login request. LoginOptions 描述类型化登录请求。
type LoginOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Device stores the device type. Device 存储设备类型。
	Device string
	// DeviceID stores the concrete device id. DeviceID 存储具体设备 ID。
	DeviceID string
	// Timeout overrides the initial lifetime when positive; renewal uses stored whole seconds rounded up. Timeout 为正时覆盖首次有效期，否则沿用全局配置；续期使用向上取整的存储秒数。
	Timeout time.Duration
	// ActiveTimeout requires DynamicActiveTimeout for nonzero overrides; zero inherits config and negative values disable inactivity expiry. ActiveTimeout 非零覆盖要求开启 DynamicActiveTimeout；零继承配置，负数禁用不活跃过期。
	ActiveTimeout time.Duration
	// Token stores a pre-created token. Token 存储预创建 Token。
	Token string
	// Extra stores token extension data. Extra 存储 Token 扩展数据。
	Extra map[string]any
	// TerminalExtra stores terminal extension data. TerminalExtra 存储终端扩展数据。
	TerminalExtra map[string]any
	// IsConcurrent overrides concurrent login switch. IsConcurrent 覆盖并发登录开关。
	IsConcurrent *bool
	// IsShare overrides reuse for concurrent login; only supplied device fields filter candidates. IsShare 覆盖并发登录的共享开关，仅按已提供的设备字段筛选候选终端。
	IsShare *bool
	// MaxLoginCount overrides max login count. MaxLoginCount 覆盖最大登录数量。
	MaxLoginCount *int64
	// ReplacedLoginExitMode overrides non-concurrent strategy. ReplacedLoginExitMode 覆盖非并发登录处理策略。
	ReplacedLoginExitMode *config.ReplacedLoginExitMode
	// OverflowLogoutMode overrides overflow terminal mode. OverflowLogoutMode 覆盖超限终端处理模式。
	OverflowLogoutMode *config.LogoutMode
}

// RefreshTokenOptions describes a typed refresh-token login request. RefreshTokenOptions 描述类型化刷新令牌登录请求。
type RefreshTokenOptions struct {
	// LoginOptions carries the base login options. LoginOptions 包含基础登录选项。
	LoginOptions
	// RefreshTimeout stores custom refresh token timeout. RefreshTimeout 存储自定义刷新令牌超时时间。
	RefreshTimeout time.Duration
}

// LogoutOptions describes a typed logout or terminal operation. LogoutOptions 描述类型化登出或终端操作。
type LogoutOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Token stores the target token. Token 存储目标 Token。
	Token string
	// Device stores the device type. Device 存储设备类型。
	Device string
	// DeviceID stores the concrete device id. DeviceID 存储具体设备 ID。
	DeviceID string
}

// TerminateOptions describes a typed terminal operation. TerminateOptions 描述类型化终端操作。
type TerminateOptions = LogoutOptions

// DisableOptions describes an account disable request. DisableOptions 描述账号封禁请求。
type DisableOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Duration stores disable duration. Duration 存储封禁时长。
	Duration time.Duration
	// Reason stores disable reason. Reason 存储封禁原因。
	Reason string
}

// ServiceDisableOptions describes a service-scoped disable request. ServiceDisableOptions 描述服务维度封禁请求。
type ServiceDisableOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Service stores disabled service name. Service 存储被封禁服务名。
	Service string
	// Level stores disable level. Level 存储封禁等级。
	Level int
	// Duration stores disable duration. Duration 存储封禁时长。
	Duration time.Duration
	// Reason stores disable reason. Reason 存储封禁原因。
	Reason string
}

// DeviceDisableOptions describes a device-scoped disable request. DeviceDisableOptions 描述设备维度封禁请求。
type DeviceDisableOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Device stores disabled device type. Device 存储被封禁设备类型。
	Device string
	// DeviceID stores disabled concrete device id. DeviceID 存储被封禁具体设备 ID。
	DeviceID string
	// Duration stores disable duration. Duration 存储封禁时长。
	Duration time.Duration
	// Reason stores disable reason. Reason 存储封禁原因。
	Reason string
}

// PermissionOptions describes permission mutations and checks. PermissionOptions 描述权限变更和校验。
type PermissionOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Token stores the target token. Token 存储目标 Token。
	Token string
	// Permission stores one permission. Permission 存储单个权限。
	Permission string
	// Permissions adds requirements for batch operations only. Permissions 仅用于批量操作，可与 Permission 合并。
	Permissions []string
}

// RoleOptions describes role mutations and checks. RoleOptions 描述角色变更和校验。
type RoleOptions struct {
	// LoginID stores the subject id. LoginID 存储主体 ID。
	LoginID string
	// Token stores the target token. Token 存储目标 Token。
	Token string
	// Role stores one role. Role 存储单个角色。
	Role string
	// Roles adds requirements for batch operations only. Roles 仅用于批量操作，可与 Role 合并。
	Roles []string
}

// mergeAccessValues prepends a single grant without modifying the caller's list. mergeAccessValues 将单个权限或角色放在列表前，不修改调用方的切片。
func mergeAccessValues(single string, values []string) []string {
	if single == "" {
		return values
	}
	merged := make([]string, 1, len(values)+1)
	merged[0] = single
	return append(merged, values...)
}
