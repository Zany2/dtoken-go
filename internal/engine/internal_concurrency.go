// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
)

// handleConcurrency handles login concurrency strategy. handleConcurrency 处理登录并发策略。
func (m *Manager) handleConcurrency(
	ctx context.Context,
	sess *Session,
	loginID, device, deviceID string,
	policy loginPolicy,
) (concurrencyResult, error) {
	var result concurrencyResult

	// Handle non-concurrent login 处理不允许并发登录。
	if !policy.isConcurrent {
		// Reject new device when configured 配置为拒绝新设备时直接校验。
		if policy.replacedLoginExitMode == config.ReplacedLoginExitModeNewDevice {
			// Filter the original list during the short-circuit check instead of copying device entries. 在短路检查中筛选原列表，不复制设备条目。
			var terminals []TerminalInfo
			var targetDevice []string
			if m.config.ConcurrencyScope == config.ConcurrencyScopeAccount {
				terminals = sess.TerminalInfos
			} else if m.config.ConcurrencyScope == config.ConcurrencyScopeDevice {
				terminals = sess.TerminalInfos
				targetDevice = []string{device}
			}

			// Check active terminal 检查是否存在活跃终端。
			hasActiveTerminal, activeErr := m.hasActiveTerminal(ctx, terminals, sess, targetDevice...)
			if activeErr != nil {
				return result, activeErr
			}

			// Reject login when active terminal exists 存在活跃终端时拒绝登录。
			if hasActiveTerminal {
				return result, derror.ErrLoginLimitExceeded
			}

			// Allow login when no active terminal 无活跃终端时允许继续登录。
			return result, nil
		}

		// Replace existing terminals within the configured scope when concurrency is disabled. 禁止并发登录时，按配置作用域顶替已有终端。
		var err error
		result, err = m.cleanConcurrencyScope(ctx, sess, device)
		if err != nil {
			return result, err
		}
		if m.config.ConcurrencyScope == config.ConcurrencyScopeAccount {
			destroyedByReplace, removed, err := m.removeTerminalInfosAndTokens(ctx, sess, config.LogoutModeReplaced)
			addTerminalLifecycleEvents(&result, removed, TokenStateReplaced)
			if err != nil {
				return result, err
			} else {
				result.destroyedSession = result.destroyedSession || destroyedByReplace
			}
		} else if m.config.ConcurrencyScope == config.ConcurrencyScopeDevice {
			destroyedByReplace, removed, err := m.removeTerminalInfosAndTokens(ctx, sess, config.LogoutModeReplaced, device)
			addTerminalLifecycleEvents(&result, removed, TokenStateReplaced)
			if err != nil {
				return result, err
			} else {
				result.destroyedSession = result.destroyedSession || destroyedByReplace
			}
		}
		result.handled = true
		return result, nil
	}

	// Try token sharing when enabled 开启共享时尝试复用 Token。
	if policy.isShare {
		// Try token sharing reuse only within the same device dimension. 仅在相同设备维度内尝试复用 Token。
		token, shareErr := m.getTokenAndShare(ctx, sess, device, deviceID)
		if shareErr != nil {
			return result, shareErr
		}
		if token != "" {
			limitResult, limitErr := m.enforceSharedLoginLimit(ctx, sess, token, policy)
			result.terminalEvents = append(result.terminalEvents, limitResult.terminalEvents...)
			if limitErr != nil {
				return result, limitErr
			}
			result.reuseToken = token
			result.handled = true
			return result, nil
		}
	}

	// Verify live slots only when the recorded count can reach the limit. 仅在记录数量可能触达上限时核实有效名额。
	if policy.maxLoginCount <= 0 || m.concurrencyTerminalCount(sess, device) < policy.maxLoginCount {
		return result, nil
	}
	var err error
	result, err = m.cleanConcurrencyScope(ctx, sess, device)
	if err != nil {
		return result, err
	}

	// Reserve one slot for the new terminal after pruning. 整理后为新终端腾出一个名额。
	if m.config.ConcurrencyScope == config.ConcurrencyScopeAccount || m.config.ConcurrencyScope == config.ConcurrencyScopeDevice {
		excess := m.concurrencyTerminalCount(sess, device) - policy.maxLoginCount + 1
		if excess > 0 {
			err = m.retireOverflowTerminals(ctx, sess, device, "", excess, policy.overflowLogoutMode, &result)
			if err != nil {
				return result, err
			}
			result.handled = true
		}
	}

	// No concurrency action needed 无需并发处理。
	return result, nil
}

