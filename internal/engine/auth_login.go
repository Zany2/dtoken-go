// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"strings"
	"time"
)

// Login authenticates a user and returns a token, accepting optional device type followed by device ID. Login 执行用户登录并返回 Token，可依次提供设备类型和设备 ID。
func (m *Manager) Login(ctx context.Context, loginID string, deviceAndDeviceID ...string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	// Preserve empty-account error precedence before validating device arguments. 校验设备参数前保留空账号错误的优先级。
	if loginID == "" {
		return "", derror.ErrIDIsEmpty
	}
	if len(deviceAndDeviceID) > 2 {
		return "", derror.ErrInvalidParam
	}

	// Delegate to default timeout login 委托默认过期时间登录。
	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)

	return m.LoginWithOptions(ctx, LoginOptions{
		LoginID:  loginID,
		Device:   device,
		DeviceID: deviceID,
	})
}

// LoginWithTimeout logs in with a custom token timeout, using global settings for non-positive values and accepting optional device type followed by device ID. LoginWithTimeout 使用指定有效期登录并返回 Token，非正有效期沿用全局配置，可依次提供设备类型和设备 ID。
func (m *Manager) LoginWithTimeout(ctx context.Context, loginID string, timeout time.Duration, deviceAndDeviceID ...string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	// Preserve empty-account error precedence before validating device arguments. 校验设备参数前保留空账号错误的优先级。
	if loginID == "" {
		return "", derror.ErrIDIsEmpty
	}
	if len(deviceAndDeviceID) > 2 {
		return "", derror.ErrInvalidParam
	}

	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)

	return m.LoginWithOptions(ctx, LoginOptions{
		LoginID:  loginID,
		Device:   device,
		DeviceID: deviceID,
		Timeout:  timeout,
	})
}

// LoginWithOptions performs user login with per-call options. LoginWithOptions 使用单次登录选项执行登录。
func (m *Manager) LoginWithOptions(ctx context.Context, opts LoginOptions) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	return m.loginWithOptionsInternal(ctx, opts, loginInternalOptions{})
}

