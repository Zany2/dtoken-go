// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// getExpiration calculates token expiration duration from configuration. getExpiration 从配置中计算 Token 过期时长。
func (m *Manager) getExpiration() time.Duration {
	// Use configured timeout when limited 配置有限超时时使用配置值。
	if m.config.Timeout > 0 {
		return secondsToDuration(m.config.Timeout)
	}

	// Return no expiration 返回不过期。
	return 0
}

// timeoutToSeconds converts duration to storage seconds timeoutToSeconds 将时长转换为存储层秒。
func (m *Manager) timeoutToSeconds(timeout time.Duration) int64 {
	// Map non-positive duration to no limit 非正时长映射为无限制。
	if timeout <= 0 {
		return config.NoLimit
	}

	// Convert duration to whole seconds 转换为整秒。
	seconds := int64(timeout / time.Second)

	// Round up partial second 不足一秒向上取整。
	if timeout%time.Second != 0 {
		seconds++
	}

	// Ensure positive second 保证至少一秒。
	if seconds <= 0 {
		return 1
	}
	return seconds
}

// resolveTokenExpiration resolves token expiration from token info resolveTokenExpiration 根据 token info 解析实际过期时长
func (m *Manager) resolveTokenExpiration(tokenInfo *TokenInfo) time.Duration {
	// Prefer token-specific timeout 优先使用 Token 自身超时。
	if tokenInfo != nil {
		switch {
		case tokenInfo.Timeout == config.NoLimit:
			return 0
		case tokenInfo.Timeout > 0:
			return secondsToDuration(tokenInfo.Timeout)
		}
	}

	// Fallback to global expiration 回退到全局过期时间。
	return m.getExpiration()
}

// secondsToDuration saturates positive seconds instead of overflowing into an unlimited duration. secondsToDuration 对超出上界的正秒数取最大时长，避免溢出为无限有效期。
func secondsToDuration(seconds int64) time.Duration {
	if seconds == config.NoLimit {
		return -1
	}
	if seconds <= 0 {
		return 0
	}
	if seconds > math.MaxInt64/int64(time.Second) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(seconds) * time.Second
}

// saveSessionWithMinTTL saves session while keeping the longer existing TTL saveSessionWithMinTTL 保存 session，并保留更长的现有 TTL
func (m *Manager) saveSessionWithMinTTL(
	ctx context.Context,
	key string,
	value any,
	expiration time.Duration,
) error {
	// Start with requested expiration 先使用请求的过期时间。
	finalExpiration := expiration

	// Preserve longer existing TTL 保留更长的已有 TTL。
	if expiration > 0 {
		currentTTL, err := m.storage.TTL(ctx, key)
		if err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		switch {
		case currentTTL == adapter.TTLNoExpire:
			finalExpiration = 0
		case currentTTL > expiration:
			finalExpiration = currentTTL
		}
	}

	// Persist session 保存会话。
	return m.saveToStorage(ctx, key, value, finalExpiration)
}