// enforceSharedLoginLimit retains the shared terminal and retires the oldest other terminals above the limit. enforceSharedLoginLimit 保留共享终端并按旧到新淘汰超额的其他终端。
func (m *Manager) enforceSharedLoginLimit(ctx context.Context, sess *Session, token string, policy loginPolicy) (concurrencyResult, error) {
	var result concurrencyResult
	var shared *TerminalInfo
	for i := range sess.TerminalInfos {
		if sess.TerminalInfos[i].Token == token {
			shared = &sess.TerminalInfos[i]
			break
		}
	}
	if shared == nil {
		return result, derror.ErrInvalidToken
	}
	if policy.maxLoginCount <= 0 {
		return result, nil
	}
	device := shared.Device
	if m.concurrencyTerminalCount(sess, device) <= policy.maxLoginCount {
		return result, nil
	}
	var err error
	result, err = m.cleanConcurrencyScope(ctx, sess, device)
	if err != nil {
		return result, err
	}
	if !sessionHasTerminalToken(sess, token) {
		return result, derror.ErrInvalidToken
	}

	// Sharing adds no terminal and must retain the token returned by this login. 共享不新增终端，且必须保留本次登录返回的 Token。
	excess := m.concurrencyTerminalCount(sess, device) - policy.maxLoginCount
	err = m.retireOverflowTerminals(ctx, sess, device, token, excess, policy.overflowLogoutMode, &result)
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

	state := tokenStateFromLogoutMode(mode)
	for read < len(terminals) && excess > 0 {
		terminal := terminals[read]
		if (m.config.ConcurrencyScope != config.ConcurrencyScopeAccount && terminal.Device != device) ||
			(protectedToken != "" && terminal.Token == protectedToken) {
			terminals[kept] = terminal
			kept++
			read++
			continue
		}

		// Advance only after retirement succeeds so errors retain this entry and the remaining tail. 下线成功后才前进，出错时保留当前条目与剩余尾部。
		retired, err := m.retireConcurrencyTerminal(ctx, sess.LoginID, terminal, mode)
		if err != nil {
			return err
		}
		addTerminalLifecycleEvents(result, []TerminalInfo{retired}, state)
		read++
		excess--
	}
	if excess > 0 && protectedToken == "" {
		return derror.ErrLoginLimitExceeded
	}
	return nil
}

// concurrencyTerminalCount counts recorded slots without probing token storage. concurrencyTerminalCount 统计作用域内的记录名额，不探测 Token 存储。
func (m *Manager) concurrencyTerminalCount(sess *Session, device string) int64 {
	if m.config.ConcurrencyScope == config.ConcurrencyScopeAccount {
		return int64(len(sess.TerminalInfos))
	}
	var count int64
	for _, terminal := range sess.TerminalInfos {
		if terminal.Device == device {
			count++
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
	addTerminalLifecycleEvents(&result, expired, TokenStateActiveTimeout)
	return result, err
}

// addTerminalLifecycleEvents appends terminal state changes to a concurrency result. addTerminalLifecycleEvents 向并发结果追加终端状态事件。
func addTerminalLifecycleEvents(result *concurrencyResult, terminals []TerminalInfo, state TokenState) {
	if result == nil || state == "" {
		return
	}
	for _, terminal := range terminals {
		if terminal.Token == "" {
			continue
		}
		result.terminalEvents = append(result.terminalEvents, terminalLifecycleEvent{terminal: terminal, state: state})
	}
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

// getTokenAndShare retrieves and shares a token within one device dimension. getTokenAndShare 在同一设备维度内获取并共享 token。
func (m *Manager) getTokenAndShare(ctx context.Context, sess *Session, device, deviceID string) (string, error) {
	// Return when no terminals exist 没有终端时直接返回。
	if sess == nil || len(sess.TerminalInfos) == 0 {
		return "", nil
	}

	var terminalInfo TerminalInfo
	var tokenInfo *TokenInfo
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
			return "", err
		}
		candidateInfo := &candidateRecord.TokenInfo

		// Require the session terminal and token mapping to describe the same lifecycle. 要求 Session 终端与 Token 映射描述同一生命周期。
		if candidateRecord.Revoked || !terminalMatchesTokenRecord(sess.LoginID, candidate, candidateRecord) {
			continue
		}

		alive, err := m.checkTerminalTokenAliveWithOptions(ctx, candidate.Token, candidateRecord, sess, nil, true, &candidate)
		if err != nil {
			return "", err
		}
		if alive {
			terminalInfo = candidate
			tokenInfo = candidateInfo
			record = candidateRecord
			break
		}
	}
	if terminalInfo.Token == "" {
		return "", nil
	}

	// Resolve reused token expiration 解析复用 Token 过期时间。
	expiration := m.resolveTokenExpiration(tokenInfo)

	// Renew session without shortening existing TTL 续期 session，避免缩短已有 TTL
	if err := m.renewSessionTTL(ctx, m.getSessionKey(tokenInfo.LoginID), expiration); err != nil {
		return "", err
	}

	// Reuse unchanged credential values and only adjust their lifetime; missing keys must not be recreated. 复用未变化的凭据值，仅调整有效期，不重建缺失键。
	if err := m.setStoredLifetime(ctx, m.getTokenDetailKey(record.AccessID), expiration); err != nil {
		return "", err
	}
	if err := m.setStoredLifetime(ctx, m.getTokenKey(terminalInfo.Token), expiration); err != nil {
		return "", err
	}
	if err := m.renewTokenExtra(ctx, record, expiration); err != nil {
		return "", err
	}

	// Shared login supersedes activity captured by older queued validation tasks. 共享登录取代旧校验任务捕获的活跃时间，避免后续回写倒退。
	m.cancelLoginMaintenance(terminalInfo.Token)

	// Renew or reset metadata 续期或重置元数据
	if m.config.RenewInterval > 0 {
		// Refresh renew marker 刷新续期标记。
		if err := m.setRenewMarker(ctx, terminalInfo.Token, expiration); err != nil {
			return "", fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Set active timeout 设置最大不活跃时长
	if m.checksActivity() {
		// Refresh active marker 刷新活跃标记。
		if err := m.storage.Set(ctx, m.getActiveKey(terminalInfo.Token), encodeActiveValue(time.Now().Unix(), tokenInfo.ActiveTimeout), expiration); err != nil {
			return "", fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
	}

	// Return reused token 返回复用 Token。
	return terminalInfo.Token, nil
}
