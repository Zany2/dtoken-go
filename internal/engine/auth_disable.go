// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// Disable disables an account for a specified duration, where zero means permanent. Disable 按指定时长封禁账号，时长为零表示永久封禁。
func (m *Manager) Disable(ctx context.Context, loginID string, duration time.Duration, reason ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Validate disable duration 校验封禁时长。
	if duration < 0 {
		return derror.ErrInvalidParam
	}

	// Lock account writes 锁定账号写操作。
	unlock := m.lockLoginWrite(loginID)

	// Release lock on function exit 函数退出时释放锁。
	defer func() { unlock() }()

	// Load session before disable 封禁前先尝试加载 Session，存储出错时在保存封禁信息前返回
	sess, err := m.getSession(ctx, loginID)
	if err != nil {
		// Ignore a missing session to allow repeated disabling; propagate other storage errors. 忽略不存在的会话，允许重复封禁；其他存储错误直接返回。
		if !errors.Is(err, derror.ErrSessionNotFound) {
			return err
		}
	}

	// Build account disable information. 构建账号封禁信息。
	disableInfo := DisableInfo{
		DisableTime: time.Now().Unix(),
	}
	if len(reason) > 0 && reason[0] != "" {
		disableInfo.DisableReason = reason[0]
	}

	// Save account disable marker 保存账号封禁标记。
	if err = m.saveDisableMarker(ctx, m.getDisableKey(loginID), disableMarker{DisableInfo: disableInfo, LoginID: loginID, Kind: "account"}, duration); err != nil {
		return err
	}

	// Retire the captured terminals before losing their index; cleanup must finish before untie. 丢失终端索引前使其失效，确保解封前清理完成。
	if sess != nil {
		if err = m.retireDisabledTerminals(ctx, sess); err != nil {
			return err
		}

		// Delete only the session whose terminals were processed. 只删除已完成终端清理的会话。
		if err = m.storage.Delete(ctx, m.getSessionKey(loginID)); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Release lock before events 触发事件前释放锁。
	unlock()
	unlock = func() {}

	if sess != nil {
		// Trigger session destroy event 触发销毁 Session 事件
		m.triggerEvent(listener.EventDestroySession, loginID, "", "", "", nil)
	}

	// Trigger disable event 触发封禁事件
	m.triggerEvent(listener.EventDisable, loginID, "", "", "", map[string]any{
		"reason":   disableInfo.DisableReason,
		"duration": duration.Seconds(),
	})

	return nil
}

// Untie removes the disable status from an account. Untie 解封账号。
func (m *Manager) Untie(ctx context.Context, loginID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Serialize account disable and untie operations. 串行化账号封禁与解封操作。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Resolve ownership before deleting the canonical account marker. 删除规范账号封禁标记前先核对归属。
	record, err := m.loadAccountDisableRecord(ctx, loginID)
	if err != nil {
		return err
	}
	changed, err := m.deleteDisableRecord(ctx, record)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}

	// Release the account lock before dispatching lifecycle events. 触发生命周期事件前释放账号锁。
	unlock()
	unlock = func() {}

	// Trigger untie event 触发解禁事件
	m.triggerEvent(listener.EventUntie, loginID, "", "", "", nil)

	return nil
}

// IsDisable checks if an account is disabled. IsDisable 检查账号是否被封禁。
func (m *Manager) IsDisable(ctx context.Context, loginID string) bool {
	return errors.Is(m.CheckDisable(ctx, loginID), derror.ErrAccountDisabled)
}

// GetDisableInfo retrieves disable information for an account. GetDisableInfo 获取账号的封禁信息。
func (m *Manager) GetDisableInfo(ctx context.Context, loginID string) (*DisableInfo, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Load only an identity-matched account record. 仅加载身份匹配的账号封禁记录。
	record, err := m.loadAccountDisableRecord(ctx, loginID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, derror.ErrAccountNotDisabled
	}

	// Return the unchanged public metadata shape. 返回保持原有结构的公开元数据。
	disableInfo := record.marker.DisableInfo
	return &disableInfo, nil
}