// loginWithOptionsInternal performs login with internal control flags. loginWithOptionsInternal 使用内部控制参数执行登录。
func (m *Manager) loginWithOptionsInternal(ctx context.Context, opts LoginOptions, internal loginInternalOptions) (_ string, resultErr error) {
	// Validate login ID 校验登录 ID。
	if opts.LoginID == "" {
		return "", derror.ErrIDIsEmpty
	}

	// Reject unused overrides before allocating tokens or retiring existing logins. 分配 Token 或下线已有登录前拒绝未启用的覆盖配置。
	if opts.ActiveTimeout != 0 && !m.config.DynamicActiveTimeout {
		return "", fmt.Errorf("%w: ActiveTimeout requires DynamicActiveTimeout", derror.ErrInvalidParam)
	}

	// Validate per-login policy overrides before side effects. 在产生副作用前校验单次登录策略覆盖项。
	if err := validateLoginPolicyOverrides(opts); err != nil {
		return "", err
	}

	// Lock account writes 锁定账号写操作。
	unlock := m.lockLoginWrite(opts.LoginID)
	var concurrencyEvents []terminalLifecycleEvent
	var pendingSession *Session
	resetSession := false

	// Flush completed cleanup on early return; successful new logins include it in their final save. 提前返回时保存已完成的清理；新登录成功时将其合并到最终保存。
	flushCleanup := func() error {
		if pendingSession == nil {
			return nil
		}
		cleaned := pendingSession
		pendingSession = nil
		if resetSession {
			if err := m.storage.Delete(ctx, m.getSessionKey(opts.LoginID)); err != nil {
				return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
			}
			return nil
		}
		return m.saveToStorage(ctx, m.getSessionKey(opts.LoginID), *cleaned)
	}

	// Release lock and publish completed concurrency events on function exit. 函数退出时释放锁并发布已完成的并发终端事件。
	defer func() {
		if err := flushCleanup(); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
		unlock()
		m.triggerTerminalLifecycleEvents(opts.LoginID, concurrencyEvents)
	}()

	// Parse device and token fields 解析设备和token字段。
	device, deviceID, token := strings.TrimSpace(opts.Device), strings.TrimSpace(opts.DeviceID), strings.TrimSpace(opts.Token)
	explicitToken := opts.Token != ""

	// Reject disabled account or device 拒绝已封禁账号或设备。
	if err := m.checkLoginDisableState(ctx, opts.LoginID, device, deviceID); err != nil {
		return "", err
	}

	if explicitToken && token == "" {
		return "", derror.ErrInvalidToken
	}

	// Encode token extensions once before cleanup; retain bytes across later Codec calls. 清理旧登录前只编码一次 Token 扩展，并保留字节供后续 Codec 调用后使用。
	var encodedExtra []byte
	if opts.Extra != nil {
		encoded, err := m.serializer.Encode(opts.Extra)
		if err != nil {
			return "", fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
		}
		encodedExtra = bytes.Clone(encoded)
	}

	// Terminal extensions still belong to the whole Session encoding; validate before retirement. 终端扩展仍随完整 Session 编码，下线旧登录前先校验其可编码性。
	if opts.TerminalExtra != nil {
		if _, err := m.serializer.Encode(opts.TerminalExtra); err != nil {
			return "", fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
		}
	}

	// Load existing session 尝试加载现有 session
	sess, err := m.getSession(ctx, opts.LoginID)
	if errors.Is(err, derror.ErrSessionNotFound) {
		sess = nil
		err = nil
	}
	if err != nil {
		return "", err
	}

	// Try sharing before token generation so a generator failure cannot block a valid shared login. 在生成 Token 前尝试共享，避免生成器故障阻断有效的共享登录。
	var policy loginPolicy
	if sess != nil {
		policy = m.resolveLoginPolicy(opts)

		// Keep per-login token and terminal metadata independent instead of silently ignoring overrides on a shared token. 存在单次 Token 或终端元数据时保持独立登录，避免共享 Token 静默忽略覆盖项。
		canShare := !explicitToken &&
			opts.Timeout == 0 &&
			opts.ActiveTimeout == 0 &&
			opts.Extra == nil &&
			opts.TerminalExtra == nil
		if canShare && policy.isConcurrent && policy.isShare {
			sharedToken, shareErr := m.getTokenAndShare(ctx, sess, device, deviceID)
			if shareErr != nil {
				return "", shareErr
			}
			if sharedToken != "" {
				previousCount := len(sess.TerminalInfos)
				result, limitErr := m.enforceSharedLoginLimit(ctx, sess, sharedToken, policy)
				concurrencyEvents = append(concurrencyEvents, result.terminalEvents...)
				if len(sess.TerminalInfos) != previousCount {
					pendingSession, resetSession = sess, result.destroyedSession
				}
				if limitErr != nil {
					return "", limitErr
				}
				if err := flushCleanup(); err != nil {
					return "", err
				}

				unlock()
				unlock = func() {}
				m.triggerTerminalLifecycleEvents(opts.LoginID, concurrencyEvents)
				concurrencyEvents = nil
				m.triggerSharedLoginEvent(sess, sharedToken)
				return sharedToken, nil
			}
		}
	}

	// Generate and validate the candidate token before concurrency side effects. 并发策略产生副作用前生成并校验候选 Token。
	if token == "" {
		if m.generator == nil {
			return "", derror.ErrInvalidParam
		}
		generatedToken, err := m.generator.Generate(opts.LoginID, device, deviceID)
		if err != nil {
			return "", err
		}
		token = strings.TrimSpace(generatedToken)
		if token == "" {
			return "", derror.ErrInvalidToken
		}
	}

	// Reject candidate collisions before concurrency side effects. 并发策略产生副作用前拒绝候选 Token 冲突。
	if m.storage.Exists(ctx, m.getTokenKey(token)) {
		return "", fmt.Errorf("%w: token already exists", derror.ErrInvalidParam)
	}

	// Track whether concurrency handling removed the whole session. 记录并发处理是否移除了整个会话。
	destroyedSession := false

	// Handle concurrency strategy 处理并发策略
	skipConcurrencyControl := false
	if sess != nil && internal.rotation != nil {
		// Only replacing an attached original lifecycle may bypass ordinary login policy. 只有替换仍挂载的原生命周期时，才能跳过普通登录策略。
		current, readErr := m.getTokenRecord(ctx, internal.rotation.AccessToken)
		if readErr != nil && !isTokenInactiveError(readErr) {
			return "", readErr
		}
		if readErr == nil && refreshMatchesAccessRecord(internal.rotation, current) {
			for _, terminal := range sess.TerminalInfos {
				if terminal.Token == internal.rotation.AccessToken && terminalMatchesTokenRecord(sess.LoginID, terminal, current) {
					skipConcurrencyControl, err = m.checkTerminalTokenAliveWithOptions(ctx, internal.rotation.AccessToken, current, sess, nil, false, &terminal)
					if err != nil {
						return "", err
					}
					break
				}
			}
		}
	}

	if sess != nil && !destroyedSession && !skipConcurrencyControl {
		// Sharing was attempted before candidate generation; do not repeat it after the candidate is validated. 共享已在候选 Token 生成前尝试，候选校验后不再重复执行。
		policy.isShare = false
		previousCount := len(sess.TerminalInfos)
		result, err := m.handleConcurrency(ctx, sess, opts.LoginID, device, deviceID, policy)
		concurrencyEvents = append(concurrencyEvents, result.terminalEvents...)
		if len(sess.TerminalInfos) != previousCount {
			pendingSession, resetSession = sess, result.destroyedSession
		}
		if err != nil {
			return "", err
		}

		// Record session destroy result 记录会话销毁结果。
		destroyedSession = result.destroyedSession
		if result.handled {
			// Return shared token when reused 复用时直接返回共享 Token。
			if result.reuseToken != "" {
				if err := flushCleanup(); err != nil {
					return "", err
				}
				// Release lock before events 触发事件前释放锁。
				unlock()
				unlock = func() {}
				m.triggerTerminalLifecycleEvents(opts.LoginID, concurrencyEvents)
				concurrencyEvents = nil

				// Trigger shared login event 触发共享 Token 登录事件。
				m.triggerSharedLoginEvent(sess, result.reuseToken)

				// Reuse the existing token. 复用已有 Token。
				return result.reuseToken, nil
			}
		}
	}

	// Record create time 记录创建时间
	createTime := time.Now().Unix()

	// Determine whether this login needs a fresh session object. 判断本次登录是否需要创建新的会话对象。
	createdSession := sess == nil || destroyedSession
	if createdSession {
		// Initialize new session 初始化新会话。
		sess = m.strategy.CreateSession(m.config.AuthType, opts.LoginID, createTime)
		if sess == nil {
			return "", fmt.Errorf("%w: session strategy returned nil", derror.ErrInvalidParam)
		}

		// Keep custom session identity aligned with the token and its storage namespace. 保证自定义 Session 身份与 Token 及存储命名空间一致。
		if (sess.AuthType != "" && sess.AuthType != m.config.AuthType) ||
			(sess.LoginID != "" && sess.LoginID != opts.LoginID) {
			return "", fmt.Errorf("%w: session strategy returned a different identity", derror.ErrInvalidParam)
		}
		sess.AuthType = m.config.AuthType
		sess.LoginID = opts.LoginID
	}

	// Reused token text replaces its stale index entry without probing unrelated credentials. 复用 Token 文本时替换其陈旧索引条目，不探测无关凭据。
	if sessionHasTerminalToken(sess, token) {
		sessionRemoveTerminals(sess, func(terminal TerminalInfo) bool { return terminal.Token == token })
	}

	// Increase history terminal count 递增历史终端计数
	sess.HistoryTerminalCount++

	// Append terminal info 添加终端信息
	terminalInfo := TerminalInfo{
		Token:      token,
		LoginID:    opts.LoginID,
		Device:     device,
		DeviceID:   deviceID,
		CreateTime: createTime,
		Extra:      opts.TerminalExtra,
		// Set the historical login order index. 设置历史登录顺序索引。
		Index: sess.HistoryTerminalCount,
	}
	sess.TerminalInfos = append(sess.TerminalInfos, terminalInfo)

	// Calculate expiration duration 计算过期时长
	expiration := m.getExpiration()

	// Override expiration when specified 指定时覆盖过期时间。
	if opts.Timeout > 0 {
		expiration = opts.Timeout
	}

	// A reset starts a fresh lifetime; otherwise preserve a longer existing TTL in the single final save. 重建会话使用新生命周期；其他情况在唯一最终保存中保留更长的已有 TTL。
	if destroyedSession {
		err = m.saveToStorage(ctx, m.getSessionKey(opts.LoginID), *sess, expiration)
	} else {
		err = m.saveSessionWithMinTTL(ctx, m.getSessionKey(opts.LoginID), *sess, expiration)
	}
	if err != nil {
		// Do not include the unissued candidate when flushing completed cleanup. 保存已完成的清理时，不包含尚未签发的候选终端。
		sessionRemoveLatestTerminalByToken(sess, token)
		sess.HistoryTerminalCount--
		return "", err
	}
	pendingSession = nil

	// Build persisted token metadata from normalized login inputs. 根据规范化后的登录输入构建持久化 Token 元数据。
	tokenInfo := TokenInfo{
		AuthType:      m.config.AuthType,
		LoginID:       opts.LoginID,
		Device:        device,
		DeviceID:      deviceID,
		CreateTime:    createTime,
		Timeout:       m.timeoutToSeconds(expiration),
		ActiveTimeout: m.activeTimeoutToSeconds(opts.ActiveTimeout),
		Extra:         opts.Extra,
	}

	// Persist token data after session save. Session 保存后持久化 Token 数据。
	if err = m.persistLoginToken(ctx, token, tokenInfo, expiration, internal.accessID, terminalInfo.Index, encodedExtra); err != nil {
		// Remove the terminal appended by this login when token persistence fails. Token 持久化失败时移除本次登录追加的终端。
		if _, removed := sessionRemoveLatestTerminalByToken(sess, token); removed {
			var rollbackErr error
			if createdSession {
				// Delete a newly created session instead of leaving an empty account session. 新建 Session 回滚时直接删除，避免留下空账号会话。
				rollbackErr = m.storage.Delete(ctx, m.getSessionKey(opts.LoginID))
			} else {
				// Restore the existing session while preserving account-level state. 已有 Session 回滚时保留账号级状态。
				rollbackErr = m.saveToStorage(ctx, m.getSessionKey(opts.LoginID), *sess)
			}
			if rollbackErr != nil {
				return "", fmt.Errorf("%w (session rollback failed: %v)", err, rollbackErr)
			}
		}
		return "", err
	}

	// Release lock before events 触发事件前释放锁。
	unlock()
	unlock = func() {}
	m.triggerTerminalLifecycleEvents(opts.LoginID, concurrencyEvents)
	concurrencyEvents = nil

	if destroyedSession {
		// Trigger session destroy event after lock release 释放账号写锁后触发销毁 Session 事件
		m.triggerEvent(listener.EventDestroySession, opts.LoginID, "", "", "", nil)
	}
	if createdSession {
		// Trigger session create event after successful persistence 持久化成功后触发创建 Session 事件
		m.triggerEvent(listener.EventCreateSession, opts.LoginID, "", "", "", nil)
	}

	// Trigger login event 触发登录事件
	m.triggerEvent(listener.EventLogin, opts.LoginID, device, deviceID, token, nil)

	return token, nil
}