// renewSessionTTL extends an existing Session without loading or serializing its value. renewSessionTTL 延长已有 Session 的有效期，不加载或序列化其值。
func (m *Manager) renewSessionTTL(ctx context.Context, key string, expiration time.Duration) error {
	ttl, err := m.storage.TTL(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return m.extendStoredTTL(ctx, key, ttl, expiration)
}

// extendStoredTTL preserves longer or unlimited lifetimes and never creates missing data. extendStoredTTL 保留更长或无限有效期，不创建缺失数据。
func (m *Manager) extendStoredTTL(ctx context.Context, key string, currentTTL, expiration time.Duration) error {
	if currentTTL != adapter.TTLNoExpire && currentTTL <= 0 {
		return derror.ErrKeyNotFound
	}
	if currentTTL == adapter.TTLNoExpire || expiration > 0 && currentTTL >= expiration {
		return nil
	}
	if expiration <= 0 {
		return m.persistStoredKey(ctx, key)
	}
	return m.expireIfLimited(ctx, key, expiration)
}

// setStoredLifetime applies a finite TTL or removes expiration without replacing the value. setStoredLifetime 设置有限 TTL 或移除过期时间，不替换原值。
func (m *Manager) setStoredLifetime(ctx context.Context, key string, expiration time.Duration) error {
	if expiration > 0 {
		return m.expireIfLimited(ctx, key, expiration)
	}
	return m.persistStoredKey(ctx, key)
}

// persistStoredKey prefers native persistence; ordinary storage retains raw bytes with a non-atomic read/write fallback. persistStoredKey 优先使用原生永久化，普通存储通过非原子的读取写回保留原始值。
func (m *Manager) persistStoredKey(ctx context.Context, key string) error {
	if storage, ok := m.storage.(adapter.PersistentStorage); ok {
		if err := storage.Persist(ctx, key); err != nil {
			return fmt.Errorf("%w: %w", derror.ErrStorageUnavailable, err)
		}
		return nil
	}
	value, err := m.storage.Get(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if value == nil {
		return derror.ErrKeyNotFound
	}
	if err = m.storage.Set(ctx, key, value, 0); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// getDeviceAndDeviceID extracts independent device and device ID filters. getDeviceAndDeviceID 提取相互独立的设备类型和设备 ID 过滤维度。
func (m *Manager) getDeviceAndDeviceID(deviceAndDeviceID ...string) (string, string) {
	// Initialize empty device fields 初始化空设备字段。
	device := ""
	deviceID := ""

	// Read device type 读取设备类型。
	if len(deviceAndDeviceID) > 0 {
		device = strings.TrimSpace(deviceAndDeviceID[0])
	}

	// Read device ID 读取设备 ID。
	if len(deviceAndDeviceID) > 1 {
		deviceID = strings.TrimSpace(deviceAndDeviceID[1])
	}

	// Return normalized device fields 返回规范化设备字段。
	return device, deviceID
}

// saveToStorage saves with an explicit expiration or updates an existing key while preserving its TTL. saveToStorage 使用显式有效期保存数据，未指定时仅更新已有键并保留其 TTL。
func (m *Manager) saveToStorage(
	ctx context.Context,
	key string,
	value any,
	expiration ...time.Duration,
) error {
	// Serialize to bytes 序列化为字节
	bytesData, err := m.serializer.Encode(value)
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
	}

	if len(expiration) == 0 {
		return m.updateStoredValue(ctx, key, bytesData)
	}
	if err = m.storage.Set(ctx, key, bytesData, expiration[0]); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// updateStoredValue changes an existing value while retaining TTL; ordinary storage has a non-atomic fallback. updateStoredValue 更新已有值并保留 TTL，普通存储使用非原子回退。
func (m *Manager) updateStoredValue(ctx context.Context, key string, value any) error {
	if storage, ok := m.storage.(adapter.UpdateStorage); ok {
		if err := storage.Update(ctx, key, value); err != nil {
			if errors.Is(err, derror.ErrKeyNotFound) {
				return derror.ErrKeyNotFound
			}
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return nil
	}
	ttl, err := m.storage.TTL(ctx, key)
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if ttl == adapter.TTLNoExpire {
		ttl = 0
	} else if ttl <= 0 {
		return derror.ErrKeyNotFound
	}
	if err = m.storage.Set(ctx, key, value, ttl); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// saveToStorageIfAbsent serializes and saves data only when key is absent. saveToStorageIfAbsent 仅当键不存在时序列化并保存数据。
func (m *Manager) saveToStorageIfAbsent(
	ctx context.Context,
	key string,
	value any,
	expiration time.Duration,
) (bool, error) {
	// Serialize to bytes 序列化为字节。
	bytesData, err := m.serializer.Encode(value)
	if err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
	}

	if atomicStorage, ok := m.storage.(adapter.AtomicStorage); ok {
		ok, err := atomicStorage.SetIfAbsent(ctx, key, bytesData, expiration)
		if err != nil {
			return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return ok, nil
	}
	if m.storage.Exists(ctx, key) {
		return false, nil
	}
	if err = m.storage.Set(ctx, key, bytesData, expiration); err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	return true, nil
}

// searchKeys searches storage keys by pattern with pagination. searchKeys 根据模式搜索存储键并分页。
func (m *Manager) searchKeys(ctx context.Context, pattern string, start, size int) ([]string, error) {
	// Reject negative sizes other than the documented all-results sentinel. 拒绝除全量查询哨兵值以外的负数分页大小。
	if size < -1 {
		return nil, derror.ErrInvalidParam
	}

	// Require scanner storage capability 要求存储支持扫描能力。
	scanner, ok := m.storage.(adapter.ScannerStorage)
	if !ok {
		return nil, fmt.Errorf("%w: storage scanner capability is required", derror.ErrStorageUnavailable)
	}

	// Load matched keys 加载匹配键。
	keys, err := scanner.Keys(ctx, pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	// Stabilize pagination across unordered storage scanners. 对无序存储扫描结果排序以稳定分页。
	sort.Strings(keys)

	// Normalize pagination start 规范化分页起点。
	total := len(keys)
	if start < 0 {
		start = 0
	}

	// Return empty when start exceeds total 起点超过总数时返回空列表。
	if start >= total {
		return []string{}, nil
	}

	// Calculate the page end, returning all remaining items when size is -1. 计算分页终点，size 为 -1 时返回全部剩余数据。
	end := total
	if size >= 0 {
		if size >= total-start {
			end = total
		} else {
			end = start + size
		}
	}

	// Return key page 返回键分页。
	return keys[start:end], nil
}

// searchValues searches keys and strips storage prefix. searchValues 搜索存储键并裁剪为业务值。
func (m *Manager) searchValues(ctx context.Context, pattern, prefix string, start, size int) ([]string, error) {
	// Search storage keys 搜索存储键。
	keys, err := m.searchKeys(ctx, pattern, start, size)
	if err != nil {
		return nil, err
	}

	// Strip prefix from keys 从键中裁剪前缀。
	values := make([]string, len(keys))
	for i, key := range keys {
		values[i] = strings.TrimPrefix(key, prefix)
	}

	// Return business values 返回业务值。
	return values, nil
}

// expireIfLimited renews a key only when duration is limited expireIfLimited 仅在有限过期时间下续期存储键
func (m *Manager) expireIfLimited(ctx context.Context, key string, expiration time.Duration) error {
	// Skip unlimited expiration 跳过无限有效期。
	if expiration <= 0 {
		return nil
	}

	// Renew key expiration 续期键过期时间。
	if err := m.storage.Expire(ctx, key, expiration); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// expireTokenIfLimited renews token key when expiration is limited. expireTokenIfLimited 在存在过期时间时续期 Token 键。
func (m *Manager) expireTokenIfLimited(ctx context.Context, tokenValue string, expiration time.Duration) error {
	// Skip unlimited expiration 跳过无限有效期。
	if expiration <= 0 {
		return nil
	}

	// Build token key 构建 Token 键。
	key := m.getTokenKey(tokenValue)

	// A token that expired after validation was not successfully renewed. 校验后已过期的 Token 不能被视为续期成功。
	if err := m.storage.Expire(ctx, key, expiration); err != nil {
		if errors.Is(err, derror.ErrKeyNotFound) {
			return derror.ErrInvalidToken
		}
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}
