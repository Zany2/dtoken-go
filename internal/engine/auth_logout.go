// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// Logout logs out a user by token. Logout 根据 Token 登出用户。
func (m *Manager) Logout(ctx context.Context, tokenValue string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return derror.ErrInvalidToken
	}

	return m.retireTokenWithState(ctx, tokenValue, TokenStateLogout)
}

// LogoutByDevice logs out all terminals of a specific device type. LogoutByDevice 根据设备类型登出所有该设备的终端。
func (m *Manager) LogoutByDevice(ctx context.Context, loginID string, device string) error {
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

	// Remove terminals by device type 按设备类型移除终端。
	return m.retireScopedTerminals(ctx, loginID, device, "", TokenStateLogout)
}

// LogoutByDeviceAndDeviceID logs out a user and requires exactly two device arguments: device type and device ID. LogoutByDeviceAndDeviceID 按设备登出用户，必须依次提供设备类型和设备 ID 两个参数。
func (m *Manager) LogoutByDeviceAndDeviceID(ctx context.Context, loginID string, deviceAndDeviceID ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Reject ambiguous device arguments before any terminal mutation. 修改终端前拒绝含糊的设备参数。
	if len(deviceAndDeviceID) != 2 {
		return derror.ErrInvalidParam
	}

	// Parse device fields 解析设备字段。
	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return derror.ErrInvalidParam
	}

	// Remove terminals by concrete device 按具体设备移除终端。
	return m.retireScopedTerminals(ctx, loginID, device, deviceID, TokenStateLogout)
}

// LogoutByLoginID logs out all terminals for the specified loginID. LogoutByLoginID 登出指定 loginID 的所有终端。
func (m *Manager) LogoutByLoginID(ctx context.Context, loginID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Remove all terminals 移除全部终端。
	return m.retireScopedTerminals(ctx, loginID, "", "", TokenStateLogout)
}

// Kickout kicks out a user by token. Kickout 根据 Token 踢人下线。
func (m *Manager) Kickout(ctx context.Context, tokenValue string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return derror.ErrInvalidToken
	}

	return m.retireTokenWithState(ctx, tokenValue, TokenStateKickOut)
}

// KickoutByDevice kicks out all terminals of a specific device type. KickoutByDevice 根据设备类型踢人下线（踢掉该设备类型的所有终端）。
func (m *Manager) KickoutByDevice(ctx context.Context, loginID string, device string) error {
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

	// Mark device terminals as kicked out 将设备终端标记为踢下线。
	return m.retireScopedTerminals(ctx, loginID, device, "", TokenStateKickOut)
}

// KickoutByDeviceAndDeviceID kicks out a user and requires exactly two device arguments: device type and device ID. KickoutByDeviceAndDeviceID 按设备将用户踢下线，必须依次提供设备类型和设备 ID 两个参数。
func (m *Manager) KickoutByDeviceAndDeviceID(ctx context.Context, loginID string, deviceAndDeviceID ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Reject ambiguous device arguments before any terminal mutation. 修改终端前拒绝含糊的设备参数。
	if len(deviceAndDeviceID) != 2 {
		return derror.ErrInvalidParam
	}

	// Parse device fields 解析设备字段。
	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return derror.ErrInvalidParam
	}

	// Mark concrete device terminal as kicked out 将具体设备终端标记为踢下线。
	return m.retireScopedTerminals(ctx, loginID, device, deviceID, TokenStateKickOut)
}

// KickoutByLoginID kicks out all terminals for the specified loginID. KickoutByLoginID 踢出指定 loginID 的所有终端。
func (m *Manager) KickoutByLoginID(ctx context.Context, loginID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Mark all terminals as kicked out 将全部终端标记为踢下线。
	return m.retireScopedTerminals(ctx, loginID, "", "", TokenStateKickOut)
}

// Replace replaces a user session by token. Replace 根据 Token 顶人下线。
func (m *Manager) Replace(ctx context.Context, tokenValue string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate token value 校验 Token 值。
	if tokenValue == "" {
		return derror.ErrInvalidToken
	}

	return m.retireTokenWithState(ctx, tokenValue, TokenStateReplaced)
}

// ReplaceByDevice replaces all terminals of a specific device type. ReplaceByDevice 根据设备类型顶人下线（顶掉该设备类型的所有终端）。
func (m *Manager) ReplaceByDevice(ctx context.Context, loginID string, device string) error {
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

	// Mark device terminals as replaced 将设备终端标记为顶下线。
	return m.retireScopedTerminals(ctx, loginID, device, "", TokenStateReplaced)
}

