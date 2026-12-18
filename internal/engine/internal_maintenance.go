package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// loginIdentity binds maintenance to one account and login lifecycle without retaining credential details. loginIdentity 仅用账号和登录批次绑定维护任务，不保留凭据详情。
type loginIdentity struct {
	loginID  string // loginID selects account write coordination. loginID 选择账号写入协调锁。
	accessID string // accessID distinguishes reuse of the same token text. accessID 区分同值 Token 的不同登录。
}

// loginIdentity captures only the identity of a live record. loginIdentity 仅捕获未撤销记录的身份。
func (record *tokenRecord) loginIdentity() loginIdentity {
	if record == nil || record.Revoked {
		return loginIdentity{}
	}
	return loginIdentity{loginID: record.LoginID, accessID: record.AccessID}
}

// matches checks identity without depending on mutable timeouts or extension data. matches 比较身份，不依赖可变超时或扩展数据。
func (identity loginIdentity) matches(current loginIdentity) bool {
	return identity.loginID != "" && identity.accessID != "" && identity == current
}

// loginRenewal distinguishes activity-only fallback, automatic renewal and explicit renewal. loginRenewal 区分仅刷新活跃的回退、自动续期和显式续期。
type loginRenewal uint8

// Renewal policies are internal task choices, not additional configuration. 续期策略仅用于内部任务，不增加配置项。
const (
	renewalNone   loginRenewal = iota // renewalNone refreshes activity without extending the credential. renewalNone 只更新活跃时间，不延长凭据有效期。
	renewalAuto                       // renewalAuto checks threshold and interval before renewing. renewalAuto 检查阈值和间隔后续期。
	renewalForced                     // renewalForced renews an explicitly checked login. renewalForced 为显式校验的登录续期。
)

// writeLoginActivityLocked drains pending activity; nil expiration preserves TTL and a non-nil value applies the renewed lifetime. writeLoginActivityLocked 写入待处理活跃时间；nil 有效期保留 TTL，非 nil 则采用续期后的有效期。
func (m *Manager) writeLoginActivityLocked(ctx context.Context, token string, generation uint64, timeout, minimumAt int64, expiration *time.Duration) error {
	for {
		at, current := m.getLoginMaintenanceActiveAt(token, generation)
		if !current || at <= 0 {
			return nil
		}
		at = max(at, minimumAt)
		value := encodeActiveValue(at, timeout)
		var err error
		if expiration != nil {
			err = m.storage.Set(ctx, m.getActiveKey(token), value, *expiration)
		} else {
			err = m.updateStoredValue(ctx, m.getActiveKey(token), value)
		}
		if err != nil {
			return err
		}
		if m.finishLoginMaintenanceActiveWrite(token, generation, at) {
			return nil
		}
	}
}

// setRenewMarker bounds the throttle by the token's renewed lifetime. setRenewMarker 根据 Token 本次有效期限制续期节流间隔。
func (m *Manager) setRenewMarker(ctx context.Context, tokenValue string, expiration time.Duration) error {
	if m.config.RenewInterval <= 0 {
		return nil
	}
	interval := secondsToDuration(m.config.RenewInterval)
	if expiration > 0 && interval >= expiration {
		interval = expiration / 2
	}

	// A zero duration would create a permanent marker on some backends. 零时长在部分存储中会创建永久标记。
	if interval <= 0 {
		return m.storage.Delete(ctx, m.getRenewKey(tokenValue))
	}
	return m.storage.Set(ctx, m.getRenewKey(tokenValue), time.Now().Unix(), interval)
}

// managerMaintenance owns coalesced work for token lifecycle generations. managerMaintenance 持有按 Token 生命周期合并的维护任务。
type managerMaintenance struct {
	maintenanceMu  sync.Mutex                       // maintenanceMu protects in-flight login maintenance tasks. maintenanceMu 保护执行中的登录维护任务。
	maintenanceSeq uint64                           // maintenanceSeq identifies token maintenance generations. maintenanceSeq 标识 Token 维护任务代次。
	maintenance    map[string]loginMaintenanceState // maintenance coalesces login maintenance by token. maintenance 按 Token 合并登录维护任务。
}