// GetDisableTTL returns remaining account disable seconds: -2 for enabled, -1 for permanent, and positive values for remaining time. GetDisableTTL 返回账号剩余封禁秒数：-2 表示未封禁，-1 表示永久封禁，正数表示剩余时间。
func (m *Manager) GetDisableTTL(ctx context.Context, loginID string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return 0, derror.ErrIDIsEmpty
	}

	// Resolve ownership before reading the remaining lifetime. 读取剩余有效期前先核对归属。
	record, err := m.loadAccountDisableRecord(ctx, loginID)
	if err != nil {
		return 0, err
	}
	if record == nil {
		return -2, nil
	}
	return m.getDisableTTL(ctx, record.key)
}

// DisableService disables a specific service for an account. DisableService 封禁账号的指定服务。
func (m *Manager) DisableService(ctx context.Context, loginID, service string, duration time.Duration, reason ...string) error {
	return m.DisableServiceLevel(ctx, loginID, service, 0, duration, reason...)
}

// DisableServiceLevel disables a specific service for an account with a level. DisableServiceLevel 封禁账号的指定服务并设置封禁等级。
func (m *Manager) DisableServiceLevel(ctx context.Context, loginID, service string, level int, duration time.Duration, reason ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize service name 规范化服务名称。
	service = strings.TrimSpace(service)

	// Validate service name 校验服务名称。
	if service == "" {
		return derror.ErrInvalidParam
	}

	// Validate service level 校验服务封禁等级。
	if level < 0 {
		return derror.ErrInvalidParam
	}

	// Validate disable duration 校验封禁时长。
	if duration < 0 {
		return derror.ErrInvalidParam
	}

	// Serialize service disable writes with login and untie operations. 与登录及解封操作串行化服务封禁写入。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Build service disable info 构建服务封禁信息。
	info := ServiceDisableInfo{
		Service:     service,
		Level:       level,
		DisableTime: time.Now().Unix(),
	}

	// Fill disable reason 填充封禁原因。
	if len(reason) > 0 && reason[0] != "" {
		info.DisableReason = reason[0]
	}

	// Persist the owner alongside the unchanged public service fields. 保存账号归属及原有公开服务字段。
	marker := disableMarker{
		DisableInfo: DisableInfo{DisableTime: info.DisableTime, DisableReason: info.DisableReason},
		LoginID:     loginID, Kind: "service", Service: service, Level: level,
	}
	if err := m.saveDisableMarker(ctx, m.getDisableServiceKey(loginID, service), marker, duration); err != nil {
		return err
	}

	// Release the account lock before dispatching lifecycle events. 触发生命周期事件前释放账号锁。
	unlock()
	unlock = func() {}

	// Trigger service disable event 触发服务封禁事件。
	m.triggerEvent(listener.EventDisableService, loginID, "", "", "", map[string]any{
		listener.ExtraKeyService: service,
		listener.ExtraKeyLevel:   level,
		"reason":                 info.DisableReason,
		"duration":               duration.Seconds(),
	})

	return nil
}

// UntieService removes the disable status of a specific service for an account. UntieService 解封账号的指定服务。
func (m *Manager) UntieService(ctx context.Context, loginID, service string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize service name 规范化服务名称。
	service = strings.TrimSpace(service)

	// Validate service name 校验服务名称。
	if service == "" {
		return derror.ErrInvalidParam
	}

	// Serialize service untie writes with login and disable operations. 与登录及封禁操作串行化服务解封写入。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Resolve only markers whose embedded service matches the requested identity. 仅解析内嵌服务与请求身份一致的封禁标记。
	record, err := m.loadServiceDisableRecord(ctx, loginID, service)
	if err != nil {
		return err
	}
	changed, err := m.deleteDisableRecord(ctx, record)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}

	// Release the account lock before dispatching lifecycle events. 触发生命周期事件前释放账号锁。
	unlock()
	unlock = func() {}

	// Trigger service untie event 触发服务解封事件。
	m.triggerEvent(listener.EventUntieService, loginID, "", "", "", map[string]any{
		listener.ExtraKeyService: service,
	})

	return nil
}