// persistLoginToken saves token data and initializes token metadata. persistLoginToken 保存 Token 数据并初始化 Token 元数据。
func (m *Manager) persistLoginToken(
	ctx context.Context,
	token string,
	tokenInfo TokenInfo,
	expiration time.Duration,
	accessID string,
	terminalIndex int64,
	encodedExtra []byte,
) error {
	// Bind each fresh login independently of token text and second-resolution timestamps. 每次新登录独立绑定，不依赖 Token 文本和秒级时间戳。
	if accessID == "" {
		accessID = rand.Text()
	}
	record := tokenRecord{TokenInfo: tokenInfo, AccessID: accessID, TerminalIndex: terminalIndex}
	saved, err := m.createTokenRecord(ctx, token, &record, expiration, encodedExtra)
	if err != nil {
		return err
	}
	if !saved {
		return fmt.Errorf("%w: token already exists", derror.ErrInvalidParam)
	}

	// Detach an earlier lifecycle's reverse index without revoking its independent refresh credential. 解除旧生命周期的反向索引，不撤销其独立有效的刷新凭据。
	if err = m.storage.Delete(ctx, m.getTokenRefreshKey(token)); err != nil {
		_ = m.deleteTokenRecords(ctx, token)
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	// Invalidate maintenance from an expired earlier lifecycle that reused the same token value. 使复用同一 Token 值的旧生命周期维护任务失效。
	m.cancelLoginMaintenance(token)

	// Initialize token metadata 初始化 token 元数据。
	if m.config.RenewInterval > 0 {
		// Initialize renew marker 初始化续期标记。
		if err = m.setRenewMarker(ctx, token, expiration); err != nil {
			persistErr := fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
			if rollbackErr := m.rollbackPersistedLoginToken(ctx, token); rollbackErr != nil {
				return fmt.Errorf("%w (token rollback failed: %v)", persistErr, rollbackErr)
			}
			return persistErr
		}
	}

	if m.checksActivity() {
		// Initialize active marker 初始化活跃标记。
		if err = m.storage.Set(ctx, m.getActiveKey(token), encodeActiveValue(time.Now().Unix(), tokenInfo.ActiveTimeout), expiration); err != nil {
			persistErr := fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
			if rollbackErr := m.rollbackPersistedLoginToken(ctx, token); rollbackErr != nil {
				return fmt.Errorf("%w (token rollback failed: %v)", persistErr, rollbackErr)
			}
			return persistErr
		}
	}

	return nil
}

// rollbackPersistedLoginToken removes a partially persisted token and metadata. rollbackPersistedLoginToken 删除部分持久化的 Token 及其元数据。
func (m *Manager) rollbackPersistedLoginToken(ctx context.Context, token string) error {
	// Delete the primary token mapping first. 先删除 Token 主映射。
	var rollbackErr error
	if err := m.deleteTokenRecords(ctx, token); err != nil {
		rollbackErr = fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	// Delete renew, active, and refresh-token metadata. 删除续期、活跃及刷新令牌元数据。
	if err := m.cleanTokenMetadata(ctx, []string{token}); err != nil {
		if rollbackErr != nil {
			return errors.Join(rollbackErr, err)
		}
		rollbackErr = err
	}

	return rollbackErr
}

// LoginByToken schedules forced renewal, falling back inline when the pool rejects it. LoginByToken 调度强制续期，池拒绝时内联回退。
func (m *Manager) LoginByToken(ctx context.Context, tokenValue string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return derror.ErrInvalidToken
	}

	// Capture the token lifecycle before choosing its account lock. 选择账号锁前捕获 Token 生命周期。
	expectedRecord, err := m.getTokenRecord(ctx, tokenValue)
	if err != nil {
		return err
	}

	// Lock account writes 锁定账号写操作。
	unlock := m.lockLoginWrite(expectedRecord.LoginID)

	// Release lock on function exit 函数退出时释放锁。
	defer func() { unlock() }()

	// Validate login state without scheduling renew side effects. 校验登录态但不触发续期副作用。
	checkedSession, checkedTokenInfo, checkErr := m.checkLoginAndGetContextNoRenewLocked(ctx, tokenValue, expectedRecord)
	if checkErr != nil {
		if errors.Is(checkErr, derror.ErrActiveTimeout) && checkedTokenInfo != nil {
			unlock()
			unlock = func() {}
			m.triggerActiveTimeoutEvents(checkedTokenInfo.LoginID, checkedTokenInfo.Device, checkedTokenInfo.DeviceID, tokenValue, checkedSession != nil && len(checkedSession.TerminalInfos) == 0, m.config.AsyncEvent)
		}
		return checkErr
	}
	tokenInfo := checkedTokenInfo
	if tokenInfo == nil {
		return derror.ErrInvalidToken
	}
	activeTimeout := m.resolveActiveTimeoutFromSeconds(tokenInfo.ActiveTimeout)
	activeAt := int64(0)
	if activeTimeout > 0 {
		activeAt = time.Now().Unix()
	}

	// Atomically replace queued automatic maintenance with one forced renewal for this checked lifecycle. 用本次已校验生命周期的强制续期原子替换排队中的自动维护。
	identity := expectedRecord.loginIdentity()
	generation, reserved := m.beginLoginMaintenance(tokenValue, identity, activeAt, true)

	// Release the account lock before submission because rejection runs the fallback inline. 提交前释放账号锁，因为拒绝时会内联执行回退任务。
	unlock()
	unlock = func() {}
	if !reserved {
		return nil
	}

	task := func() {
		defer m.finishLoginMaintenance(tokenValue, generation)
		m.runLoginMaintenance(tokenValue, identity, generation, renewalForced, activeTimeout > 0)
	}
	accepted := m.submitAsync("LoginByToken", task, task)
	if !accepted {
		m.finishLoginMaintenance(tokenValue, generation)
	}

	return nil
}

// IsLogin validates credentials without implicit account or device restriction checks. IsLogin 校验凭据有效性，不隐式检查账号或设备封禁。
func (m *Manager) IsLogin(ctx context.Context, tokenValue string) bool {
	if m.IsClosed() {
		return false
	}

	// Check login state 检查登录状态。
	_, err := m.checkLogin(ctx, tokenValue)
	return err == nil
}

// CheckLogin validates credentials and returns their failure cause; access restrictions require explicit checks. CheckLogin 校验凭据并返回失效原因；访问封禁需要显式检查。
func (m *Manager) CheckLogin(ctx context.Context, tokenValue string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Check login state 检查登录状态。
	_, err := m.checkLogin(ctx, tokenValue)
	return err
}

// GetLoginID retrieves the login ID from a token. GetLoginID 根据 Token 获取登录 ID。
func (m *Manager) GetLoginID(ctx context.Context, tokenValue string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}
	return m.checkLogin(ctx, tokenValue)
}