// loginMaintenanceState tracks one token maintenance generation and its latest activity. loginMaintenanceState 跟踪 Token 维护任务代次及最新活跃时间。
type loginMaintenanceState struct {
	generation uint64        // generation identifies the token lifecycle task. generation 标识 Token 生命周期任务。
	activeAt   int64         // activeAt stores the latest validation timestamp. activeAt 存储最近一次校验时间戳。
	identity   loginIdentity // identity binds merged activity to the checked lifecycle. identity 将合并的活跃时间绑定到已校验生命周期。
}

// pendingLoginActiveAt snapshots accepted activity before reading storage, so worker completion cannot hide it. pendingLoginActiveAt 在读取存储前快照已接受的活跃时间，避免任务完成后丢失该时间。
func (m *Manager) pendingLoginActiveAt(tokenValue string, identity loginIdentity) int64 {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	state, exists := m.maintenance[tokenValue]
	if !exists || !identity.matches(state.identity) {
		return 0
	}
	return state.activeAt
}

// beginLoginMaintenance reserves or replaces one in-flight maintenance generation for a token. beginLoginMaintenance 为 Token 登记或替换一个执行中的维护任务代次。
func (m *Manager) beginLoginMaintenance(tokenValue string, identity loginIdentity, activeAt int64, replace bool) (uint64, bool) {
	if tokenValue == "" || identity.loginID == "" || identity.accessID == "" || m.closed.Load() {
		return 0, false
	}

	// Coalesce concurrent maintenance requests for the same token. 合并同一 Token 的并发维护请求。
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	if state, exists := m.maintenance[tokenValue]; exists && !replace {
		// Never merge activity across token lifecycles. 不合并其他 Token 生命周期的活跃时间。
		if !identity.matches(state.identity) {
			return 0, false
		}

		// Preserve the latest request activity while sharing the existing task. 复用已有任务时保留最近一次请求活跃时间。
		if activeAt > state.activeAt {
			state.activeAt = activeAt
			m.maintenance[tokenValue] = state
		}
		return 0, false
	}
	if m.maintenance == nil {
		m.maintenance = make(map[string]loginMaintenanceState)
	}
	m.maintenanceSeq++
	generation := m.maintenanceSeq
	m.maintenance[tokenValue] = loginMaintenanceState{generation: generation, activeAt: activeAt, identity: identity}
	return generation, true
}

// isLoginMaintenanceCurrent reports whether a token task still owns its generation. isLoginMaintenanceCurrent 判断 Token 维护任务是否仍持有当前代次。
func (m *Manager) isLoginMaintenanceCurrent(tokenValue string, generation uint64) bool {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	state, exists := m.maintenance[tokenValue]
	return exists && generation != 0 && state.generation == generation
}

// getLoginMaintenanceActiveAt returns the latest activity owned by a task generation. getLoginMaintenanceActiveAt 返回任务代次持有的最新活跃时间。
func (m *Manager) getLoginMaintenanceActiveAt(tokenValue string, generation uint64) (int64, bool) {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	state, exists := m.maintenance[tokenValue]
	if !exists || generation == 0 || state.generation != generation {
		return 0, false
	}
	return state.activeAt, true
}

// finishLoginMaintenanceActiveWrite completes activity already covered by storage, including unchanged timestamps. finishLoginMaintenanceActiveWrite 完成存储时间已覆盖的活跃维护，包括时间戳未变化的情况。
func (m *Manager) finishLoginMaintenanceActiveWrite(tokenValue string, generation uint64, writtenAt int64) bool {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	state, exists := m.maintenance[tokenValue]
	if !exists || generation == 0 || state.generation != generation {
		return true
	}
	if state.activeAt > writtenAt {
		return false
	}

	// Delete atomically with the stable check so a later request creates a new task. 与稳定性检查原子删除，使后续请求能够创建新任务。
	delete(m.maintenance, tokenValue)
	return true
}

