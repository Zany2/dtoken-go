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
	return m.LoginWithTimeout(ctx, loginID, 0, deviceAndDeviceID...)
}

// LoginWithTimeout logs in with a custom token timeout, using global settings for non-positive values and accepting optional device type followed by device ID. LoginWithTimeout 使用指定有效期登录并返回 Token，非正有效期沿用全局配置，可依次提供设备类型和设备 ID。
func (m *Manager) LoginWithTimeout(ctx context.Context, loginID string, timeout time.Duration, deviceAndDeviceID ...string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	if len(deviceAndDeviceID) > 2 {
		// Preserve empty-account error precedence for excess arguments. 设备参数过多时仍优先报告空账号。
		if loginID == "" {
			return "", derror.ErrIDIsEmpty
		}
		return "", derror.ErrInvalidParam
	}

	// Leave normalization to the common login path. 设备字段由公共登录流程统一标准化。
	opts := LoginOptions{LoginID: loginID, Timeout: timeout}
	if len(deviceAndDeviceID) > 0 {
		opts.Device = deviceAndDeviceID[0]
	}
	if len(deviceAndDeviceID) > 1 {
		opts.DeviceID = deviceAndDeviceID[1]
	}
	return m.loginWithOptionsInternal(ctx, opts, loginInternalOptions{})
}

// LoginWithOptions performs user login with per-call options. LoginWithOptions 使用单次登录选项执行登录。
func (m *Manager) LoginWithOptions(ctx context.Context, opts LoginOptions) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	return m.loginWithOptionsInternal(ctx, opts, loginInternalOptions{})
}