// GetTokenInfo reads stored metadata without validating disable state, active timeout or sessions; use CheckLogin or IntrospectToken to validate login state. GetTokenInfo 读取已存元数据，不校验封禁、活跃超时或 Session；验证登录态请使用 CheckLogin 或 IntrospectToken。
func (m *Manager) GetTokenInfo(ctx context.Context, tokenValue string) (*TokenInfo, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Load token info 加载 Token 信息。
	return m.getTokenInfo(ctx, tokenValue)
}

// GetDevice retrieves the device type for a token. GetDevice 获取 Token 的设备类型。
func (m *Manager) GetDevice(ctx context.Context, tokenValue string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	// Validate token state before returning identity. 返回身份前校验 Token 状态。
	tokenInfo, err := m.checkLoginAndGetTokenInfo(ctx, tokenValue)
	if err != nil {
		return "", err
	}

	// Return device type 返回设备类型。
	return tokenInfo.Device, nil
}

// GetDeviceID retrieves the device ID for a token. GetDeviceID 获取 Token 的设备 ID。
func (m *Manager) GetDeviceID(ctx context.Context, tokenValue string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	// Validate token state before returning identity. 返回身份前校验 Token 状态。
	tokenInfo, err := m.checkLoginAndGetTokenInfo(ctx, tokenValue)
	if err != nil {
		return "", err
	}

	// Return device ID 返回设备 ID。
	return tokenInfo.DeviceID, nil
}

