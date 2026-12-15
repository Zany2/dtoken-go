// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// refreshTokenByteLength defines random byte length before hex encoding. refreshTokenByteLength 定义十六进制编码前的随机字节长度。
const refreshTokenByteLength = 32

// RefreshTokenOptions describes refresh-token login options. RefreshTokenOptions 描述刷新令牌登录选项。
type RefreshTokenOptions struct {
	// LoginOptions embeds access-token login options LoginOptions 嵌入访问令牌登录选项
	LoginOptions

	// RefreshTimeout overrides refresh token timeout. RefreshTimeout 覆盖刷新令牌超时时间。
	RefreshTimeout time.Duration `json:"refreshTimeout"`
}

// RefreshTokenPair stores access token and refresh token. RefreshTokenPair 存储访问令牌和刷新令牌。
type RefreshTokenPair struct {
	// AccessToken stores access token value. AccessToken 存储访问令牌值。
	AccessToken string `json:"accessToken"`
	// RefreshToken stores refresh token value. RefreshToken 存储刷新令牌值。
	RefreshToken string `json:"refreshToken"`
	// TokenType stores token type. TokenType 存储令牌类型。
	TokenType string `json:"tokenType"`
	// ExpiresIn stores access token ttl seconds. ExpiresIn 存储访问令牌剩余秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// RefreshExpiresIn stores refresh token ttl seconds. RefreshExpiresIn 存储刷新令牌剩余秒数。
	RefreshExpiresIn int64 `json:"refreshExpiresIn"`
	// LoginID stores subject identifier. LoginID 存储主体标识。
	LoginID string `json:"loginId"`
	// Device stores device type. Device 存储设备类型。
	Device string `json:"device,omitempty"`
	// DeviceID stores concrete device id. DeviceID 存储具体设备 ID。
	DeviceID string `json:"deviceId,omitempty"`
}

// RefreshTokenInfo stores refresh token metadata. RefreshTokenInfo 存储刷新令牌元数据。
type RefreshTokenInfo struct {
	// AuthType stores auth namespace. AuthType 存储认证命名空间。
	AuthType string `json:"authType"`
	// LoginID stores subject identifier. LoginID 存储主体标识。
	LoginID string `json:"loginId"`
	// Device stores device type. Device 存储设备类型。
	Device string `json:"device"`
	// DeviceID stores concrete device id. DeviceID 存储具体设备 ID。
	DeviceID string `json:"deviceId"`
	// AccessToken stores related access token. AccessToken 存储关联访问令牌。
	AccessToken string `json:"accessToken"`
	// CreateTime stores creation timestamp. CreateTime 存储创建时间戳。
	CreateTime int64 `json:"createTime"`
	// ExpiresIn stores refresh token ttl seconds. ExpiresIn 存储刷新令牌有效秒数。
	ExpiresIn int64 `json:"expiresIn"`
	// AccessTTL stores access token ttl seconds. AccessTTL 存储访问令牌有效秒数。
	AccessTTL int64 `json:"accessTtl"`
	// ActiveTTL stores inactive timeout seconds. ActiveTTL 存储不活跃超时秒数。
	ActiveTTL int64 `json:"activeTtl"`
	// Extra stores token extension data. Extra 存储令牌扩展数据。
	Extra map[string]any `json:"extra,omitempty"`
}

// refreshTokenRecord extends persisted metadata without changing the public refresh info shape. refreshTokenRecord 扩展持久化元数据，但不改变公开刷新信息结构。
type refreshTokenRecord struct {
	// RefreshTokenInfo keeps existing fields flat for compatible codecs. RefreshTokenInfo 保持已有字段平铺，以兼容现有编解码格式。
	RefreshTokenInfo `msgpack:",inline"`
	// TerminalExtra survives access-token and session expiration. TerminalExtra 在访问令牌及 Session 过期后仍可保留。
	TerminalExtra map[string]any `json:"terminalExtra,omitempty" msgpack:",omitempty"`
	// AccessID binds cleanup to the original access lifecycle. AccessID 将清理绑定到原访问生命周期。
	AccessID string `json:"accessId,omitempty" msgpack:",omitempty"`
}

