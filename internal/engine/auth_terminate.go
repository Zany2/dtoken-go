// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
)

// Terminate applies one terminal operation by options Terminate 根据选项执行一次终端下线操作。
func (m *Manager) Terminate(ctx context.Context, opts TerminateOptions) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// A supplied token takes precedence and must never fall back to an account-wide operation. 显式 Token 优先，空白值不能回退为账号级下线。
	if opts.Token != "" {
		opts.Token = strings.TrimSpace(opts.Token)
		if opts.Token == "" {
			return derror.ErrInvalidToken
		}
	} else {
		if opts.LoginID == "" {
			return derror.ErrIDIsEmpty
		}

		// Reject empty explicit filters before selecting the scope. 选择下线范围前拒绝显式空白筛选项。
		device, deviceID := m.getDeviceAndDeviceID(opts.Device, opts.DeviceID)
		if (opts.Device != "" && device == "") || (opts.DeviceID != "" && (deviceID == "" || device == "")) {
			return derror.ErrInvalidParam
		}
		opts.Device, opts.DeviceID = device, deviceID
	}

	var state TokenState
	switch opts.Action {
	case "", TerminateActionLogout:
		state = TokenStateLogout
	case TerminateActionKickout:
		state = TokenStateKickOut
	case TerminateActionReplace:
		state = TokenStateReplaced
	default:
		return derror.ErrInvalidParam
	}

	if opts.Token != "" {
		return m.retireTokenWithState(ctx, opts.Token, state)
	}
	return m.retireScopedTerminals(ctx, opts.LoginID, opts.Device, opts.DeviceID, state)
}