// IsDisableService checks if a specific service is disabled for an account. IsDisableService 检查账号的指定服务是否被封禁。
func (m *Manager) IsDisableService(ctx context.Context, loginID, service string) bool {
	return m.IsDisableServiceLevel(ctx, loginID, service, 0)
}

// IsDisableServiceLevel checks if a specific service is disabled at or above the given level. IsDisableServiceLevel 检查账号的指定服务是否达到指定封禁等级。
func (m *Manager) IsDisableServiceLevel(ctx context.Context, loginID, service string, level int) bool {
	if m.IsClosed() || loginID == "" || level < 0 {
		return false
	}
	service = strings.TrimSpace(service)
	if service == "" {
		return false
	}

	record, err := m.loadServiceDisableRecord(ctx, loginID, service)
	return err == nil && record != nil && record.marker.Level >= level
}

// CheckDisableService checks if any of the specified services are disabled, returns error if disabled. CheckDisableService 校验账号的指定服务是否被封禁，被封禁则返回 error。
func (m *Manager) CheckDisableService(ctx context.Context, loginID string, services ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Read each normalized service once and preserve the first rejection or storage error. 每个规范化服务只读取一次，保持首个拒绝或存储错误的顺序。
	var seen map[string]struct{}
	if len(services) > 1 {
		seen = make(map[string]struct{})
	}
	for _, service := range services {
		service = strings.TrimSpace(service)
		if service == "" {
			return derror.ErrInvalidParam
		}
		if seen != nil {
			if _, ok := seen[service]; ok {
				continue
			}
			seen[service] = struct{}{}
		}

		record, err := m.loadServiceDisableRecord(ctx, loginID, service)
		if err != nil {
			return err
		}
		if record != nil {
			return fmt.Errorf("%w: service=%s", derror.ErrServiceDisabled, service)
		}
	}

	return nil
}

// CheckDisableServiceLevel checks if a service is disabled at or above the given level, returns error if so. CheckDisableServiceLevel 校验账号的指定服务是否达到指定封禁等级，达到则返回 error。
func (m *Manager) CheckDisableServiceLevel(ctx context.Context, loginID, service string, level int) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize service name 规范化服务名称。
	service = strings.TrimSpace(service)

	// Validate service name 校验服务名称。
	if service == "" {
		return derror.ErrInvalidParam
	}

	// Validate service level 校验服务封禁等级。
	if level < 0 {
		return derror.ErrInvalidParam
	}

	record, err := m.loadServiceDisableRecord(ctx, loginID, service)
	if err != nil {
		return err
	}
	if record != nil && record.marker.Level >= level {
		return fmt.Errorf("%w: service=%s, level=%d", derror.ErrServiceDisabled, service, level)
	}
	return nil
}

// GetDisableServiceInfo retrieves the disable info for a specific service. GetDisableServiceInfo 获取账号指定服务的封禁信息。
func (m *Manager) GetDisableServiceInfo(ctx context.Context, loginID, service string) (*ServiceDisableInfo, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Normalize service name 规范化服务名称。
	service = strings.TrimSpace(service)

	// Validate service name 校验服务名称。
	if service == "" {
		return nil, derror.ErrInvalidParam
	}

	// Load identity-matched service disable data. 加载身份匹配的服务封禁数据。
	record, err := m.loadServiceDisableRecord(ctx, loginID, service)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, derror.ErrServiceNotDisabled
	}
	marker := record.marker
	info := ServiceDisableInfo{Service: marker.Service, Level: marker.Level, DisableTime: marker.DisableTime, DisableReason: marker.DisableReason}
	return &info, nil
}

// loadDisableMarker decodes one marker and reports whether it exists. loadDisableMarker 解码单个封禁标记并报告其是否存在。
func (m *Manager) loadDisableMarker(ctx context.Context, key string, info *disableMarker) (bool, error) {
	data, err := m.storage.Get(ctx, key)
	if err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if data == nil {
		return false, nil
	}

	bytesData, err := utils.ToBytes(data)
	if err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrTypeConvert, err)
	}

	// Decode through a pointer so encoded null cannot become an empty restriction. 通过指针解码，避免编码空值变成空封禁记录。
	var marker *disableMarker
	if err = m.serializer.Decode(bytesData, &marker); err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
	}
	if marker == nil {
		return false, fmt.Errorf("%w: null disable marker", derror.ErrSerializeFailed)
	}
	*info = *marker
	return true, nil
}