// ReplaceByDeviceAndDeviceID replaces a user session and requires exactly two device arguments: device type and device ID. ReplaceByDeviceAndDeviceID 按设备将用户顶下线，必须依次提供设备类型和设备 ID 两个参数。
func (m *Manager) ReplaceByDeviceAndDeviceID(ctx context.Context, loginID string, deviceAndDeviceID ...string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Reject ambiguous device arguments before any terminal mutation. 修改终端前拒绝含糊的设备参数。
	if len(deviceAndDeviceID) != 2 {
		return derror.ErrInvalidParam
	}

	// Parse device fields 解析设备字段。
	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)

	// Validate device fields 校验设备字段。
	if device == "" || deviceID == "" {
		return derror.ErrInvalidParam
	}

	// Mark concrete device terminal as replaced 将具体设备终端标记为顶下线。
	return m.retireScopedTerminals(ctx, loginID, device, deviceID, TokenStateReplaced)
}

// ReplaceByLoginID replaces all terminals for the specified loginID. ReplaceByLoginID 顶替指定 loginID 的所有终端。
func (m *Manager) ReplaceByLoginID(ctx context.Context, loginID string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Validate login ID 校验登录 ID。
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	// Mark all terminals as replaced 将全部终端标记为顶下线。
	return m.retireScopedTerminals(ctx, loginID, "", "", TokenStateReplaced)
}

// retireConcurrencyTerminal records a confirmed change before the caller cleans up metadata. retireConcurrencyTerminal 在调用方清理元数据前记录已确认的状态变更。
func (m *Manager) retireConcurrencyTerminal(ctx context.Context, loginID string, terminal TerminalInfo, mode config.LogoutMode, result *concurrencyResult) (bool, error) {
	// A reused token belongs to its new lifecycle. Token 已被复用时只移除陈旧索引。
	record, allowed, err := m.loadTerminalCleanupRecord(ctx, loginID, terminal)
	if err != nil || !allowed {
		return false, err
	}

	// A credential can expire after pruning. Clean its metadata without replacing the prior state or emitting another event. 凭据可能在清理索引后失效，此时只清理关联数据，保留原状态且不重复发事件。
	if record == nil {
		return false, m.cleanTokenMetadata(ctx, []string{terminal.Token})
	}

	retired, err := m.applyLogoutModeToToken(ctx, terminal.Token, record, mode)
	if retired {
		result.addTerminalEvent(terminal, tokenStateFromLogoutMode(mode))
	}
	return retired, err
}

// replaceLoginTerminals batches metadata cleanup and keeps the original index on failure. replaceLoginTerminals 批量清理顶替终端的元数据，失败时保留原索引。
func (m *Manager) replaceLoginTerminals(ctx context.Context, sess *Session, result *concurrencyResult, device ...string) error {
	terminals := sess.TerminalInfos
	if len(terminals) == 0 {
		return nil
	}

	// Only account-wide replacement normally retires the entire list. 仅账号级顶替通常需要下线全部终端。
	var tokens []string
	if len(device) == 0 {
		tokens = make([]string, 0, len(terminals))
		result.terminalEvents = slices.Grow(result.terminalEvents, len(terminals))
	}
	matched := false
	for _, terminal := range terminals {
		if len(device) > 0 && terminal.Device != device[0] {
			continue
		}
		matched = true
		retired, err := m.retireConcurrencyTerminal(ctx, sess.LoginID, terminal, config.LogoutModeReplaced, result)
		if err != nil {
			return err
		}
		if retired {
			tokens = append(tokens, terminal.Token)
		}
	}
	if !matched {
		return nil
	}
	if err := m.cleanTokenMetadata(ctx, tokens); err != nil {
		return err
	}

	// Compact once after all fallible operations, including stale entries in the target scope. 所有可能失败的操作完成后一次压缩列表，同时移除目标范围内的陈旧条目。
	if len(device) == 0 {
		clear(terminals)
		sess.TerminalInfos = terminals[:0]
	} else {
		sess.TerminalInfos = slices.DeleteFunc(terminals, func(t TerminalInfo) bool { return t.Device == device[0] })
	}
	return nil
}

