// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"slices"
	"time"

	listener "github.com/Zany2/dtoken-go/event"
)

// triggerActiveTimeoutEvents publishes a completed timeout after unlocking, preserving event order and dispatch mode. triggerActiveTimeoutEvents 解锁后发布已完成的超时事件，保留事件顺序及分发方式。
func (m *Manager) triggerActiveTimeoutEvents(loginID, device, deviceID, token string, destroyed, async bool) {
	if destroyed {
		m.triggerEventWithDispatch(listener.EventDestroySession, loginID, "", "", "", nil, async)
	}
	m.triggerEventWithDispatch(listener.EventActiveTimeout, loginID, device, deviceID, token, nil, async)
}

// triggerEvent triggers an event through the event manager. triggerEvent 通过事件管理器触发事件。
func (m *Manager) triggerEvent(event listener.Event, loginID, device, deviceID, token string, extra map[string]any) {
	if m.eventManager == nil {
		return
	}
	m.triggerEventWithDispatch(event, loginID, device, deviceID, token, extra, m.config.AsyncEvent)
}

// triggerEventWithDispatch lets an already tracked worker deliver its event without another pool submission. triggerEventWithDispatch 允许已跟踪的工作任务直接分发事件，避免再次提交协程池。
func (m *Manager) triggerEventWithDispatch(event listener.Event, loginID, device, deviceID, token string, extra map[string]any, async bool) {
	// Skip payload cloning and scheduling when no enabled observer needs this event. 没有启用的观察需求时跳过载荷复制及调度。
	if m.eventManager == nil || !m.eventManager.NeedsDispatch(event) {
		return
	}

	// Build event payload 构建事件载荷
	eventData := &listener.EventData{
		Event:     event,
		AuthType:  m.config.AuthType,
		LoginID:   loginID,
		Device:    device,
		DeviceID:  deviceID,
		Token:     token,
		Extra:     extra,
		Timestamp: time.Now().Unix(),
	}

	if async {
		// Only queued dispatch needs an early snapshot. Trigger takes its own copy before calling filters or listeners. 只有排队分发需要提前快照，Trigger 在执行过滤器或监听器前会自行复制。
		eventData.Extra = cloneEventExtra(extra)
		m.submitAsync("triggerEvent", func() {
			// Trigger event in async task 在异步任务中触发事件。
			m.eventManager.Trigger(eventData)
		}, func() {
			m.eventManager.TriggerSync(eventData)
		})
		return
	}

	// Dispatch event synchronously 同步分发事件
	m.eventManager.Trigger(eventData)
}

// triggerSharedLoginEvent reports the reused terminal identity instead of optional request filters. triggerSharedLoginEvent 使用复用终端的身份发布事件，而非请求中的可选筛选字段。
func (m *Manager) triggerSharedLoginEvent(terminal TerminalInfo) {
	m.triggerEvent(listener.EventLogin, terminal.LoginID, terminal.Device, terminal.DeviceID, terminal.Token, map[string]any{
		listener.ExtraKeyShared: true,
	})
}

// cloneEventExtra snapshots mutable built-in event payloads before async submission. cloneEventExtra 在异步提交前快照内置的可变事件载荷。
func cloneEventExtra(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}

	cloned := make(map[string]any, len(extra))
	for key, value := range extra {
		if values, ok := value.([]string); ok {
			cloned[key] = slices.Clone(values)
			continue
		}
		cloned[key] = value
	}
	return cloned
}

// terminalEvent maps each retirement cause to the same event for direct and login-triggered operations. terminalEvent 为直接下线和登录触发的下线统一映射事件。
func terminalEvent(state TokenState) listener.Event {
	switch state {
	case TokenStateLogout:
		return listener.EventLogout
	case TokenStateKickOut:
		return listener.EventKickout
	case TokenStateReplaced:
		return listener.EventReplace
	case TokenStateActiveTimeout:
		return listener.EventActiveTimeout
	default:
		return ""
	}
}

// triggerTerminalLifecycleEvents emits terminal events after account writes are unlocked. triggerTerminalLifecycleEvents 在账号写锁释放后触发终端生命周期事件。
func (m *Manager) triggerTerminalLifecycleEvents(loginID string, events []terminalLifecycleEvent) {
	for _, lifecycleEvent := range events {
		event := terminalEvent(lifecycleEvent.state)
		if event == "" {
			continue
		}

		terminal := lifecycleEvent.terminal
		m.triggerEvent(event, loginID, terminal.Device, terminal.DeviceID, terminal.Token, nil)
	}
}

// Emit publishes capability events only while the manager is open. Emit 仅在 Manager 未关闭时发布独立能力事件。
func (m *Manager) Emit(event listener.Event, loginID, device, deviceID, token string, extra map[string]any) {
	if m.IsClosed() {
		return
	}
	m.triggerEvent(event, loginID, device, deviceID, token, extra)
}