// finishLoginMaintenance releases a completed token maintenance generation. finishLoginMaintenance 释放已完成的 Token 维护任务代次。
func (m *Manager) finishLoginMaintenance(tokenValue string, generation uint64) {
	m.maintenanceMu.Lock()
	defer m.maintenanceMu.Unlock()
	if state, exists := m.maintenance[tokenValue]; exists && state.generation == generation {
		delete(m.maintenance, tokenValue)
	}
}

// cancelLoginMaintenance invalidates pending maintenance for a token lifecycle. cancelLoginMaintenance 使 Token 当前生命周期的待执行维护任务失效。
func (m *Manager) cancelLoginMaintenance(tokenValue string) {
	if tokenValue == "" {
		return
	}
	m.maintenanceMu.Lock()
	delete(m.maintenance, tokenValue)
	m.maintenanceMu.Unlock()
}

// submitLoginMaintenance schedules renewal and active refresh after validation. submitLoginMaintenance 在校验成功后调度续期和活跃刷新。
func (m *Manager) submitLoginMaintenance(tokenValue string, identity loginIdentity, activeTimeout int64) {
	if submit := m.prepareLoginMaintenance(tokenValue, identity, activeTimeout); submit != nil {
		submit()
	}
}

// prepareLoginMaintenance reserves maintenance now and returns submission for use after unlocking. prepareLoginMaintenance 立即预留维护任务，返回供解锁后调用的提交函数。
func (m *Manager) prepareLoginMaintenance(tokenValue string, identity loginIdentity, activeTimeout int64) func() {
	if tokenValue == "" || identity.loginID == "" || identity.accessID == "" {
		return nil
	}

	// Decide admission from configuration only; storage eligibility checks belong to the worker. 仅按配置决定任务接收，存储资格检查交给工作线程。
	checkRenew := m.config.AutoRenew && m.config.Timeout > 0
	if !checkRenew && activeTimeout <= 0 {
		return nil
	}

	// Record request time instead of worker execution time for active-timeout semantics. 记录请求时间而非工作线程执行时间，以保持活跃超时语义准确。
	activeAt := int64(0)
	if activeTimeout > 0 {
		activeAt = time.Now().Unix()
	}

	// Reserve one task before storage checks so concurrent requests do not repeat maintenance reads. 存储检查前登记唯一任务，避免并发请求重复执行维护读取。
	generation, reserved := m.beginLoginMaintenance(tokenValue, identity, activeAt, false)
	if !reserved {
		return nil
	}

	return func() {
		var fallback func()
		if activeTimeout > 0 {
			fallback = func() {
				defer m.finishLoginMaintenance(tokenValue, generation)
				m.runLoginMaintenance(tokenValue, identity, generation, renewalNone, true)
			}
		}
		accepted := m.submitAsync("check login maintenance", func() {
			defer m.finishLoginMaintenance(tokenValue, generation)
			m.runLoginMaintenance(tokenValue, identity, generation, renewalAuto, activeTimeout > 0)
		}, fallback)
		if !accepted {
			m.finishLoginMaintenance(tokenValue, generation)
		}
	}
}