// GetDisableServiceTTL retrieves the remaining disable time for a specific service in seconds. GetDisableServiceTTL 获取账号指定服务的剩余封禁时间（秒）。
func (m *Manager) GetDisableServiceTTL(ctx context.Context, loginID, service string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return 0, derror.ErrIDIsEmpty
	}

	// Normalize service name 规范化服务名称。
	service = strings.TrimSpace(service)

	// Validate service name 校验服务名称。
	if service == "" {
		return 0, derror.ErrInvalidParam
	}

	// Resolve a metadata-matched record before reading its TTL. 读取 TTL 前先确定字段匹配的记录。
	record, err := m.loadServiceDisableRecord(ctx, loginID, service)
	if err != nil {
		return 0, err
	}
	if record == nil {
		return -2, nil
	}
	return m.getDisableTTL(ctx, record.key)
}

// getDisableTTL loads and normalizes a disable marker TTL. getDisableTTL 加载并归一化封禁标记的剩余时间。
func (m *Manager) getDisableTTL(ctx context.Context, key string) (int64, error) {
	ttl, err := m.storage.TTL(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return normalizeTTLSeconds(ttl), nil
}

// DisableDevice disables a device type for an account. DisableDevice 封禁账号的指定设备类型。
func (m *Manager) DisableDevice(ctx context.Context, loginID, device string, duration time.Duration, reason ...string) error {
	return m.disableDeviceScope(ctx, loginID, device, "", false, duration, reason)
}

// DisableDeviceAndDeviceID disables a concrete device for an account. DisableDeviceAndDeviceID 封禁账号的具体设备。
func (m *Manager) DisableDeviceAndDeviceID(ctx context.Context, loginID, device, deviceID string, duration time.Duration, reason ...string) error {
	return m.disableDeviceScope(ctx, loginID, device, deviceID, true, duration, reason)
}

// disableDeviceScope preserves explicit device-ID validation before selecting a scope. disableDeviceScope 在选择范围前校验显式传入的设备 ID。
func (m *Manager) disableDeviceScope(ctx context.Context, loginID, device, deviceID string, concrete bool, duration time.Duration, reason []string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate device fields 校验设备字段。
	if device == "" || concrete && deviceID == "" {
		return derror.ErrInvalidParam
	}

	// Validate disable duration 校验封禁时长。
	if duration < 0 {
		return derror.ErrInvalidParam
	}

	// Serialize device changes with login for this account. 与同账号登录串行处理设备变更。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	marker := disableMarker{
		LoginID: loginID, Kind: "device", Device: device, DeviceID: deviceID,
		DisableInfo: DisableInfo{DisableTime: time.Now().Unix()},
	}
	if len(reason) > 0 {
		marker.DisableReason = reason[0]
	}
	var key string
	if concrete {
		key = m.getDisableDeviceAndDeviceIDKey(loginID, device, deviceID)
	} else {
		key = m.getDisableDeviceKey(loginID, device)
	}
	if err := m.saveDisableMarker(ctx, key, marker, duration); err != nil {
		return err
	}

	unlock()
	unlock = func() {}
	m.triggerEvent(listener.EventDisableDevice, loginID, device, deviceID, "", map[string]any{
		"reason":   marker.DisableReason,
		"duration": duration.Seconds(),
	})
	return nil
}

// UntieDevice removes device type disable state. UntieDevice 解除设备类型封禁状态。
func (m *Manager) UntieDevice(ctx context.Context, loginID, device string) error {
	return m.untieDeviceScope(ctx, loginID, device, "", false)
}

// UntieDeviceAndDeviceID removes concrete device disable state. UntieDeviceAndDeviceID 解除具体设备封禁状态。
func (m *Manager) UntieDeviceAndDeviceID(ctx context.Context, loginID, device, deviceID string) error {
	return m.untieDeviceScope(ctx, loginID, device, deviceID, true)
}

