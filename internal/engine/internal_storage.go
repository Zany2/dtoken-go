// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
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

// existingStoredTTL accepts only permanent or positive lifetimes so a zero TTL cannot become permanent on write. existingStoredTTL 仅接受永久或正有效期，避免零 TTL 在写回时变成永久。
func (m *Manager) existingStoredTTL(ctx context.Context, key string) (time.Duration, error) {
	ttl, err := m.storage.TTL(ctx, key)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if ttl != adapter.TTLNoExpire && ttl <= 0 {
		return 0, derror.ErrKeyNotFound
	}
	return ttl, nil
}

// renewSessionTTL extends an existing Session without loading or serializing its value. renewSessionTTL 延长已有 Session 的有效期，不加载或序列化其值。
func (m *Manager) renewSessionTTL(ctx context.Context, key string, expiration time.Duration) error {
	ttl, err := m.existingStoredTTL(ctx, key)
	if err != nil {
		return err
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
	return m.setStoredLifetime(ctx, key, expiration)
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
	ttl, err := m.existingStoredTTL(ctx, key)
	if err != nil {
		return err
	}
	if ttl == adapter.TTLNoExpire {
		ttl = 0
	}
	if err = m.storage.Set(ctx, key, value, ttl); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// saveToStorageIfAbsent encodes the value and inserts it only if the key is absent. saveToStorageIfAbsent 编码数据后仅在键缺失时写入。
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

	saved, err := m.setStoredValueIfAbsent(ctx, key, bytesData, expiration)
	if err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return saved, nil
}

// storedKeyAbsent distinguishes a missing key from a failed lookup without loading its value. storedKeyAbsent 不读取键值即可区分键缺失和查询失败。
func (m *Manager) storedKeyAbsent(ctx context.Context, key string) (bool, error) {
	ttl, err := m.storage.TTL(ctx, key)
	return err == nil && ttl == adapter.TTLNotFound, err
}

// setStoredValueIfAbsent inserts an encoded value atomically when supported and otherwise uses a non-atomic check and write. setStoredValueIfAbsent 优先原子写入已编码的值，普通存储回退为非原子的检查和写入。
func (m *Manager) setStoredValueIfAbsent(ctx context.Context, key string, value any, expiration time.Duration) (bool, error) {
	if storage, ok := m.storage.(adapter.AtomicStorage); ok {
		return storage.SetIfAbsent(ctx, key, value, expiration)
	}
	absent, err := m.storedKeyAbsent(ctx, key)
	if err != nil || !absent {
		return false, err
	}
	err = m.storage.Set(ctx, key, value, expiration)
	return err == nil, err
}

// searchValues returns a sorted page of distinct values matching a literal prefix and keyword. searchValues 按字面前缀和关键词筛选业务值，去重排序后分页。
func (m *Manager) searchValues(ctx context.Context, prefix, keyword string, start, size int) ([]string, error) {
	// Reject negative sizes other than the documented all-results sentinel. 拒绝除全量查询哨兵值以外的负数分页大小。
	if size < -1 {
		return nil, derror.ErrInvalidParam
	}

	// Require scanner storage capability 要求存储支持扫描能力。
	scanner, ok := m.storage.(adapter.ScannerStorage)
	if !ok {
		return nil, fmt.Errorf("%w: storage scanner capability is required", derror.ErrStorageUnavailable)
	}

	// A zero-size page needs no scan after the capability check. 确认扫描能力后，空页无需读取存储。
	if size == 0 {
		return []string{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", derror.ErrStorageUnavailable, err)
	}

	// Escape both literals before passing them to a glob scanner. 传给模式扫描器前转义前缀和关键词。
	pattern := escapeSearchKeyword(prefix)
	if keyword == "" {
		pattern += "*"
	} else {
		pattern += "*" + escapeSearchKeyword(keyword) + "*"
	}
	keys, err := scanner.Keys(ctx, pattern)
	if err == nil {
		// A custom scanner may return a partial batch after cancellation. 自定义扫描器可能在取消后返回部分结果。
		err = ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", derror.ErrStorageUnavailable, err)
	}

	start = max(0, start)
	if start >= len(keys) {
		return []string{}, nil
	}

	// Keep the scanner's slice intact and exclude unrelated keys before counting page positions. 保留扫描器原切片，在计算分页位置之前排除不匹配的键。
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := strings.CutPrefix(key, prefix); ok && value != "" && strings.Contains(value, keyword) {
			values = append(values, value)
		}
	}
	slices.Sort(values)
	values = slices.Compact(values)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", derror.ErrStorageUnavailable, err)
	}
	if start >= len(values) {
		return []string{}, nil
	}

	// Bound the page without adding untrusted integers or retaining the entire scan for a small page. 避免分页参数相加溢出或小页长期持有完整扫描结果。
	page := values[start:]
	if size >= 0 && size < len(page) {
		page = page[:size]
	}
	if len(page) < cap(values) {
		return slices.Clone(page), nil
	}
	return page, nil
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