// runLoginMaintenance renews token timeout and active state using one checked context. runLoginMaintenance 使用一次校验上下文续期 Token 和活跃状态。
func (m *Manager) runLoginMaintenance(tokenValue string, identity loginIdentity, generation uint64, renewal loginRenewal, refreshActive bool) {
	// Reject a task invalidated before worker execution. 拒绝在线程执行前已失效的任务。
	if identity.loginID == "" || !m.isLoginMaintenanceCurrent(tokenValue, generation) {
		return
	}

	bg := context.Background()
	loginID := identity.loginID
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Recheck the generation after waiting for account lifecycle writes. 等待账号生命周期写操作后再次校验任务代次。
	if !m.isLoginMaintenanceCurrent(tokenValue, generation) {
		return
	}

	// Check eligibility before loading full records; idle tokens need no further maintenance reads. 加载完整记录前检查续期条件，无需维护的 Token 不再继续读取。
	renew := renewal == renewalForced || renewal == renewalAuto && m.isAutoRenewDue(bg, tokenValue)
	if !renew {
		if refreshActive {
			m.refreshLoginActivityLocked(bg, tokenValue, identity, generation)
		}
		return
	}

	// Reload token identity so a stale task cannot maintain a reused token. 重新加载 Token 身份，避免旧任务维护被复用的 Token。
	latestRecord, err := m.getTokenRecord(bg, tokenValue)
	if err != nil || latestRecord.Revoked || !identity.matches(latestRecord.loginIdentity()) {
		// Optional renewal metadata must not suppress accepted activity; the light path rechecks ownership. 可选续期详情不可阻止已接受的活跃更新，轻量路径会重新核对归属。
		if refreshActive {
			m.refreshLoginActivityLocked(bg, tokenValue, identity, generation)
		}
		return
	}
	latestTokenInfo := &latestRecord.TokenInfo

	// Queue delay can exceed the inactivity window. Even disabled dynamic policies require a valid record. 排队可能超过活跃窗口，动态禁用策略也必须有有效记录。
	var storedAt, override int64
	if m.checksActivity() {
		storedAt, override, err = m.getLoginActivity(bg, tokenValue)
		if err != nil {
			return
		}
		timeout := m.resolveActiveTimeoutFromSeconds(override)
		if refreshActive != (timeout > 0) {
			return
		}
		if refreshActive && loginActivityExpired(storedAt, m.pendingLoginActiveAt(tokenValue, identity), timeout) {
			return
		}
	}

	// Restrictions block renewal, not activity already accepted by a login-only check. 封禁阻止续期，但不阻止纯登录检查已接受的活跃更新。
	renewed := m.checkLoginDisableState(bg, loginID, latestTokenInfo.Device, latestTokenInfo.DeviceID) == nil &&
		m.renewTokenAndSessionLocked(bg, tokenValue, latestRecord, false)

	// Activity policy records must live as long as the renewed primary key, including disabled policies. 活跃策略记录须与续期后的主键同寿命，包括禁用策略。
	if m.checksActivity() {
		if refreshActive {
			var expiration *time.Duration
			if renewed {
				ttl := storageExpiration(latestTokenInfo.Timeout)
				expiration = &ttl
			}
			if err := m.writeLoginActivityLocked(bg, tokenValue, generation, override, storedAt, expiration); err != nil {
				m.logger.Errorf("manager.runLoginMaintenance: failed to update activity, error=%v", err)
				return
			}
		} else if renewed {
			if err := m.setStoredLifetime(bg, m.getActiveKey(tokenValue), storageExpiration(latestTokenInfo.Timeout)); err != nil {
				m.logger.Errorf("manager.runLoginMaintenance: failed to renew activity policy, error=%v", err)
				return
			}
		}
	}

	// Release the account lock before publishing the renewal event. 发布续期事件前释放账号锁。
	unlock()
	unlock = func() {}
	if renewed {
		// This worker is already tracked; resubmission can deadlock a full pool or lose the event during shutdown. 当前任务已被跟踪，再次提交可能使满载协程池死锁或在关闭期间丢失事件。
		m.triggerEventWithDispatch(listener.EventRenew, loginID, latestTokenInfo.Device, latestTokenInfo.DeviceID, tokenValue, nil, false)
	}
}

// isAutoRenewDue reports whether a token currently meets auto-renew conditions. isAutoRenewDue 判断 Token 当前是否满足自动续期条件。
func (m *Manager) isAutoRenewDue(ctx context.Context, tokenValue string) bool {
	if !m.config.AutoRenew || m.config.Timeout <= 0 {
		return false
	}

	// Require a positive limited TTL before applying threshold and interval rules. 仅对剩余时间为正的有限期 Token 应用阈值与间隔规则。
	ttl, err := m.storage.TTL(ctx, m.getTokenKey(tokenValue))
	if err != nil || ttl <= 0 {
		return false
	}
	if m.config.RenewMaxRefresh > 0 && ttl > secondsToDuration(m.config.RenewMaxRefresh) {
		return false
	}

	if m.config.RenewInterval <= 0 {
		return true
	}

	// A failed marker lookup cannot confirm the interval has elapsed. 标记查询失败时无法确认续期间隔已过。
	absent, err := m.storedKeyAbsent(ctx, m.getRenewKey(tokenValue))
	return err == nil && absent
}