// loginWithOptionsInternal performs login with internal control flags. loginWithOptionsInternal 使用内部控制参数执行登录。
func (m *Manager) loginWithOptionsInternal(ctx context.Context, opts LoginOptions, internal loginInternalOptions) (resultToken string, resultErr error) {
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
	var sharedTerminal TerminalInfo
	var resetSession, destroyedSession, createdSession bool
	device, deviceID, token := strings.TrimSpace(opts.Device), strings.TrimSpace(opts.DeviceID), strings.TrimSpace(opts.Token)
	explicitToken := opts.Token != ""

	// Release the lock even if a custom codec or storage panics during cleanup. 即使清理时自定义编解码器或存储发生 panic，也要释放账号锁。
	finishWrite := func() error {
		defer unlock()
		if pendingSession == nil {
			return nil
		}
		if !resetSession {
			return m.saveToStorage(ctx, m.getSessionKey(opts.LoginID), *pendingSession)
		}
		if err := m.storage.Delete(ctx, m.getSessionKey(opts.LoginID)); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		destroyedSession = true
		return nil
	}

	// Publish only completed transitions after unlocking. 解锁后仅发布已完成的状态变更。
	defer func() {
		if err := finishWrite(); err != nil {
			resultToken = ""
			resultErr = errors.Join(resultErr, err)
		}
		m.triggerTerminalLifecycleEvents(opts.LoginID, concurrencyEvents)
		if destroyedSession {
			m.triggerEvent(listener.EventDestroySession, opts.LoginID, "", "", "", nil)
		}
		if resultToken == "" || resultErr != nil {
			return
		}
		if sharedTerminal.Token != "" {
			m.triggerSharedLoginEvent(sharedTerminal)
			return
		}
		if createdSession {
			m.triggerEvent(listener.EventCreateSession, opts.LoginID, "", "", "", nil)
		}
		m.triggerEvent(listener.EventLogin, opts.LoginID, device, deviceID, resultToken, nil)
	}()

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

	// Only existing terminals can be shared; never discard explicit login overrides. 仅已有终端可被共享，不忽略显式登录覆盖项。
	policy := m.resolveLoginPolicy(opts)
	if sess != nil && len(sess.TerminalInfos) > 0 && policy.isConcurrent && policy.isShare &&
		!explicitToken && opts.Timeout == 0 && opts.ActiveTimeout == 0 && opts.Extra == nil && opts.TerminalExtra == nil {
		// Seed only the exact scopes that passed the preflight check. 仅复用前置检查已通过的具体封禁范围。
		checks := terminalAliveCheckCache{accountStates: map[string]error{opts.LoginID: nil}}
		if device != "" {
			checks.deviceStates = map[terminalDisableStateKey]error{{loginID: opts.LoginID, device: device}: nil}
			if deviceID != "" {
				checks.deviceStates[terminalDisableStateKey{loginID: opts.LoginID, device: device, deviceID: deviceID}] = nil
			}
		}
		sharedTerminal, err = m.getTokenAndShare(ctx, sess, device, deviceID, &checks)
		if err != nil {
			return "", err
		}
		if sharedTerminal.Token != "" {
			previousCount := len(sess.TerminalInfos)
			result, limitErr := m.enforceLoginLimit(ctx, sess, sharedTerminal.Device, sharedTerminal.Token, policy)
			concurrencyEvents = result.terminalEvents
			if len(sess.TerminalInfos) != previousCount {
				pendingSession, resetSession = sess, result.destroyedSession
			}
			if limitErr != nil {
				return "", limitErr
			}
			return sharedTerminal.Token, nil
		}
	}

	// Validate the candidate before retiring any existing terminal. 下线已有终端之前先校验候选 Token。
	token, err = m.prepareLoginToken(ctx, opts.LoginID, device, deviceID, token)
	if err != nil {
		return "", err
	}

	rotating, err := m.canReplaceRotationTerminal(ctx, sess, internal.rotation)
	if err != nil {
		return "", err
	}
	if sess != nil && !rotating {
		previousCount := len(sess.TerminalInfos)
		result, err := m.handleConcurrency(ctx, sess, device, policy)
		concurrencyEvents = result.terminalEvents
		if len(sess.TerminalInfos) != previousCount {
			pendingSession, resetSession = sess, result.destroyedSession
		}
		if err != nil {
			return "", err
		}
	}

	// Record create time 记录创建时间
	createTime := time.Now().Unix()

	// Determine whether this login needs a fresh session object. 判断本次登录是否需要创建新的会话对象。
	createdSession = sess == nil || resetSession
	if createdSession {
		sess, err = m.createLoginSession(opts.LoginID, createTime)
		if err != nil {
			return "", err
		}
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
	if resetSession {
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
	// Overwriting the old Session completes its destruction even if token publication later fails. 覆盖旧 Session 即完成销毁，后续 Token 发布失败也不改变该事实。
	destroyedSession = resetSession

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

	return token, nil
}

// prepareLoginToken generates a missing candidate and rejects collisions before concurrency handling. prepareLoginToken 按需生成候选 Token，并在并发处理前拒绝冲突。
func (m *Manager) prepareLoginToken(ctx context.Context, loginID, device, deviceID, token string) (string, error) {
	if token == "" {
		if m.generator == nil {
			return "", derror.ErrInvalidParam
		}
		generated, err := m.generator.Generate(loginID, device, deviceID)
		if err != nil {
			return "", err
		}
		token = strings.TrimSpace(generated)
		if token == "" {
			return "", derror.ErrInvalidToken
		}
	}
	absent, err := m.storedKeyAbsent(ctx, m.getTokenKey(token))
	if err != nil {
		return "", fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if !absent {
		return "", fmt.Errorf("%w: token already exists", derror.ErrInvalidParam)
	}
	return token, nil
}

// canReplaceRotationTerminal allows slot reuse only for the original attached login. canReplaceRotationTerminal 仅允许仍挂载的原登录复用名额。
func (m *Manager) canReplaceRotationTerminal(ctx context.Context, sess *Session, rotation *refreshTokenRecord) (bool, error) {
	if sess == nil || rotation == nil {
		return false, nil
	}
	current, err := m.getTokenRecord(ctx, rotation.AccessToken)
	if err != nil {
		if isTokenInactiveError(err) {
			return false, nil
		}
		return false, err
	}
	if !refreshMatchesAccessRecord(rotation, current) || current.Revoked {
		return false, nil
	}
	if findTokenTerminal(sess, rotation.AccessToken, current) == nil {
		return false, nil
	}
	return m.checkTerminalActivity(ctx, rotation.AccessToken, current)
}

// createLoginSession validates the strategy result before assigning missing identity fields. createLoginSession 校验策略结果后补齐缺失的身份字段。
func (m *Manager) createLoginSession(loginID string, createTime int64) (*Session, error) {
	sess := m.strategy.CreateSession(m.config.AuthType, loginID, createTime)
	if sess == nil {
		return nil, fmt.Errorf("%w: session strategy returned nil", derror.ErrInvalidParam)
	}
	if (sess.AuthType != "" && sess.AuthType != m.config.AuthType) ||
		(sess.LoginID != "" && sess.LoginID != loginID) {
		return nil, fmt.Errorf("%w: session strategy returned a different identity", derror.ErrInvalidParam)
	}
	sess.AuthType = m.config.AuthType
	sess.LoginID = loginID
	return sess, nil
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
		persistErr := fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		if rollbackErr := m.deleteTokenRecords(ctx, token); rollbackErr != nil {
			return fmt.Errorf("%w (token rollback failed: %w)", persistErr, rollbackErr)
		}
		return persistErr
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

// withLockedLoginContext validates the captured login and runs the operation under its account lock. withLockedLoginContext 在账号锁内复核已捕获的登录批次并执行操作。
func (m *Manager) withLockedLoginContext(ctx context.Context, tokenValue string, apply func(*Session, *tokenRecord) error) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Only identity is needed to select the lock. Load details once after acquiring it. 锁前只需身份选择账号锁，详情留到锁内读取一次。
	mapping, err := m.getTokenMapping(ctx, tokenValue)
	if err != nil {
		return err
	}
	if mapping.revoked {
		return derror.ErrInvalidToken
	}

	unlock := m.lockLoginWrite(mapping.loginID)
	defer func() { unlock() }()
	expected := tokenRecord{TokenInfo: TokenInfo{LoginID: mapping.loginID}, AccessID: mapping.accessID}
	sess, record, err := m.checkLoginAndGetRecordContext(ctx, tokenValue, checkLoginOptions{expectedRecord: &expected, lockHeld: true})
	if err != nil {
		if errors.Is(err, derror.ErrActiveTimeout) && record != nil {
			unlock()
			unlock = func() {}
			m.triggerActiveTimeoutEvents(record.LoginID, record.Device, record.DeviceID, tokenValue, sess != nil && len(sess.TerminalInfos) == 0, m.config.AsyncEvent)
		}
		return err
	}
	return apply(sess, record)
}

// LoginByToken schedules forced renewal, falling back inline when the pool rejects it. LoginByToken 调度强制续期，池拒绝时内联回退。
func (m *Manager) LoginByToken(ctx context.Context, tokenValue string) error {
	var identity loginIdentity
	var generation uint64
	var refreshActive, reserved bool

	// Replace queued automatic work under the lock, then submit after unlocking for inline fallback. 锁内替换排队的自动维护，解锁后再提交以支持内联回退。
	err := m.withLockedLoginContext(ctx, tokenValue, func(_ *Session, record *tokenRecord) error {
		identity = record.loginIdentity()
		refreshActive = m.resolveActiveTimeoutFromSeconds(record.ActiveTimeout) > 0
		var activeAt int64
		if refreshActive {
			activeAt = time.Now().Unix()
		}
		generation, reserved = m.beginLoginMaintenance(tokenValue, identity, activeAt, true)
		return nil
	})
	if err != nil || !reserved {
		return err
	}

	task := func() {
		defer m.finishLoginMaintenance(tokenValue, generation)
		m.runLoginMaintenance(tokenValue, identity, generation, renewalForced, refreshActive)
	}
	accepted := m.submitAsync("LoginByToken", task, task)
	if !accepted {
		m.finishLoginMaintenance(tokenValue, generation)
	}

	return nil
}

// IsLogin validates credentials without implicit account or device restriction checks. IsLogin 校验凭据有效性，不隐式检查账号或设备封禁。
func (m *Manager) IsLogin(ctx context.Context, tokenValue string) bool {
	_, err := m.checkLogin(ctx, tokenValue)
	return err == nil
}

// CheckLogin validates credentials and returns their failure cause; access restrictions require explicit checks. CheckLogin 校验凭据并返回失效原因；访问封禁需要显式检查。
func (m *Manager) CheckLogin(ctx context.Context, tokenValue string) error {
	_, err := m.checkLogin(ctx, tokenValue)
	return err
}

// GetLoginID retrieves the login ID from a token. GetLoginID 根据 Token 获取登录 ID。
func (m *Manager) GetLoginID(ctx context.Context, tokenValue string) (string, error) {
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
	ttl, err := m.GetTokenTTLDuration(ctx, tokenValue)
	return normalizeTTLSeconds(ttl), err
}

// GetTokenTTLDuration preserves storage precision and the TTLNotFound and TTLNoExpire sentinels. GetTokenTTLDuration 保留存储的剩余时间精度及键不存在、永不过期的哨兵值。
func (m *Manager) GetTokenTTLDuration(ctx context.Context, tokenValue string) (time.Duration, error) {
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

	return ttl, nil
}

// normalizeTTLSeconds normalizes storage ttl sentinels to seconds. normalizeTTLSeconds 将存储 TTL 哨兵值归一化为秒数。
func normalizeTTLSeconds(ttl time.Duration) int64 {
	switch {
	case ttl == adapter.TTLNotFound:
		return -2
	case ttl == adapter.TTLNoExpire:
		return -1
	case ttl > 0:
		return int64(ttl / time.Second)
	default:
		return 0
	}
}

// RenewTimeout manually renews the timeout of a token. RenewTimeout 手动续期指定 Token 的过期时间。
func (m *Manager) RenewTimeout(ctx context.Context, tokenValue string, timeout time.Duration) error {
	var tokenInfo *TokenInfo
	expiration := timeout
	err := m.withLockedLoginContext(ctx, tokenValue, func(_ *Session, record *tokenRecord) error {
		tokenInfo = &record.TokenInfo
		if expiration <= 0 {
			expiration = m.getExpiration()
		}

		if err := m.renewCredentialLifetimeLocked(ctx, tokenValue, record, expiration, true); err != nil {
			return err
		}

		// Manual renewal preserves the last activity timestamp, including a newer concurrent value. 手动续期保留最近活跃时间，包括并发写入的较新值。
		if m.checksActivity() {
			if err := m.setStoredLifetime(ctx, m.getActiveKey(tokenValue), expiration); err != nil {
				return err
			}
		}
		if err := m.setRenewMarker(ctx, tokenValue, expiration); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Trigger renew event 触发续期事件
	m.triggerEvent(listener.EventRenew, tokenInfo.LoginID, tokenInfo.Device, tokenInfo.DeviceID, tokenValue, map[string]any{
		"timeout": expiration.Seconds(),
	})

	return nil
}

// renewCredentialLifetimeLocked renews the checked credential and Session without shortening a longer Session. renewCredentialLifetimeLocked 续期已校验的凭据和 Session，保留更长的 Session 有效期。
func (m *Manager) renewCredentialLifetimeLocked(ctx context.Context, tokenValue string, record *tokenRecord, expiration time.Duration, manual bool) error {
	// Check the Session lifetime before changing any credential keys. 修改凭据前确认 Session 有效期可用。
	sessionKey := m.getSessionKey(record.LoginID)
	sessionTTL, err := m.existingStoredTTL(ctx, sessionKey)
	if err != nil {
		return err
	}

	if manual {
		// Session reads can outlive the original mapping. Recheck ownership without decoding details again. 读取 Session 期间主记录可能变化，仅复核归属，不再解码详情。
		current, err := m.getTokenMapping(ctx, tokenValue)
		if err != nil {
			return err
		}
		if current.revoked || current.loginID != record.LoginID || current.accessID != record.AccessID {
			return derror.ErrInvalidToken
		}
	}

	// The primary value is unchanged. Adjust only its lifetime so an expired key is not recreated. 主记录值不变，仅调整有效期，避免重建过期键。
	if expiration > 0 {
		err = m.expireTokenIfLimited(ctx, tokenValue, expiration)
	} else if manual {
		err = m.persistStoredKey(ctx, m.getTokenKey(tokenValue))
	}
	if errors.Is(err, derror.ErrKeyNotFound) {
		return derror.ErrInvalidToken
	}
	if err != nil {
		return err
	}

	// Only a changed manual timeout requires re-encoding the detail record. 仅手动修改有效期秒数时需要重新编码详情。
	detailKey := m.getTokenDetailKey(record.AccessID)
	if seconds := m.timeoutToSeconds(expiration); manual && seconds != record.Timeout {
		record.Timeout = seconds
		if err := m.storage.Set(ctx, detailKey, encodeTokenRecord(record), expiration); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	} else if err := m.setStoredLifetime(ctx, detailKey, expiration); err != nil {
		return err
	}
	if err := m.renewTokenExtra(ctx, record, expiration); err != nil {
		return err
	}
	return m.extendStoredTTL(ctx, sessionKey, sessionTTL, expiration)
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

	// Collapse queued checks after an earlier task has already renewed the token. 前序任务已完成续期时合并后续排队检查。
	if recheckDue && !m.isAutoRenewDue(ctx, tokenValue) {
		return false
	}

	expiration := storageExpiration(record.Timeout)
	if err := m.renewCredentialLifetimeLocked(ctx, tokenValue, record, expiration, false); err != nil {
		m.logger.Errorf("manager.renewTokenAndSessionLocked: failed to renew credential or session, error=%v", err)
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