// untieDeviceScope preserves explicit device-ID validation before selecting a scope. untieDeviceScope 在选择范围前校验显式传入的设备 ID。
func (m *Manager) untieDeviceScope(ctx context.Context, loginID, device, deviceID string, concrete bool) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate device fields 校验设备字段。
	if device == "" || concrete && deviceID == "" {
		return derror.ErrInvalidParam
	}

	// Serialize device changes with login for this account. 与同账号登录串行处理设备变更。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Resolve only markers whose embedded device identity matches the request. 仅解析内嵌设备身份与请求一致的封禁标记。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, deviceID)
	if err != nil {
		return err
	}
	changed, err := m.deleteDisableRecord(ctx, record)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}

	// Release the account lock before dispatching lifecycle events. 触发生命周期事件前释放账号锁。
	unlock()
	unlock = func() {}

	// Trigger device untie event 触发设备解封事件。
	m.triggerEvent(listener.EventUntieDevice, loginID, device, deviceID, "", nil)

	return nil
}

// IsDisableDevice checks device type disable state. IsDisableDevice 检查设备类型封禁状态。
func (m *Manager) IsDisableDevice(ctx context.Context, loginID, device string) bool {
	return errors.Is(m.CheckDisableDevice(ctx, loginID, device), derror.ErrDeviceDisabled)
}

// IsDisableDeviceAndDeviceID checks concrete device disable state. IsDisableDeviceAndDeviceID 检查具体设备封禁状态。
func (m *Manager) IsDisableDeviceAndDeviceID(ctx context.Context, loginID, device, deviceID string) bool {
	if m.IsClosed() {
		return false
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate required parameters 校验必要参数。
	if loginID == "" || device == "" || deviceID == "" {
		return false
	}

	// Either independently confirmed restriction is sufficient for the boolean query. 布尔查询只需确认任一层级已封禁。
	if record, err := m.loadDeviceDisableRecord(ctx, loginID, device, ""); err == nil && record != nil {
		return true
	}
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, deviceID)
	return err == nil && record != nil
}

// CheckDisableDevice validates device type disable state. CheckDisableDevice 校验设备类型封禁状态。
func (m *Manager) CheckDisableDevice(ctx context.Context, loginID, device string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize device type 规范化设备类型。
	device = strings.TrimSpace(device)

	// Validate device type 校验设备类型。
	if device == "" {
		return derror.ErrInvalidParam
	}

	return m.checkDeviceDisableState(ctx, loginID, device, "")
}

// CheckDisableDeviceAndDeviceID validates concrete device disable state. CheckDisableDeviceAndDeviceID 校验具体设备封禁状态。
func (m *Manager) CheckDisableDeviceAndDeviceID(ctx context.Context, loginID, device, deviceID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return derror.ErrInvalidParam
	}

	return m.checkDeviceDisableState(ctx, loginID, device, deviceID)
}

// GetDisableDeviceInfo returns device type disable information. GetDisableDeviceInfo 获取设备类型封禁信息。
func (m *Manager) GetDisableDeviceInfo(ctx context.Context, loginID, device string) (*DeviceDisableInfo, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Normalize device type 规范化设备类型。
	device = strings.TrimSpace(device)

	// Validate device type 校验设备类型。
	if device == "" {
		return nil, derror.ErrInvalidParam
	}

	// Load identity-matched device disable info 加载身份匹配的设备封禁信息。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, "")
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, derror.ErrDeviceNotDisabled
	}
	marker := record.marker
	info := DeviceDisableInfo{Device: marker.Device, DeviceID: marker.DeviceID, DisableTime: marker.DisableTime, DisableReason: marker.DisableReason}
	return &info, nil
}

