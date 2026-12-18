package engine

// getLegacyDisableKey constructs a legacy key for isolation tests only. 仅为隔离用例构造旧键。
func (m *Manager) getLegacyDisableKey(loginID string) string {
	return m.storageNamespace() + DisableKeyPrefix + loginID
}

// getLegacyDisableServiceKey constructs a legacy key for isolation tests only. 仅为隔离用例构造旧键。
func (m *Manager) getLegacyDisableServiceKey(loginID, service string) string {
	return m.storageNamespace() + DisableServiceKeyPrefix + loginID + ":" + service
}

// getLegacyDisableDeviceKey constructs a legacy key for isolation tests only. 仅为隔离用例构造旧键。
func (m *Manager) getLegacyDisableDeviceKey(loginID, device string) string {
	return m.storageNamespace() + DisableDeviceKeyPrefix + loginID + ":" + device
}

// getLegacyDisableDeviceAndDeviceIDKey constructs a legacy key for isolation tests only. 仅为隔离用例构造旧键。
func (m *Manager) getLegacyDisableDeviceAndDeviceIDKey(loginID, device, deviceID string) string {
	return m.storageNamespace() + DisableDeviceIDKeyPrefix + loginID + ":" + device + ":" + deviceID
}