// submitInactiveCleanup defers session, refresh and event work without delaying an invalid result. submitInactiveCleanup 延后会话、刷新凭据及事件处理，不阻塞无效结果返回。
func (m *Manager) submitInactiveCleanup(token string, identity loginIdentity) {
	generation, reserved := m.beginLoginMaintenance(token, identity, 0, false)
	if !reserved {
		return
	}
	if !m.submitAsync("inactive token cleanup", func() {
		defer m.finishLoginMaintenance(token, generation)
		if !m.isLoginMaintenanceCurrent(token, generation) {
			return
		}
		bg := context.Background()
		unlock := m.lockLoginWrite(identity.loginID)
		defer func() { unlock() }()
		if !m.isLoginMaintenanceCurrent(token, generation) {
			return
		}

		// Recheck activity and ownership before cleanup; a missing Session does not revive credentials. 清理前重新检查活跃时间和归属，缺失 Session 不会恢复凭据。
		expected := tokenRecord{TokenInfo: TokenInfo{LoginID: identity.loginID}, AccessID: identity.accessID}
		record, _, expired, err := m.inspectLoginToken(bg, token, &expected, false)
		if err != nil {
			return
		}
		if !expired {
			// A valid request may have merged into this task after another writer refreshed activity. 其他写入方刷新活跃时间后，有效请求可能已合并到本任务。
			m.refreshLoginActivityLocked(bg, token, identity, generation)
			return
		}
		sess, err := m.getSession(bg, record.LoginID)
		if err != nil && !errors.Is(err, derror.ErrSessionNotFound) {
			m.logger.Errorf("manager.submitInactiveCleanup: failed to read session, error=%v", err)
			return
		}
		attached, transitioned, err := m.markActiveTimeoutLocked(bg, record.LoginID, token, sess, record)
		if err != nil {
			m.logger.Errorf("manager.submitInactiveCleanup: failed to retire credential, error=%v", err)
			return
		}
		unlock()
		unlock = func() {}
		if !transitioned {
			return
		}

		// Already running as tracked work; dispatch directly after releasing the account lock. 已作为受跟踪任务执行，释放账号锁后直接分发事件。
		m.triggerActiveTimeoutEvents(record.LoginID, record.Device, record.DeviceID, token, attached && sess != nil && len(sess.TerminalInfos) == 0, false)
	}) {
		m.finishLoginMaintenance(token, generation)
	}
}

// refreshLoginActivityLocked updates accepted activity without reading credential details or extending TTL. refreshLoginActivityLocked 无需读取凭据详情即可更新已接受的活跃时间，不延长 TTL。
func (m *Manager) refreshLoginActivityLocked(ctx context.Context, token string, identity loginIdentity, generation uint64) {
	mapping, err := m.getTokenMapping(ctx, token)
	if err != nil || mapping.revoked || mapping.accessID != identity.accessID || mapping.loginID != identity.loginID || !m.checksActivity() {
		return
	}
	storedAt, override, err := m.getLoginActivity(ctx, token)
	if err != nil || m.resolveActiveTimeoutFromSeconds(override) <= 0 {
		return
	}

	// Complete unchanged activity atomically with the merge check; later requests reserve a new task. 原子检查合并状态并结束未变化的活跃维护，后续请求会预留新任务。
	if m.finishLoginMaintenanceActiveWrite(token, generation, storedAt) {
		return
	}

	if err := m.writeLoginActivityLocked(ctx, token, generation, override, storedAt, nil); err != nil {
		m.logger.Errorf("manager.refreshLoginActivityLocked: failed to update activity, error=%v", err)
	}
}