// deleteTerminalCredentials removes all checked logout credentials in one call. deleteTerminalCredentials 一次删除已核对归属的全部注销凭据。
func (m *Manager) deleteTerminalCredentials(ctx context.Context, removed []terminalCleanup) error {
	// Reuse checked owners to delete credentials and extensions without another read. 复用已核对归属，删除凭据和扩展数据时不再重复读取。
	keys := make([]string, 0, len(removed)*2)
	for _, info := range removed {
		// A stale index has no live credential to delete. Preserve any existing retirement marker. 陈旧索引没有可注销的凭据，保留已有的下线原因。
		if info.record == nil {
			continue
		}
		keys = append(keys, m.getTokenKey(info.Token), m.getTokenDetailKey(info.record.AccessID))
		if info.record.HasExtra {
			keys = append(keys, m.getTokenExtraKey(info.record.AccessID))
		}
	}

	// Delete token keys 删除 Token 键。
	if len(keys) > 0 {
		if err := m.storage.Delete(ctx, keys...); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	return nil
}

// cleanTokenMetadata cleans token metadata in batch. cleanTokenMetadata 批量清理 Token 的附属元数据，包括续期键和活跃时间键。
func (m *Manager) cleanTokenMetadata(ctx context.Context, tokens []string) error {
	if err := m.cleanTokenActivityMetadata(ctx, tokens); err != nil {
		return err
	}
	for _, token := range tokens {
		if token != "" {
			if err := m.cleanRefreshTokenByAccessToken(ctx, token); err != nil {
				return err
			}
		}
	}
	return nil
}

// cleanTokenActivityMetadata removes access-only state without revoking independent refresh credentials. cleanTokenActivityMetadata 清理访问令牌专属状态，不撤销独立有效的刷新凭证。
func (m *Manager) cleanTokenActivityMetadata(ctx context.Context, tokens []string) error {
	// Return when token list is empty Token 列表为空时直接返回。
	if len(tokens) == 0 {
		return nil
	}

	// Build metadata keys 构建元数据键。
	keys := make([]string, 0, len(tokens)*2)
	for _, token := range tokens {
		if token == "" {
			continue
		}

		// Invalidate queued maintenance before removing token lifecycle metadata. 删除 Token 生命周期元数据前使排队中的维护任务失效。
		m.cancelLoginMaintenance(token)
		keys = append(keys, m.getRenewKey(token), m.getActiveKey(token))
	}

	// Delete metadata keys 删除元数据键。
	if len(keys) > 0 {
		if err := m.storage.Delete(ctx, keys...); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Return cleanup success 返回清理成功。
	return nil
}

// TerminalRemovalFunc defines how to remove terminals from a session. TerminalRemovalFunc 定义如何从 Session 中移除终端。
type TerminalRemovalFunc func(sess *Session) []TerminalInfo

// terminalInfoFromTokenRecord builds terminal metadata when the account session has no matching terminal. terminalInfoFromTokenRecord 在账号 Session 缺少对应终端时根据 Token 记录构建终端元数据。
func terminalInfoFromTokenRecord(tokenValue string, record *tokenRecord) TerminalInfo {
	if record == nil {
		return TerminalInfo{Token: tokenValue}
	}
	return TerminalInfo{
		Token:      tokenValue,
		LoginID:    record.LoginID,
		Device:     record.Device,
		DeviceID:   record.DeviceID,
		CreateTime: record.CreateTime,
		Index:      record.TerminalIndex,
	}
}

// terminalRemovalForTokenRecord removes only the terminal bound to an expected lifecycle. terminalRemovalForTokenRecord 仅移除绑定到预期生命周期的终端。
func terminalRemovalForTokenRecord(tokenValue string, record *tokenRecord) TerminalRemovalFunc {
	return func(sess *Session) []TerminalInfo {
		return sessionRemoveTerminals(sess, func(terminal TerminalInfo) bool {
			return terminal.Token == tokenValue && terminalMatchesTokenRecord(sess.LoginID, terminal, record)
		})
	}
}

// terminalCleanup keeps terminal metadata with its lock-held ownership check. terminalCleanup 保存终端元数据及账号锁内核对过的凭据。
type terminalCleanup struct {
	TerminalInfo
	record *tokenRecord // record is nil for an inactive mapping. record 为 nil 时表示映射已失效。
}

// retireScopedTerminals applies a validated account, device or device-ID scope to any retirement action. retireScopedTerminals 为下线操作统一应用已校验的账号、设备或设备 ID 范围。
func (m *Manager) retireScopedTerminals(ctx context.Context, loginID, device, deviceID string, state TokenState) error {
	return m.processTerminalsIf(ctx, loginID, "", nil, func(sess *Session) []TerminalInfo {
		if deviceID != "" {
			return sessionRemoveTerminalByDeviceAndDeviceID(sess, device, deviceID)
		}
		if device != "" {
			return sessionRemoveTerminalByDevice(sess, device)
		}
		return sessionRemoveAllTerminals(sess)
	}, state)
}

// processTerminalsIf resolves a single bound credential or a Session scope under the account lock. processTerminalsIf 在账号锁内解析单个绑定凭据或 Session 下线范围。
func (m *Manager) processTerminalsIf(
	ctx context.Context,
	loginID, tokenValue string,
	matches func(*tokenRecord) bool,
	removalFunc TerminalRemovalFunc,
	state TokenState,
) error {
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Load details once and reject a changed binding before accessing the Session. 只读取一次详情，绑定已变更时无需访问 Session。
	var target *tokenRecord
	if matches != nil {
		current, err := m.getTokenRecord(ctx, tokenValue)
		if err != nil {
			if isTokenInactiveError(err) {
				return nil
			}
			return err
		}
		if !matches(current) {
			return nil
		}
		target = current
	}

	// Load session 加载 Session
	sess, err := m.getSession(ctx, loginID)
	if err != nil {
		// Keep processing an explicitly supplied token when the account session disappeared concurrently. 账号 Session 并发消失时继续处理显式传入的 Token。
		if !errors.Is(err, derror.ErrSessionNotFound) {
			return err
		}
		sess = nil
	}

	var removedTerminals []terminalCleanup
	sessionChanged := false
	if target != nil {
		// Session I/O can overlap a new login. Check the AccessID even when the terminal is detached. 读取 Session 期间可能发生新登录，终端已脱离列表时也要复核 AccessID。
		matched, err := m.tokenRecordStillMatches(ctx, tokenValue, target)
		if err != nil || !matched {
			return err
		}
		if sess != nil {
			sessionChanged = len(terminalRemovalForTokenRecord(tokenValue, target)(sess)) > 0
		}
		removedTerminals = []terminalCleanup{{TerminalInfo: terminalInfoFromTokenRecord(tokenValue, target), record: target}}
	} else if sess != nil {
		// Stale entries leave the Session without retiring credentials owned by another login. 陈旧索引从 Session 移除，不下线其他登录持有的凭据。
		candidates := removalFunc(sess)
		sessionChanged = len(candidates) > 0
		removedTerminals = make([]terminalCleanup, 0, len(candidates))
		for _, terminal := range candidates {
			record, allowed, err := m.loadTerminalCleanupRecord(ctx, loginID, terminal)
			if err != nil {
				return err
			}
			if allowed {
				removedTerminals = append(removedTerminals, terminalCleanup{TerminalInfo: terminal, record: record})
			}
		}
	}

	if len(removedTerminals) == 0 && !sessionChanged {
		return nil
	}

	// Keep all cleanup keys before compacting the event list to actual state changes. 原地筛选事件列表前保留全部待清理的 Token。
	tokens := make([]string, len(removedTerminals))
	for i := range removedTerminals {
		tokens[i] = removedTerminals[i].Token
	}
	transitionedTerminals := removedTerminals
	if state == TokenStateLogout {
		err = m.deleteTerminalCredentials(ctx, removedTerminals)
	} else {
		transitionedTerminals, err = m.markTerminalStates(ctx, removedTerminals, state, target != nil && !sessionChanged)
	}
	if err != nil {
		return err
	}

	// Batch access metadata removal while preserving refresh ownership checks. 批量删除访问附属数据，同时保留刷新凭据归属检查。
	if err = m.cleanTokenMetadata(ctx, tokens); err != nil {
		return err
	}

	// Track whether session is destroyed 跟踪会话是否被销毁。
	destroySession := false

	// Update session when terminals are removed 存在移除项时更新 Session
	if sessionChanged {
		// Delete session when no terminals remain 如果 session 中没有剩余终端，删除整个 session
		if len(sess.TerminalInfos) == 0 {
			if err = m.storage.Delete(ctx, m.getSessionKey(loginID)); err != nil {
				return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
			}
			destroySession = true
		} else {
			// Save updated session otherwise 否则保存更新后的 session
			if err = m.saveToStorage(ctx, m.getSessionKey(loginID), *sess); err != nil {
				return err
			}
		}
	}

	// Release lock before events 触发事件前释放锁。
	unlock()
	unlock = func() {}

	if destroySession {
		// Trigger session destroy event 触发销毁 Session 事件
		m.triggerEvent(listener.EventDestroySession, loginID, "", "", "", nil)
	}

	// Resolve and trigger the event matching the token state. 根据 Token 状态解析并触发对应事件。
	event := terminalEvent(state)
	if event != "" {
		// Trigger events only for tokens that entered the requested state. 仅为实际进入目标状态的 Token 触发事件。
		for _, info := range transitionedTerminals {
			if info.record != nil {
				m.triggerEvent(event, loginID, info.Device, info.DeviceID, info.Token, nil)
			}
		}
	}

	return nil
}

// markTerminalStates keeps the changed entries in order for dispatch after persistence. markTerminalStates 顺序保留状态已变更的条目，供持久化后派发事件。
func (m *Manager) markTerminalStates(ctx context.Context, removed []terminalCleanup, state TokenState, detached bool) ([]terminalCleanup, error) {
	transitioned := removed[:0]
	for _, info := range removed {
		if info.record == nil {
			continue
		}
		token := info.Token

		// Explicit retirement still applies to residual credentials detached by account disable. 账号封禁后脱离 Session 的残留凭据仍允许显式下线。
		shouldSetState := detached || !info.record.Revoked
		if !info.record.Revoked && state != TokenStateActiveTimeout {
			_, expired, err := m.checkLoginActivity(ctx, token, info.record.loginIdentity())
			if err != nil && !errors.Is(err, derror.ErrInvalidToken) {
				return nil, err
			}
			shouldSetState = err == nil && !expired
		}

		// Include accepted activity in the state check, then invalidate maintenance before mutation. 状态检查纳入已接受的活跃时间，再在变更前使维护任务失效。
		m.cancelLoginMaintenance(token)
		if shouldSetState {
			if _, err := m.setTokenStateWithRecord(ctx, token, info.record, state, m.tokenStateExpiration(ctx, token, info.record)); err != nil {
				return nil, err
			}
			transitioned = append(transitioned, info)
		} else {
			// Remove the unusable credential and its details using the checked owner, including permanent records. 复用已核对归属，清理不可用凭据及其详情，包括永久记录。
			if _, err := m.applyLogoutModeToToken(ctx, token, info.record, config.LogoutModeLogout); err != nil {
				return nil, err
			}
		}
	}

	return transitioned, nil
}

// retireTokenWithState revalidates a captured lifecycle before applying its terminal state. retireTokenWithState 复核已捕获的生命周期后设置终端下线状态。
func (m *Manager) retireTokenWithState(ctx context.Context, tokenValue string, state TokenState) error {
	// Capture only the primary identity. Full details belong to the locked cleanup. 锁前只捕获主记录身份，完整详情留到锁内清理时读取。
	mapping, err := m.getTokenMapping(ctx, tokenValue)
	if err != nil {
		if isTokenInactiveError(err) {
			return nil
		}
		return err
	}

	// Preserve the dedicated timeout transition. Missing activity still allows explicit cleanup. 保留独立的超时下线流程，缺失活跃记录仍允许显式清理。
	if !mapping.revoked && m.checksActivity() {
		identity := loginIdentity{loginID: mapping.loginID, accessID: mapping.accessID}
		_, expired, err := m.checkLoginActivity(ctx, tokenValue, identity)
		if err != nil && !errors.Is(err, derror.ErrInvalidToken) {
			return err
		}
		if expired {
			expected := tokenRecord{TokenInfo: TokenInfo{LoginID: mapping.loginID}, AccessID: mapping.accessID}
			_, _, err = m.checkLoginAndGetRecordContext(ctx, tokenValue, checkLoginOptions{expectedRecord: &expected, tokenOnly: true})
			if err != nil && !errors.Is(err, derror.ErrInvalidToken) {
				if isTokenInactiveError(err) {
					return nil
				}
				return err
			}
		}
	}

	return m.processTerminalsIf(ctx, mapping.loginID, tokenValue, func(current *tokenRecord) bool {
		return current.LoginID == mapping.loginID && current.AccessID == mapping.accessID
	}, nil, state)
}