// LoginWithRefreshToken returns access and refresh tokens, accepting optional device type followed by device ID. LoginWithRefreshToken 登录并返回访问令牌和刷新令牌，可依次提供设备类型和设备 ID。
func (m *Manager) LoginWithRefreshToken(ctx context.Context, loginID string, deviceAndDeviceID ...string) (*RefreshTokenPair, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Preserve empty-account error precedence before validating device arguments. 校验设备参数前保留空账号错误的优先级。
	if loginID == "" {
		return nil, derror.ErrIDIsEmpty
	}
	if len(deviceAndDeviceID) > 2 {
		return nil, derror.ErrInvalidParam
	}

	device, deviceID := m.getDeviceAndDeviceID(deviceAndDeviceID...)
	return m.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{
		LoginOptions: LoginOptions{
			LoginID:  loginID,
			Device:   device,
			DeviceID: deviceID,
		},
	})
}

// LoginWithRefreshTokenOptions logs in with options and returns token pair. LoginWithRefreshTokenOptions 使用选项登录并返回令牌对。
func (m *Manager) LoginWithRefreshTokenOptions(ctx context.Context, opts RefreshTokenOptions) (*RefreshTokenPair, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	pair, err := m.loginWithRefreshTokenOptions(ctx, opts)
	if err != nil {
		return nil, err
	}
	m.triggerRefreshTokenEvent(listener.EventRefreshTokenCreate, pair, listener.ActionCreate)
	return pair, nil
}

// loginWithRefreshTokenOptions logs in and issues refresh token pair. loginWithRefreshTokenOptions 登录并签发刷新令牌对。
func (m *Manager) loginWithRefreshTokenOptions(ctx context.Context, opts RefreshTokenOptions) (*RefreshTokenPair, error) {
	return m.loginWithRefreshTokenOptionsInternal(ctx, opts, loginInternalOptions{})
}

// loginWithRefreshTokenOptionsInternal logs in and issues a refresh token with internal login controls. loginWithRefreshTokenOptionsInternal 使用内部登录控制参数登录并签发刷新令牌。
func (m *Manager) loginWithRefreshTokenOptionsInternal(ctx context.Context, opts RefreshTokenOptions, internal loginInternalOptions) (*RefreshTokenPair, error) {
	// Choose the original identity before login callbacks can replace the token mapping. 登录回调可能替换 Token 映射，因此提前确定原始身份。
	if internal.accessID == "" {
		internal.accessID = rand.Text()
	}

	// Disable sharing so refresh-token login always owns a dedicated access token. 禁用共享，确保刷新令牌登录独占新的访问 Token。
	isShare := false
	opts.LoginOptions.IsShare = &isShare
	accessToken, err := m.loginWithOptionsInternal(ctx, opts.LoginOptions, internal)
	if err != nil {
		return nil, err
	}

	// Preserve caller identity rather than adopting whatever currently occupies the token key. 保留调用方的原始身份，不接管当前占据 Token 键的其他登录。
	expected := refreshTokenRecord{
		RefreshTokenInfo: RefreshTokenInfo{
			LoginID: opts.LoginID, AccessToken: accessToken,
			Device: strings.TrimSpace(opts.Device), DeviceID: strings.TrimSpace(opts.DeviceID),
		},
		AccessID: internal.accessID,
	}

	// Keep token-pair creation all-or-nothing for callers. 对调用方保持令牌对创建的整体一致性。
	pair, err := m.issueRefreshToken(ctx, &expected, opts.RefreshTimeout)
	if err != nil {
		_ = m.removeRefreshAccessToken(ctx, &expected)
		return nil, err
	}
	return pair, nil
}