// GetDeviceAndDeviceID retrieves the device type and device ID for a token. GetDeviceAndDeviceID 获取 Token 的设备类型和设备 ID。
func (m *Manager) GetDeviceAndDeviceID(ctx context.Context, tokenValue string) (string, string, error) {
	if m.IsClosed() {
		return "", "", derror.ErrManagerNotFound
	}

	// Validate once so both device fields come from the same checked token. 单次校验，确保设备字段来自同一个已校验 Token。
	tokenInfo, err := m.checkLoginAndGetTokenInfo(ctx, tokenValue)
	if err != nil {
		return "", "", err
	}

	// Return device fields 返回设备字段。
	return tokenInfo.Device, tokenInfo.DeviceID, nil
}

// GetTokenCreateTime retrieves the creation time for a token. GetTokenCreateTime 获取 Token 的创建时间戳。
func (m *Manager) GetTokenCreateTime(ctx context.Context, tokenValue string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate token state before returning metadata. 返回元数据前校验 Token 状态。
	tokenInfo, err := m.checkLoginAndGetTokenInfo(ctx, tokenValue)
	if err != nil {
		return 0, err
	}

	// Return token create time 返回 Token 创建时间。
	return tokenInfo.CreateTime, nil
}

// GetTokenTTL retrieves the remaining time-to-live for a token in seconds. GetTokenTTL 获取 Token 的剩余有效时间（秒）。
func (m *Manager) GetTokenTTL(ctx context.Context, tokenValue string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return 0, derror.ErrInvalidToken
	}

	// Load current token TTL 加载当前 Token TTL。
	ttl, err := m.storage.TTL(ctx, m.getTokenKey(tokenValue))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	// Normalize TTL sentinel values 统一 TTL 哨兵值语。
	switch {
	case ttl == adapter.TTLNotFound:
		return normalizeTTLSeconds(ttl), nil
	case ttl == adapter.TTLNoExpire:
		return normalizeTTLSeconds(ttl), nil
	case ttl > 0:
		return normalizeTTLSeconds(ttl), nil
	default:
		return 0, nil
	}
}

