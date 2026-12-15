package engine

import (
	"context"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
)

// checkLogin validates only admission data and schedules optional lifecycle work. checkLogin 仅校验准入数据并调度可选生命周期工作。
func (m *Manager) checkLogin(ctx context.Context, token string) (string, error) {
	if m.IsClosed() {
		return "", derror.ErrManagerNotFound
	}

	// Primary state alone decides validity when inactivity checks are disabled. 不启用不活跃检查时，仅主记录状态决定有效性。
	mapping, err := m.getTokenMapping(ctx, token)
	if err != nil {
		return "", err
	}
	if mapping.revoked {
		return "", derror.ErrInvalidToken
	}

	// The captured identity prevents queued work from following a later login using the same token text. 捕获身份，防止排队工作作用于复用同值 Token 的新登录。
	identity := loginIdentity{loginID: mapping.loginID, accessID: mapping.accessID}
	activeTimeout, expired, err := m.checkLoginActivity(ctx, token, identity)
	if err != nil {
		return "", err
	}
	if expired {
		m.submitInactiveCleanup(token, identity)
		return "", derror.ErrActiveTimeout
	}

	// Schedule maintenance only after successful validation; pool rejection may refresh activity inline. 仅在校验成功后调度维护，池拒绝时可能同步刷新活跃时间。
	m.submitLoginMaintenance(token, identity, activeTimeout)
	return mapping.loginID, nil
}

// checkLoginActivity shares inactivity semantics across admission, terminal queries and cleanup. checkLoginActivity 为准入、终端查询与清理统一不活跃判定。
func (m *Manager) checkLoginActivity(ctx context.Context, token string, identity loginIdentity) (int64, bool, error) {
	if !m.checksActivity() {
		return 0, false, nil
	}
	// Snapshot before reading storage so worker completion cannot hide accepted activity. 读取存储前取快照，避免任务完成掩盖已接受的活跃时间。
	pendingAt := m.pendingLoginActiveAt(token, identity)
	at, override, err := m.getLoginActivity(ctx, token)
	if err != nil {
		return 0, false, err
	}
	timeout := m.resolveActiveTimeoutFromSeconds(override)
	return timeout, loginActivityExpired(at, pendingAt, timeout), nil
}

// loginActivityExpired uses the same inactivity boundary at admission and deferred renewal. loginActivityExpired 为前台校验与延迟续期统一不活跃超时边界。
func loginActivityExpired(storedAt, pendingAt, timeout int64) bool {
	return timeout > 0 && time.Now().Unix()-max(storedAt, pendingAt) > timeout
}