// GetDisableDeviceAndDeviceIDInfo returns concrete device disable information. GetDisableDeviceAndDeviceIDInfo 获取具体设备封禁信息。
func (m *Manager) GetDisableDeviceAndDeviceIDInfo(ctx context.Context, loginID, device, deviceID string) (*DeviceDisableInfo, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return nil, derror.ErrInvalidParam
	}

	// Load identity-matched concrete device disable info 加载身份匹配的具体设备封禁信息。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, deviceID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, derror.ErrDeviceNotDisabled
	}
	marker := record.marker
	info := DeviceDisableInfo{Device: marker.Device, DeviceID: marker.DeviceID, DisableTime: marker.DisableTime, DisableReason: marker.DisableReason}
	return &info, nil
}

// GetDisableDeviceTTL returns device type disable TTL in seconds. GetDisableDeviceTTL 获取设备类型封禁剩余秒数。
func (m *Manager) GetDisableDeviceTTL(ctx context.Context, loginID, device string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return 0, derror.ErrIDIsEmpty
	}

	// Normalize device type 规范化设备类型。
	device = strings.TrimSpace(device)

	// Validate device type 校验设备类型。
	if device == "" {
		return 0, derror.ErrInvalidParam
	}

	// Resolve a metadata-matched record before reading its TTL. 读取 TTL 前先确定字段匹配的记录。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, "")
	if err != nil {
		return 0, err
	}
	if record == nil {
		return -2, nil
	}
	return m.getDisableTTL(ctx, record.key)
}

// GetDisableDeviceAndDeviceIDTTL returns concrete device disable TTL in seconds. GetDisableDeviceAndDeviceIDTTL 获取具体设备封禁剩余秒数。
func (m *Manager) GetDisableDeviceAndDeviceIDTTL(ctx context.Context, loginID, device, deviceID string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return 0, derror.ErrIDIsEmpty
	}

	// Normalize device fields 规范化设备字段。
	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return 0, derror.ErrInvalidParam
	}

	// Resolve a metadata-matched record before reading its TTL. 读取 TTL 前先确定字段匹配的记录。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, deviceID)
	if err != nil {
		return 0, err
	}
	if record == nil {
		return -2, nil
	}
	return m.getDisableTTL(ctx, record.key)
}

// CheckDisable validates account disable state. CheckDisable 校验账号封禁状态。
func (m *Manager) CheckDisable(ctx context.Context, loginID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	return m.checkAccountDisableState(ctx, loginID)
}

// checkAccountDisableState also serves accepted maintenance during shutdown. checkAccountDisableState 同时供关闭期间已接收的维护任务检查账号封禁。
func (m *Manager) checkAccountDisableState(ctx context.Context, loginID string) error {
	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	record, err := m.loadAccountDisableRecord(ctx, loginID)
	if err != nil {
		return err
	}
	if record != nil {
		return derror.ErrAccountDisabled
	}
	return nil
}

// checkDeviceDisableState checks normalized device fields for public calls and accepted maintenance. checkDeviceDisableState 为公开调用和已接收的维护任务检查规范化后的设备字段。
func (m *Manager) checkDeviceDisableState(ctx context.Context, loginID, device, deviceID string) error {
	// Device-type bans take precedence over concrete-device bans. 设备类型封禁优先于具体设备封禁。
	record, err := m.loadDeviceDisableRecord(ctx, loginID, device, "")
	if err != nil {
		return err
	}
	if record != nil {
		return derror.ErrDeviceDisabled
	}
	if deviceID == "" {
		return nil
	}

	record, err = m.loadDeviceDisableRecord(ctx, loginID, device, deviceID)
	if err != nil {
		return err
	}
	if record != nil {
		return derror.ErrDeviceDisabled
	}
	return nil
}

// checkLoginDisableState checks account and device disable states. checkLoginDisableState 检查账号和设备封禁状态。
func (m *Manager) checkLoginDisableState(ctx context.Context, loginID, device, deviceID string) error {
	// Use error-aware lookups so storage failures cannot become an implicit allow. 使用可返回错误的查询，避免存储故障被误判为允许访问。
	if err := m.checkAccountDisableState(ctx, loginID); err != nil {
		return err
	}

	device = strings.TrimSpace(device)
	deviceID = strings.TrimSpace(deviceID)
	if device == "" {
		return nil
	}
	return m.checkDeviceDisableState(ctx, loginID, device, deviceID)
}