// normalizeTTLSeconds normalizes storage ttl sentinels to seconds. normalizeTTLSeconds 将存储 TTL 哨兵值归一化为秒数。
func normalizeTTLSeconds(ttl time.Duration) int64 {
	switch {
	case ttl == adapter.TTLNotFound:
		return -2
	case ttl == adapter.TTLNoExpire:
		return -1
	case ttl > 0:
		return int64(ttl.Seconds())
	default:
		return 0
	}
}

// RenewTimeout manually renews the timeout of a token. RenewTimeout 手动续期指定 Token 的过期时间。
func (m *Manager) RenewTimeout(ctx context.Context, tokenValue string, timeout time.Duration) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return derror.ErrInvalidToken
	}

	// Capture the token lifecycle before choosing its account lock. 选择账号锁前捕获 Token 生命周期。
	expectedRecord, err := m.getTokenRecord(ctx, tokenValue)
	if err != nil {
		return err
	}

	// Lock account writes 锁定账号写操作。
	unlock := m.lockLoginWrite(expectedRecord.LoginID)

	// Release lock on function exit 函数退出时释放锁。
	defer func() { unlock() }()

	// Validate login state without scheduling renew side effects. 校验登录态但不触发续期副作用。
	sess, checkedTokenInfo, checkErr := m.checkLoginAndGetContextNoRenewLocked(ctx, tokenValue, expectedRecord)
	if checkErr != nil {
		if errors.Is(checkErr, derror.ErrActiveTimeout) && checkedTokenInfo != nil {
			unlock()
			unlock = func() {}
			m.triggerActiveTimeoutEvents(checkedTokenInfo.LoginID, checkedTokenInfo.Device, checkedTokenInfo.DeviceID, tokenValue, sess != nil && len(sess.TerminalInfos) == 0, m.config.AsyncEvent)
		}
		return checkErr
	}
	tokenInfo := checkedTokenInfo

	// Reload the matched record so renewal preserves current private lifecycle fields. 重新加载已匹配记录，使续期保留当前私有生命周期字段。
	record, err := m.getTokenRecord(ctx, tokenValue)
	if err != nil {
		return err
	}
	if !tokenRecordsMatchLifecycle(expectedRecord, record) {
		return derror.ErrInvalidToken
	}

	// Resolve renewal expiration with login-compatible default semantics. 按登录兼容语义解析续期时长。
	expiration := timeout
	if expiration <= 0 {
		expiration = m.getExpiration()
	}

	// Record timeout seconds 记录过期秒数。
	tokenInfo.Timeout = m.timeoutToSeconds(expiration)

	// Preserve lifecycle identity while updating the timeout. 更新有效期时保留生命周期标识。
	record.TokenInfo = *tokenInfo
	if err = m.saveTokenRecord(ctx, tokenValue, record, expiration); err != nil {
		return err
	}

	// Renew session without shortening existing TTL 续期 Session，避免缩短已有 TTL
	if err = m.renewSessionTTL(ctx, m.getSessionKey(tokenInfo.LoginID), expiration); err != nil {
		return err
	}

	// Reset the throttle using the new lifetime, including manual shortening. 按新有效期重置节流标记，兼容手动缩短有效期。
	if err = m.setRenewMarker(ctx, tokenValue, expiration); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	if m.checksActivity() {
		// Change only the lifetime; manual renewal must not refresh activity or recreate a missing marker. 仅修改有效期，手动续期不得刷新活跃时间或重建缺失标记。
		if err = m.setStoredLifetime(ctx, m.getActiveKey(tokenValue), expiration); err != nil {
			return err
		}
	}

	// Release lock before event 触发事件前释放锁。
	unlock()
	unlock = func() {}

	// Trigger renew event 触发续期事件
	m.triggerEvent(listener.EventRenew, tokenInfo.LoginID, tokenInfo.Device, tokenInfo.DeviceID, tokenValue, map[string]any{
		"timeout": expiration.Seconds(),
	})

	return nil
}