// RefreshToken rotates a refresh token and returns a new token pair. RefreshToken 轮换刷新令牌并返回新的令牌对。
func (m *Manager) RefreshToken(ctx context.Context, refreshToken string) (*RefreshTokenPair, error) {
	if m.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	// Load refresh metadata once to resolve the account lock. 先加载刷新令牌元数据以确定账号锁。
	info, snapshot, err := m.getRefreshTokenSnapshot(ctx, refreshToken)
	if err != nil {
		return nil, err
	}

	// Reject malformed refresh token records. 拒绝不完整的刷新令牌记录。
	if info.LoginID == "" || info.AccessToken == "" {
		return nil, derror.ErrInvalidRefreshToken
	}
	loginID := info.LoginID

	// Serialize local consumption with refresh revocation and account lifecycle writes. 将本地消费与刷新令牌撤销、账号生命周期写操作串行化。
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Compare the complete issuance before checking policy or changing access state. 检查策略或变更访问状态前核对完整的签发记录。
	current, err := m.getRefreshTokenData(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	if err = verifyRefreshSnapshot(current, snapshot); err != nil {
		return nil, err
	}

	// Reject incompatible policy before consuming the refresh credential. 消费刷新凭据前拒绝不兼容的策略配置。
	if info.ActiveTTL != 0 && !m.config.DynamicActiveTimeout {
		return nil, fmt.Errorf("%w: refresh ActiveTTL requires DynamicActiveTimeout", derror.ErrInvalidParam)
	}

	// Recheck account and device status immediately before consumption. 消费前重新检查账号和设备状态。
	if err = m.checkLoginDisableState(ctx, info.LoginID, info.Device, info.DeviceID); err != nil {
		return nil, err
	}

	// Natural access expiry permits refresh, but inactivity of the original lifecycle must use the same retirement path as authentication. 访问令牌自然到期允许刷新，但原生命周期不活跃超时须沿用鉴权的下线流程。
	access, retired, err := m.getRefreshAccessRecord(ctx, info)
	if err != nil {
		return nil, err
	}
	if access != nil {
		_, _, expired, inspectErr := m.inspectLoginTokenRecord(ctx, info.AccessToken, access, false)
		if inspectErr != nil {
			return nil, inspectErr
		}
		if expired {
			sess, sessionErr := m.getSession(ctx, info.LoginID)
			if sessionErr != nil && !errors.Is(sessionErr, derror.ErrSessionNotFound) {
				return nil, sessionErr
			}
			attached, transitioned, timeoutErr := m.markActiveTimeoutLocked(ctx, info.LoginID, info.AccessToken, sess, access)
			if timeoutErr != nil {
				return nil, timeoutErr
			}

			// Revoke the supplied credential even if its reverse lookup has already disappeared. 即使反向索引已消失，也撤销本次提供的刷新凭据。
			if err = m.storage.Delete(ctx, m.getRefreshTokenKey(refreshToken)); err != nil {
				return nil, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
			}
			unlock()
			unlock = func() {}
			if transitioned {
				m.triggerActiveTimeoutEvents(info.LoginID, info.Device, info.DeviceID, info.AccessToken, attached && len(sess.TerminalInfos) == 0, m.config.AsyncEvent)
			}
			return nil, derror.ErrActiveTimeout
		}
	}

	// Reuse the locked snapshot for basic storage; atomic consumption verifies the returned lifecycle. 基础存储复用锁内快照；原子消费核对返回的生命周期。
	if err = m.consumeRefreshToken(ctx, refreshToken, snapshot); err != nil {
		return nil, err
	}
	bound, err := m.removeRefreshTokenReverseLookup(ctx, info.AccessToken, refreshToken)
	if err != nil {
		return nil, err
	}
	// Markers carry no AccessID. Only a matching reverse lookup ties one to this refresh credential. 下线标记不含 AccessID，仅反向索引匹配时才能确认属于当前刷新凭据。
	if retired && bound {
		return nil, derror.ErrInvalidRefreshToken
	}

	// Release the account lock before the replacement login acquires it. 替换登录再次获取账号锁前先释放当前锁。
	unlock()
	unlock = func() {}

	// Let replacement login recheck whether the original lifecycle still owns a terminal slot. 由替换登录重新检查原生命周期是否仍占有终端名额。
	replacementAccessID := rand.Text()
	pair, err := m.loginWithRefreshTokenOptionsInternal(ctx, RefreshTokenOptions{
		LoginOptions: LoginOptions{
			LoginID:       info.LoginID,
			Device:        info.Device,
			DeviceID:      info.DeviceID,
			Timeout:       secondsToDuration(info.AccessTTL),
			ActiveTimeout: secondsToDuration(info.ActiveTTL),
			Extra:         info.Extra,
			TerminalExtra: info.TerminalExtra,
		},
		RefreshTimeout: secondsToDuration(info.ExpiresIn),
	}, loginInternalOptions{rotation: info, accessID: replacementAccessID})
	if err != nil {
		return nil, err
	}

	// Retire old access token after the replacement pair is available. 新令牌对可用后再下线旧访问 Token。
	if err = m.logoutRotatedAccessToken(ctx, info, pair, replacementAccessID); err != nil {
		return nil, err
	}
	m.triggerRefreshTokenEvent(listener.EventRefreshTokenRotate, pair, listener.ActionRotate)
	return pair, nil
}

// RevokeRefreshToken revokes a refresh token and its related access token. RevokeRefreshToken 撤销刷新令牌及其关联访问令牌。
func (m *Manager) RevokeRefreshToken(ctx context.Context, refreshToken string) error {
	if m.IsClosed() {
		return derror.ErrManagerNotFound
	}

	// Treat empty revoke requests as idempotent no-op. 空撤销请求按幂等空操作处理。
	if refreshToken == "" {
		return nil
	}

	// Load refresh metadata and ignore already-invalid tokens. 加载刷新元数据，并忽略已失效的令牌。
	info, snapshot, err := m.getRefreshTokenSnapshot(ctx, refreshToken)
	if err != nil {
		if errors.Is(err, derror.ErrInvalidRefreshToken) {
			return nil
		}
		return err
	}

	// Serialize local revocation with refresh consumption and account lifecycle writes. 将本地撤销与刷新令牌消费、账号生命周期写操作串行化。
	loginID := info.LoginID
	unlock := m.lockLoginWrite(loginID)
	defer func() { unlock() }()

	// Atomic consumption supplies the current record; only basic storage needs a locked read before deletion. 原子消费返回当前记录；仅基础存储需要在删除前进行锁内读取。
	if _, atomic := m.storage.(adapter.AtomicStorage); !atomic {
		current, err := m.getRefreshTokenData(ctx, refreshToken)
		if err != nil {
			if errors.Is(err, derror.ErrInvalidRefreshToken) {
				return nil
			}
			return err
		}
		if err = verifyRefreshSnapshot(current, snapshot); err != nil {
			return err
		}
	}
	if err = m.consumeRefreshToken(ctx, refreshToken, snapshot); err != nil {
		if errors.Is(err, derror.ErrInvalidRefreshToken) {
			return nil
		}
		return err
	}

	// Delete only the reverse lookup still owned by the consumed refresh token. 仅删除仍属于已消费刷新令牌的反向索引。
	if _, err = m.removeRefreshTokenReverseLookup(ctx, info.AccessToken, refreshToken); err != nil {
		return err
	}

	// Release before access-token cleanup re-enters the same account lock. 清理访问 Token 再次进入账号锁前先释放。
	unlock()
	unlock = func() {}
	if info.AccessToken != "" {
		// Remove only an access lifecycle that can still be identified. 仅移除仍能确认身份的访问生命周期。
		if err = m.removeRefreshAccessToken(ctx, info); err != nil {
			return err
		}
	}

	m.triggerEvent(listener.EventRefreshTokenRevoke, info.LoginID, info.Device, info.DeviceID, info.AccessToken, map[string]any{
		listener.ExtraKeyAction:       listener.ActionRevoke,
		listener.ExtraKeyRefreshToken: refreshToken,
	})
	return nil
}

// GetRefreshTokenTTL returns refresh token remaining lifetime seconds. GetRefreshTokenTTL 返回刷新令牌剩余有效秒数。
func (m *Manager) GetRefreshTokenTTL(ctx context.Context, refreshToken string) (int64, error) {
	if m.IsClosed() {
		return 0, derror.ErrManagerNotFound
	}

	if refreshToken == "" {
		return 0, derror.ErrInvalidRefreshToken
	}
	ttl, err := m.storage.TTL(ctx, m.getRefreshTokenKey(refreshToken))
	if err != nil {
		return 0, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return normalizeTTLSeconds(ttl), nil
}

// issueRefreshToken creates a refresh token for an existing access token. issueRefreshToken 为已有访问令牌创建刷新令牌。
func (m *Manager) issueRefreshToken(ctx context.Context, expected *refreshTokenRecord, refreshTimeout time.Duration) (*RefreshTokenPair, error) {
	// Serialize binding checks and issuance with account lifecycle writes. 将绑定校验、签发与账号生命周期写入串行化。
	unlock := m.lockLoginWrite(expected.LoginID)
	defer unlock()
	accessToken := expected.AccessToken

	// Load access token metadata used to bind the refresh token. 加载用于绑定刷新令牌的访问 Token 元数据。
	tokenInfo, err := m.getTokenRecord(ctx, accessToken)
	if err != nil {
		return nil, err
	}
	if tokenInfo.LoginID != expected.LoginID || expected.AccessID == "" || tokenInfo.AccessID != expected.AccessID {
		return nil, derror.ErrInvalidToken
	}

	// Callbacks may have removed the session or disabled the original login. 回调可能已移除 Session 或封禁原登录。
	if err = m.checkLoginDisableState(ctx, tokenInfo.LoginID, tokenInfo.Device, tokenInfo.DeviceID); err != nil {
		return nil, err
	}
	if tokenInfo.Revoked {
		return nil, derror.ErrInvalidToken
	}

	// Use the persisted terminal snapshot even if a login callback changed the caller's map. 即使登录回调修改了调用方的映射，也使用已持久化的终端快照。
	sess, err := m.getSession(ctx, tokenInfo.LoginID)
	if errors.Is(err, derror.ErrSessionNotFound) {
		return nil, derror.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	terminal := findTokenTerminal(sess, accessToken, tokenInfo)
	if terminal == nil {
		return nil, derror.ErrInvalidToken
	}
	alive, err := m.checkTerminalActivity(ctx, accessToken, tokenInfo)
	if err != nil {
		return nil, err
	}
	if !alive {
		return nil, derror.ErrInvalidToken
	}
	if err = m.loadTokenExtra(ctx, tokenInfo); err != nil {
		return nil, err
	}

	// Read access token TTL for response payload. 读取访问 Token TTL 用于响应载荷。
	accessTTL, err := m.GetTokenTTL(ctx, accessToken)
	if err != nil {
		return nil, err
	}

	if accessTTL == -2 {
		return nil, derror.ErrInvalidToken
	}

	// Login already detached the old reverse lookup. Recheck ownership after Session and TTL reads before binding. 登录已解除旧反向索引，读取 Session 和 TTL 后在绑定前复核归属。
	matched, err := m.tokenRecordStillMatches(ctx, accessToken, tokenInfo)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, derror.ErrInvalidToken
	}

	// Generate an opaque refresh token value. 生成不透明刷新令牌值。
	refreshToken, err := generateRefreshToken()
	if err != nil {
		return nil, err
	}

	// Persist refresh metadata with the configured lifetime. 按配置生命周期持久化刷新令牌元数据。
	expiration := m.resolveRefreshTokenExpiration(refreshTimeout)
	info := RefreshTokenInfo{
		AuthType:    m.config.AuthType,
		LoginID:     tokenInfo.LoginID,
		Device:      tokenInfo.Device,
		DeviceID:    tokenInfo.DeviceID,
		AccessToken: accessToken,
		CreateTime:  time.Now().Unix(),
		ExpiresIn:   m.timeoutToSeconds(expiration),
		AccessTTL:   tokenInfo.Timeout,
		ActiveTTL:   tokenInfo.ActiveTimeout,
		Extra:       tokenInfo.Extra,
	}

	// Persist terminal data with the refresh lifetime instead of relying on the shorter-lived session. 按刷新令牌生命周期保存终端数据，不依赖有效期较短的 Session。
	record := refreshTokenRecord{RefreshTokenInfo: info, TerminalExtra: terminal.Extra, AccessID: tokenInfo.AccessID}
	saved, err := m.saveToStorageIfAbsent(ctx, m.getRefreshTokenKey(refreshToken), record, expiration)
	if err != nil {
		return nil, err
	}
	if !saved {
		return nil, fmt.Errorf("%w: refresh token already exists", derror.ErrStorageUnavailable)
	}

	// Keep revocation discoverable after access-token renewal or expiry. 访问令牌续期或过期后仍保留撤销索引，索引沿用刷新令牌生命周期。
	if err = m.storage.Set(ctx, m.getTokenRefreshKey(accessToken), refreshToken, expiration); err != nil {
		_ = m.storage.Delete(ctx, m.getRefreshTokenKey(refreshToken))
		return nil, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}

	// Read final refresh TTL because storage may normalize expiration values. 读取最终刷新 TTL，因为存储层可能会规范化过期值。
	refreshTTL, err := m.GetRefreshTokenTTL(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	if refreshTTL == -2 {
		return nil, derror.ErrInvalidRefreshToken
	}
	return &RefreshTokenPair{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		TokenType:        "Bearer",
		ExpiresIn:        accessTTL,
		RefreshExpiresIn: refreshTTL,
		LoginID:          tokenInfo.LoginID,
		Device:           tokenInfo.Device,
		DeviceID:         tokenInfo.DeviceID,
	}, nil
}

// getRefreshTokenData reads the stored representation without decoding extension data. getRefreshTokenData 读取存储内容，不解码扩展数据。
func (m *Manager) getRefreshTokenData(ctx context.Context, refreshToken string) (any, error) {
	if refreshToken == "" {
		return nil, derror.ErrInvalidRefreshToken
	}
	data, err := m.storage.Get(ctx, m.getRefreshTokenKey(refreshToken))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil, derror.ErrInvalidRefreshToken
	}
	return data, nil
}

// getRefreshTokenSnapshot freezes the original bytes before decoding for subsequent comparisons. getRefreshTokenSnapshot 在解码前保留不可变的原始内容，供后续复核。
func (m *Manager) getRefreshTokenSnapshot(ctx context.Context, refreshToken string) (*refreshTokenRecord, string, error) {
	raw, err := m.getRefreshTokenData(ctx, refreshToken)
	if err != nil {
		return nil, "", err
	}
	snapshot, err := storedTokenString(raw)
	if err != nil {
		return nil, "", err
	}
	info, err := m.decodeRefreshTokenInfo(raw)
	return info, snapshot, err
}

// verifyRefreshSnapshot compares Redis strings and in-memory bytes without decoding or re-encoding the record. verifyRefreshSnapshot 直接比较 Redis 字符串或内存字节，不重复解码或编码记录。
func verifyRefreshSnapshot(data any, snapshot string) error {
	switch value := data.(type) {
	case string:
		if value == snapshot {
			return nil
		}
	case []byte:
		if string(value) == snapshot {
			return nil
		}
	case nil:
		return derror.ErrInvalidRefreshToken
	default:
		return derror.ErrTypeConvert
	}
	return derror.ErrInvalidRefreshToken
}

// consumeRefreshToken checks the atomic result against the preflight snapshot. consumeRefreshToken 将原子消费返回值与预检快照核对。
func (m *Manager) consumeRefreshToken(ctx context.Context, refreshToken, snapshot string) error {
	key := m.getRefreshTokenKey(refreshToken)
	if atomicStorage, ok := m.storage.(adapter.AtomicStorage); ok {
		data, err := atomicStorage.GetAndDelete(ctx, key)
		if err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return verifyRefreshSnapshot(data, snapshot)
	}

	// Basic storage uses the caller's lock-held comparison. 普通存储复用调用方在账号锁内的复核结果。
	if err := m.storage.Delete(ctx, key); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// getRefreshTokenInfo loads metadata for a single read without retaining a snapshot. getRefreshTokenInfo 单次读取元数据时无需保留快照。
func (m *Manager) getRefreshTokenInfo(ctx context.Context, refreshToken string) (*refreshTokenRecord, error) {
	raw, err := m.getRefreshTokenData(ctx, refreshToken)
	if err != nil {
		return nil, err
	}
	return m.decodeRefreshTokenInfo(raw)
}

// decodeRefreshTokenInfo decodes stored refresh metadata. decodeRefreshTokenInfo 解码存储中的刷新令牌元数据。
func (m *Manager) decodeRefreshTokenInfo(data any) (*refreshTokenRecord, error) {
	rawData, err := utils.ToBytes(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", derror.ErrTypeConvert, err)
	}

	// Legacy records decode without terminal data or lifecycle identity. 旧记录解码后可缺少终端数据和生命周期标识。
	var info refreshTokenRecord
	if err = m.serializer.Decode(rawData, &info); err != nil {
		return nil, fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
	}
	if info.AuthType != "" && info.AuthType != m.config.AuthType {
		return nil, derror.ErrInvalidRefreshToken
	}
	return &info, nil
}

// cleanRefreshTokenByAccessToken deletes refresh token linked to access token. cleanRefreshTokenByAccessToken 删除访问令牌关联的刷新令牌。
func (m *Manager) cleanRefreshTokenByAccessToken(ctx context.Context, accessToken string) error {
	if accessToken == "" {
		return nil
	}
	data, err := m.storage.Get(ctx, m.getTokenRefreshKey(accessToken))
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if data == nil {
		return nil
	}
	refreshBytes, err := utils.ToBytes(data)
	if err != nil {
		// Drop corrupt reverse metadata and keep cleanup idempotent. 删除损坏的反向元数据并保持清理幂等。
		if deleteErr := m.storage.Delete(ctx, m.getTokenRefreshKey(accessToken)); deleteErr != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, deleteErr)
		}
		return nil
	}
	refreshToken := string(refreshBytes)
	if refreshToken == "" {
		if err := m.storage.Delete(ctx, m.getTokenRefreshKey(accessToken)); err != nil {
			return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return nil
	}

	// A corrupt reverse index must never revoke another access token's refresh credential. 损坏的反向索引不能撤销其他访问令牌的刷新凭证。
	info, err := m.getRefreshTokenInfo(ctx, refreshToken)
	if err != nil && !errors.Is(err, derror.ErrInvalidRefreshToken) {
		return err
	}
	keys := []string{m.getTokenRefreshKey(accessToken)}
	if err == nil && info.AccessToken == accessToken {
		keys = append(keys, m.getRefreshTokenKey(refreshToken))
	}
	if err := m.storage.Delete(ctx, keys...); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}

// removeRefreshTokenReverseLookup reports whether it removed this credential's reverse binding. removeRefreshTokenReverseLookup 返回是否移除了当前凭据的反向绑定。
func (m *Manager) removeRefreshTokenReverseLookup(ctx context.Context, accessToken, refreshToken string) (bool, error) {
	if accessToken == "" {
		return false, nil
	}
	key := m.getTokenRefreshKey(accessToken)
	data, err := m.storage.Get(ctx, key)
	if err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if data == nil {
		return false, nil
	}
	value, err := utils.ToBytes(data)
	if err != nil || string(value) != refreshToken {
		// Unverifiable or newer bindings do not belong to this cleanup. 无法确认或较新的绑定不属于本次清理。
		return false, nil
	}
	if err = m.storage.Delete(ctx, key); err != nil {
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return true, nil
}

// getRefreshAccessRecord distinguishes an absent or reused token from retirement markers and damaged records. getRefreshAccessRecord 区分主记录缺失、Token 复用、明确下线和记录损坏。
func (m *Manager) getRefreshAccessRecord(ctx context.Context, info *refreshTokenRecord) (*tokenRecord, bool, error) {
	value, err := m.storage.Get(ctx, m.getTokenKey(info.AccessToken))
	if err != nil {
		return nil, false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if value == nil {
		return nil, false, nil
	}
	mapping, err := readTokenMapping(value)
	if err != nil {
		if isTokenInactiveError(err) && (!errors.Is(err, derror.ErrInvalidToken) || isStoredLogoutMarker(value)) {
			return nil, true, nil
		}
		return nil, false, err
	}

	// A later login owns its details and activity independently. 后续登录的详情和活跃记录独立于本次刷新。
	if mapping.loginID != info.LoginID || mapping.accessID != info.AccessID {
		return nil, false, nil
	}
	record, err := m.getTokenRecordByMapping(ctx, mapping)
	return record, false, err
}

// refreshMatchesAccessRecord matches refresh metadata to its original access lifecycle, including legacy records. refreshMatchesAccessRecord 将刷新元数据与原访问生命周期匹配，并兼容旧记录。
func refreshMatchesAccessRecord(info *refreshTokenRecord, current *tokenRecord) bool {
	if info == nil || current == nil || info.LoginID == "" || current.LoginID != info.LoginID || current.AccessID != info.AccessID {
		return false
	}
	// Legacy-to-legacy matching is best effort; new-format logins never match missing identities. 旧记录之间尽力匹配；缺失标识时绝不匹配新格式登录。
	return info.AccessID != "" || (current.Device == info.Device && current.DeviceID == info.DeviceID && current.CreateTime <= info.CreateTime)
}

// removeRefreshAccessToken removes the access terminal bound to refresh metadata. removeRefreshAccessToken 移除刷新元数据绑定的访问终端。
func (m *Manager) removeRefreshAccessToken(ctx context.Context, info *refreshTokenRecord) error {
	if info == nil || info.LoginID == "" || info.AccessToken == "" {
		return nil
	}

	return m.processTerminalsIf(ctx, info.LoginID, info.AccessToken, func(current *tokenRecord) bool {
		return refreshMatchesAccessRecord(info, current)
	}, nil, TokenStateLogout)
}

// logoutRotatedAccessToken logs out old access token after rotation. logoutRotatedAccessToken 在轮换后登出旧访问令牌。
func (m *Manager) logoutRotatedAccessToken(ctx context.Context, oldInfo *refreshTokenRecord, pair *RefreshTokenPair, replacementAccessID string) error {
	if oldInfo == nil || oldInfo.AccessToken == "" {
		return nil
	}
	if err := m.removeRefreshAccessToken(ctx, oldInfo); err != nil {
		if pair != nil {
			// Failure cleanup owns only the replacement lifecycle, not a later login using its token text. 失败清理仅拥有替代生命周期，不拥有后续复用其 Token 文本的登录。
			_ = m.removeRefreshAccessToken(ctx, &refreshTokenRecord{
				RefreshTokenInfo: RefreshTokenInfo{
					LoginID: pair.LoginID, AccessToken: pair.AccessToken,
					Device: pair.Device, DeviceID: pair.DeviceID,
				},
				AccessID: replacementAccessID,
			})
		}
		return err
	}
	return nil
}

// resolveRefreshTokenExpiration resolves refresh token ttl. resolveRefreshTokenExpiration 解析刷新令牌有效期。
func (m *Manager) resolveRefreshTokenExpiration(timeout time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	if timeout < 0 || m.config.RefreshTokenTimeout == config.NoLimit {
		return 0
	}
	return secondsToDuration(m.config.RefreshTokenTimeout)
}

// generateRefreshToken generates a random refresh token. generateRefreshToken 生成随机刷新令牌。
func generateRefreshToken() (string, error) {
	bytes := make([]byte, refreshTokenByteLength)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("failed to generate refresh token: %w", err)
	}
	return hex.EncodeToString(bytes), nil
}

// triggerRefreshTokenEvent emits refresh-token lifecycle events. triggerRefreshTokenEvent 触发刷新令牌生命周期事件。
func (m *Manager) triggerRefreshTokenEvent(event listener.Event, pair *RefreshTokenPair, action string) {
	if pair == nil {
		return
	}
	m.triggerEvent(event, pair.LoginID, pair.Device, pair.DeviceID, pair.AccessToken, map[string]any{
		listener.ExtraKeyAction:       action,
		listener.ExtraKeyTokenType:    pair.TokenType,
		listener.ExtraKeyRefreshToken: pair.RefreshToken,
		listener.ExtraKeyTTL:          pair.RefreshExpiresIn,
	})
}
