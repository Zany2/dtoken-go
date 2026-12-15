package engine

import (
	"context"

	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
)

// accessChange binds session mutation to its existing event contract. accessChange 将会话变更绑定到原有事件契约。
type accessChange struct {
	apply  func(*Session, ...string) []string // apply returns values actually changed. apply 返回实际变更值。
	event  listener.Event                     // event identifies permission or role changes. event 标识权限或角色变更。
	key    string                             // key identifies the changed values in event data. key 标识事件中的变更值。
	action string                             // action identifies addition or removal. action 标识新增或移除。
}

// hasAccessValues skips empty requests and leaves deduplication to the mutation itself. hasAccessValues 跳过空请求，交由具体增删操作一次去重。
func hasAccessValues(values []string) bool {
	for _, value := range values {
		if value != "" {
			return true
		}
	}
	return false
}

// mutateAccessByLoginID persists one account mutation and dispatches after unlocking. mutateAccessByLoginID 保存账号变更并在解锁后分发事件。
func (m *Manager) mutateAccessByLoginID(ctx context.Context, loginID string, values []string, change accessChange) error {
	if loginID == "" {
		return derror.ErrIDIsEmpty
	}

	if !hasAccessValues(values) {
		return nil
	}

	// Serialize writes for the resolved account. 串行化目标账号的写操作。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Load and mutate the current session. 加载并修改当前会话。
	sess, err := m.getSession(ctx, loginID)
	if err != nil {
		return err
	}
	changed := change.apply(sess, values...)
	if len(changed) == 0 {
		return nil
	}

	// Persist only actual changes before reporting them. 仅持久化实际变更，完成后再报告。
	if err = m.saveToStorage(ctx, m.getSessionKey(loginID), *sess); err != nil {
		return err
	}

	// Call listeners outside the account lock. 在账号锁外调用监听器。
	unlock()
	unlock = func() {}
	m.triggerAccessChange(change, changed, loginID, "", "", "")
	return nil
}

// mutateAccessByToken revalidates the token under its account lock before mutation. mutateAccessByToken 在账号锁内复核 Token 后执行变更。
func (m *Manager) mutateAccessByToken(ctx context.Context, tokenValue string, values []string, change accessChange) error {
	var changed []string
	var info *TokenInfo
	var submitMaintenance func()

	// Submit after unlock even if a component panics while saving the Session. 即使组件在保存 Session 时发生 panic，也在解锁后提交已预留的维护任务。
	defer func() {
		if submitMaintenance != nil {
			submitMaintenance()
		}
	}()

	err := m.withLockedLoginContext(ctx, tokenValue, func(sess *Session, record *tokenRecord) error {
		// Empty requests validate login without scheduling maintenance. 空请求只校验登录态，不安排维护。
		if !hasAccessValues(values) {
			return nil
		}

		// Another manager may have retired or reused the token during the Session read. 读取会话期间，其他 Manager 可能已注销或复用该 Token。
		changed = change.apply(sess, values...)
		if len(changed) != 0 {
			matched, err := m.tokenRecordStillMatches(ctx, tokenValue, record)
			if err != nil {
				return err
			}
			if !matched {
				return derror.ErrInvalidToken
			}
		}

		// Nonempty requests count as activity even when the values already match. 非空请求即使未改变数据也计入活跃。
		submitMaintenance = m.prepareLoginMaintenance(tokenValue, record.loginIdentity(), m.resolveActiveTimeoutFromSeconds(record.ActiveTimeout))
		if len(changed) == 0 {
			return nil
		}
		info = &record.TokenInfo
		return m.saveToStorage(ctx, m.getSessionKey(sess.LoginID), *sess)
	})

	if err != nil || len(changed) == 0 {
		return err
	}
	m.triggerAccessChange(change, changed, info.LoginID, info.Device, info.DeviceID, tokenValue)
	return nil
}

// triggerAccessChange builds the change payload only when an observer needs it. triggerAccessChange 仅在有观察需求时构造变更事件参数。
func (m *Manager) triggerAccessChange(change accessChange, changed []string, loginID, device, deviceID, token string) {
	if m.eventManager == nil || !m.eventManager.NeedsDispatch(change.event) {
		return
	}
	m.triggerEvent(change.event, loginID, device, deviceID, token, map[string]any{
		change.key:              changed,
		listener.ExtraKeyAction: change.action,
	})
}