// renewFunc renews a checked token while optionally rechecking auto-renew eligibility. renewFunc 续期已校验 Token，并可复核自动续期条件。
func (m *Manager) renewFunc(ctx context.Context, tokenValue, loginID string, recheckDue bool) {
	if tokenValue == "" || loginID == "" {
		return
	}

	// Serialize renewal with account lifecycle writes. 将续期与账号生命周期写操作串行化。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Reload token identity under the account lock; renewal only needs Session TTL. 在账号锁内重新加载 Token 身份，续期仅需要 Session TTL。
	record, err := m.getTokenRecord(ctx, tokenValue)
	if err != nil || record.LoginID != loginID {
		return
	}
	if !m.renewTokenAndSessionLocked(ctx, tokenValue, record, recheckDue) {
		return
	}

	// Publish the event without holding the account lock. 不持有账号锁发布续期事件。
	unlock()
	unlock = func() {}
	m.triggerEvent(listener.EventRenew, loginID, record.Device, record.DeviceID, tokenValue, nil)
}

// renewTokenAndSessionLocked renews one checked token while the account lock is held. renewTokenAndSessionLocked 在持有账号锁时续期已校验 Token。
func (m *Manager) renewTokenAndSessionLocked(ctx context.Context, tokenValue string, record *tokenRecord, recheckDue bool) bool {
	if record == nil || record.Revoked {
		return false
	}
	tokenInfo := &record.TokenInfo

	// Collapse queued checks after an earlier task has already renewed the token. 前序任务已完成续期时合并后续排队检查。
	if recheckDue && !m.isAutoRenewDue(ctx, tokenValue) {
		return false
	}

	// Inspect only the Session lifetime before renewing credentials. 续期凭据前只查询 Session 有效期。
	sessionKey := m.getSessionKey(tokenInfo.LoginID)
	sessionTTL, err := m.storage.TTL(ctx, sessionKey)
	if err != nil || sessionTTL != adapter.TTLNoExpire && sessionTTL <= 0 {
		return false
	}

	// Renew token with its original timeout. 使用 Token 原始有效期续期。
	expiration := m.resolveTokenExpiration(tokenInfo)
	if err := m.expireTokenIfLimited(ctx, tokenValue, expiration); err != nil {
		m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to expire token, token=%s, error=%v", tokenValue, err)
		return false
	}

	// Detail TTL follows the primary mapping without decoding it again. 详情 TTL 跟随主映射，无需再次解码。
	if detailErr := m.setStoredLifetime(ctx, m.getTokenDetailKey(record.AccessID), expiration); detailErr != nil {
		m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to renew detail, error=%v", detailErr)
		return false
	}

	// Extensions follow the renewed credential lifetime without joining ordinary login reads. 扩展数据跟随凭据续期，但不进入普通登录读取路径。
	if err := m.renewTokenExtra(ctx, record, expiration); err != nil {
		m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to renew token extra, error=%v", err)
		return false
	}

	// Renew session without shortening existing TTL. 续期 Session，避免缩短已有 TTL。
	if err := m.extendStoredTTL(ctx, sessionKey, sessionTTL, expiration); err != nil {
		m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to extend session TTL, loginID=%s, error=%v", tokenInfo.LoginID, err)
		return false
	}

	// Set the minimum renewal interval marker. 设置最小续期间隔标记。
	if m.config.RenewInterval > 0 {
		if err := m.setRenewMarker(ctx, tokenValue, expiration); err != nil {
			m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to set renew key, token=%s, error=%v", tokenValue, err)
			return false
		}
	}

	return true
}
