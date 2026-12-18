// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
)

// handleConcurrency applies the login policy before adding a new terminal. handleConcurrency 在新增终端前执行登录策略。
func (m *Manager) handleConcurrency(ctx context.Context, sess *Session, device string, policy loginPolicy) (concurrencyResult, error) {
	if policy.isConcurrent {
		return m.enforceLoginLimit(ctx, sess, device, "", policy)
	}

	// An explicit empty device is a scope, not an account-wide wildcard. 显式空设备也是独立作用域，不代表整个账号。
	var target []string
	if m.config.ConcurrencyScope == config.ConcurrencyScopeDevice {
		target = []string{device}
	}
	if policy.replacedLoginExitMode == config.ReplacedLoginExitModeNewDevice {
		occupied, err := m.hasActiveTerminal(ctx, sess.TerminalInfos, sess, target...)
		if err != nil {
			return concurrencyResult{}, err
		}
		if occupied {
			return concurrencyResult{}, derror.ErrLoginLimitExceeded
		}
		return concurrencyResult{}, nil
	}

	// Only pruning can require a new Session; replacement preserves account data. 仅过期整理可能要求重建 Session，普通顶替保留账号数据。
	result, err := m.cleanConcurrencyScope(ctx, sess, device)
	if err != nil {
		return result, err
	}
	err = m.replaceLoginTerminals(ctx, sess, &result, target...)
	return result, err
}

// enforceLoginLimit reserves one slot for a new login or protects an existing shared token. enforceLoginLimit 为新登录预留一个名额，或保护已有共享 Token。
func (m *Manager) enforceLoginLimit(ctx context.Context, sess *Session, device, protectedToken string, policy loginPolicy) (concurrencyResult, error) {
	allowed := policy.maxLoginCount
	if allowed <= 0 {
		return concurrencyResult{}, nil
	}
	if protectedToken == "" {
		allowed--
	}

	// The whole list bounds every scope; an initial device count only needs to cross the limit. 总条数是各作用域的上界，首次设备计数超过阈值即可停止。
	if int64(len(sess.TerminalInfos)) <= allowed || m.concurrencyTerminalCount(sess, device, allowed) <= allowed {
		return concurrencyResult{}, nil
	}

	result, err := m.cleanConcurrencyScope(ctx, sess, device)
	if err != nil {
		return result, err
	}
	if protectedToken != "" && !sessionHasTerminalToken(sess, protectedToken) {
		return result, derror.ErrInvalidToken
	}

	// Only the post-pruning count must be exact. 只有整理后的计数需要精确值。
	excess := m.concurrencyTerminalCount(sess, device, -1) - allowed
	err = m.retireOverflowTerminals(ctx, sess, device, protectedToken, excess, policy.overflowLogoutMode, &result)
	return result, err
}

// retireOverflowTerminals retires oldest scoped entries and compacts completed removals once, including on error. retireOverflowTerminals 按旧到新下线作用域内条目，包括出错时也只压缩一次已完成的移除。
func (m *Manager) retireOverflowTerminals(ctx context.Context, sess *Session, device, protectedToken string, excess int64, mode config.LogoutMode, result *concurrencyResult) error {
	if excess <= 0 {
		return nil
	}
	terminals := sess.TerminalInfos
	read, kept := 0, 0
	defer func() {
		if read == kept {
			return
		}
		// Prefix-only eviction needs no tail copy; otherwise retain failed and unprocessed entries in order. 仅删除前缀时无需复制尾部；否则按顺序保留失败及尚未处理的条目。
		if kept == 0 {
			clear(terminals[:read])
			sess.TerminalInfos = terminals[read:]
			return
		}
		kept += copy(terminals[kept:], terminals[read:])
		clear(terminals[kept:])
		sess.TerminalInfos = terminals[:kept]
	}()

	for read < len(terminals) && excess > 0 {
		terminal := terminals[read]
		if (m.config.ConcurrencyScope != config.ConcurrencyScopeAccount && terminal.Device != device) ||
			(protectedToken != "" && terminal.Token == protectedToken) {
			terminals[kept] = terminal
			kept++
			read++
			continue
		}

		// Keep the index until cleanup succeeds, even if the retirement event is already recorded. 即使已记录下线事件，清理成功前仍保留索引。
		retired, err := m.retireConcurrencyTerminal(ctx, sess.LoginID, terminal, mode, result)
		if err != nil {
			return err
		}
		if retired {
			if err := m.cleanTokenMetadata(ctx, []string{terminal.Token}); err != nil {
				return err
			}
		}
		read++
		excess--
	}
	if excess > 0 {
		return derror.ErrLoginLimitExceeded
	}
	return nil
}

// concurrencyTerminalCount stops above a nonnegative threshold; a negative threshold requests the exact count. concurrencyTerminalCount 超过非负阈值后停止，负阈值表示精确计数。
func (m *Manager) concurrencyTerminalCount(sess *Session, device string, stopAbove int64) int64 {
	if m.config.ConcurrencyScope == config.ConcurrencyScopeAccount {
		return int64(len(sess.TerminalInfos))
	}
	var count int64
	for i := range sess.TerminalInfos {
		if sess.TerminalInfos[i].Device == device {
			count++
			if stopAbove >= 0 && count > stopAbove {
				break
			}
		}
	}
	return count
}

// cleanConcurrencyScope prunes only terminals that can affect this login policy. cleanConcurrencyScope 仅整理影响本次登录策略的终端。
func (m *Manager) cleanConcurrencyScope(ctx context.Context, sess *Session, device string) (concurrencyResult, error) {
	destroyed, expired, err := m.pruneExpiredTerminals(ctx, sess, func(terminal TerminalInfo) bool {
		return m.config.ConcurrencyScope == config.ConcurrencyScopeAccount || terminal.Device == device
	})
	result := concurrencyResult{destroyedSession: destroyed}
	for _, terminal := range expired {
		result.addTerminalEvent(terminal, TokenStateActiveTimeout)
	}
	return result, err
}

// addTerminalEvent queues a terminal change for dispatch after unlocking. addTerminalEvent 暂存终端状态变更，解锁后再派发。
func (result *concurrencyResult) addTerminalEvent(terminal TerminalInfo, state TokenState) {
	if result == nil || state == "" || terminal.Token == "" {
		return
	}
	result.terminalEvents = append(result.terminalEvents, terminalLifecycleEvent{terminal: terminal, state: state})
}

// tokenStateFromLogoutMode maps overflow handling mode to terminal state. tokenStateFromLogoutMode 将超限处理模式映射为终端状态。
func tokenStateFromLogoutMode(mode config.LogoutMode) TokenState {
	switch mode {
	case config.LogoutModeLogout:
		return TokenStateLogout
	case config.LogoutModeKickout:
		return TokenStateKickOut
	case config.LogoutModeReplaced:
		return TokenStateReplaced
	default:
		return ""
	}
}

// getTokenAndShare selects the latest eligible terminal matching every supplied device field. getTokenAndShare 复用符合所有已指定设备字段的最新有效终端。
func (m *Manager) getTokenAndShare(ctx context.Context, sess *Session, device, deviceID string, checks *terminalAliveCheckCache) (TerminalInfo, error) {
	// Return when no terminals exist 没有终端时直接返回。
	if sess == nil || len(sess.TerminalInfos) == 0 {
		return TerminalInfo{}, nil
	}

	var terminalInfo TerminalInfo
	var record *tokenRecord
	// Filter newest entries in place and stop at the first usable candidate. 就地筛选最新条目，找到可用候选即停止。
	for i := len(sess.TerminalInfos) - 1; i >= 0; i-- {
		candidate := sess.TerminalInfos[i]
		if device != "" && candidate.Device != device || deviceID != "" && candidate.DeviceID != deviceID {
			continue
		}
		candidateRecord, err := m.getTokenRecord(ctx, candidate.Token)
		if err != nil {
			if isTokenInactiveError(err) {
				continue
			}
			return TerminalInfo{}, err
		}
		alive, err := m.checkTerminalTokenAliveWithOptions(ctx, candidate.Token, candidateRecord, sess, checks, true, &candidate)
		if err != nil {
			return TerminalInfo{}, err
		}
		if alive {
			terminalInfo = candidate
			record = candidateRecord
			break
		}
	}
	if record == nil {
		return TerminalInfo{}, nil
	}

	// Resolve reused token expiration 解析复用 Token 过期时间。
	tokenInfo := &record.TokenInfo
	expiration := storageExpiration(tokenInfo.Timeout)

	// Renew session without shortening existing TTL 续期 session，避免缩短已有 TTL
	if err := m.renewSessionTTL(ctx, m.getSessionKey(tokenInfo.LoginID), expiration); err != nil {
		return TerminalInfo{}, err
	}

	// Reuse unchanged credential values and only adjust their lifetime; missing keys must not be recreated. 复用未变化的凭据值，仅调整有效期，不重建缺失键。
	if err := m.setStoredLifetime(ctx, m.getTokenDetailKey(record.AccessID), expiration); err != nil {
		return TerminalInfo{}, err
	}
	if err := m.setStoredLifetime(ctx, m.getTokenKey(terminalInfo.Token), expiration); err != nil {
		return TerminalInfo{}, err
	}
	if err := m.renewTokenExtra(ctx, record, expiration); err != nil {
		return TerminalInfo{}, err
	}

	// Shared login supersedes activity captured by older queued validation tasks. 共享登录取代旧校验任务捕获的活跃时间，避免后续回写倒退。
	m.cancelLoginMaintenance(terminalInfo.Token)

	// Renew or reset metadata 续期或重置元数据
	if m.config.RenewInterval > 0 {
		// Refresh renew marker 刷新续期标记。
		if err := m.setRenewMarker(ctx, terminalInfo.Token, expiration); err != nil {
			return TerminalInfo{}, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Set active timeout 设置最大不活跃时长
	if m.checksActivity() {
		// Refresh active marker 刷新活跃标记。
		if err := m.storage.Set(ctx, m.getActiveKey(terminalInfo.Token), encodeActiveValue(time.Now().Unix(), tokenInfo.ActiveTimeout), expiration); err != nil {
			return TerminalInfo{}, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Snapshot the terminal before limit enforcement compacts the slice. 限额处理压缩切片前按值保留终端信息。
	return terminalInfo, nil
}
