package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
)

const tokenMappingPrefix = "dtg:v1:"   // tokenMappingPrefix identifies the normal primary record. tokenMappingPrefix 标识正常主记录。
const tokenRevokedPrefix = "dtg:r:v1:" // tokenRevokedPrefix keeps revoked records outside the normal prefix. tokenRevokedPrefix 将撤销记录与正常主记录隔离。

// tokenMapping stores identity and revocation only; activity policy lives in the activity record. tokenMapping 仅存身份与撤销状态，活跃策略保存在活跃记录中。
type tokenMapping struct {
	accessID string // accessID identifies one login lifecycle. accessID 标识一次登录生命周期。
	loginID  string // loginID identifies the account. loginID 标识账号。
	revoked  bool   // revoked denies admission while retaining detail ownership. revoked 拒绝准入但保留详情归属。
}

// encodeTokenMapping publishes identity without duplicating activity configuration. encodeTokenMapping 发布身份，不重复保存活跃配置。
func encodeTokenMapping(record *tokenRecord) string {
	prefix := tokenMappingPrefix
	if record.Revoked {
		prefix = tokenRevokedPrefix
	}
	return prefix + record.AccessID + ":" + record.LoginID
}

// storedTokenString accepts the string and byte representations supported by storage adapters. storedTokenString 接受存储适配器支持的字符串和字节表示。
func storedTokenString(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", derror.ErrInvalidToken
	case string:
		return v, nil
	case []byte:
		return string(v), nil
	default:
		return "", derror.ErrTypeConvert
	}
}

// readTokenMapping recognizes a small identity mapping without decoding full credential metadata. readTokenMapping 识别轻量身份映射，不解码完整凭据元数据。
func readTokenMapping(value any) (tokenMapping, error) {
	data, err := storedTokenString(value)
	if err != nil {
		return tokenMapping{}, err
	}

	// A normal mapping needs no marker lookup. 正常映射无需逐项匹配失效标记。
	var revoked bool
	payload, ok := strings.CutPrefix(data, tokenMappingPrefix)
	if !ok {
		if err := tokenStateError(TokenState(data)); err != nil {
			return tokenMapping{}, err
		}
		payload, revoked = strings.CutPrefix(data, tokenRevokedPrefix)
		if !revoked {
			return tokenMapping{}, derror.ErrInvalidToken
		}
	}

	// Only AccessID is delimiter-free. LoginID may itself contain colons. 仅 AccessID 不含分隔符，LoginID 可包含冒号。
	accessID, loginID, ok := strings.Cut(payload, ":")
	if !ok || accessID == "" || loginID == "" || strings.Contains(accessID, "\n") {
		return tokenMapping{}, derror.ErrInvalidToken
	}
	return tokenMapping{accessID: accessID, loginID: loginID, revoked: revoked}, nil
}

// getTokenMapping reads the authoritative credential state exactly once. getTokenMapping 仅读取一次作为有效性依据的凭据状态。
func (m *Manager) getTokenMapping(ctx context.Context, token string) (tokenMapping, error) {
	if token == "" {
		return tokenMapping{}, derror.ErrInvalidToken
	}
	value, err := m.storage.Get(ctx, m.getTokenKey(token))
	if err != nil {
		return tokenMapping{}, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return readTokenMapping(value)
}

// encodeActiveValue keeps inherited activity as a timestamp and stores explicit duration beside it. encodeActiveValue 继承配置时仅保存时间戳，显式时长与时间戳共同保存。
func encodeActiveValue(at, timeout int64) any {
	if timeout == 0 {
		return at
	}
	return strconv.FormatInt(at, 10) + "," + strconv.FormatInt(timeout, 10)
}

// decodeActiveValue parses only activity numbers, never credential metadata. decodeActiveValue 仅解析活跃数值，不解析凭据元数据。
func decodeActiveValue(value any) (int64, int64, error) {
	switch v := value.(type) {
	case nil, bool:
		return 0, 0, derror.ErrInvalidToken
	case string:
		return parseActiveText(v)
	case []byte:
		return parseActiveText(string(v))
	case float32:
		value = float64(v)
	}

	// Numeric adapters may return whole seconds as floats. Never truncate fractional timestamps. 兼容以浮点数返回整秒的存储，拒绝截断小数时间戳。
	at, err := utils.ToInt64(value)
	if err != nil || at < 0 {
		return 0, 0, derror.ErrInvalidToken
	}
	if f, ok := value.(float64); ok && f != float64(at) {
		return 0, 0, derror.ErrInvalidToken
	}
	return at, 0, nil
}

// parseActiveText accepts a timestamp with an optional per-login timeout. parseActiveText 解析时间戳及可选的单次登录超时值。
func parseActiveText(text string) (int64, int64, error) {
	atText, timeoutText, dynamic := strings.Cut(text, ",")
	if !dynamic {
		atText = strings.TrimSpace(atText)
	}
	at, err := strconv.ParseInt(atText, 10, 64)
	if err != nil || at < 0 {
		return 0, 0, derror.ErrInvalidToken
	}
	if !dynamic {
		return at, 0, nil
	}
	timeout, err := strconv.ParseInt(timeoutText, 10, 64)
	if err != nil || timeout < -1 || timeout == 0 {
		return 0, 0, derror.ErrInvalidToken
	}
	return at, timeout, nil
}

// getLoginActivity reads the timestamp and optional override without loading token details. getLoginActivity 读取时间戳和可选覆盖值，不加载 Token 详情。
func (m *Manager) getLoginActivity(ctx context.Context, token string) (int64, int64, error) {
	value, err := m.storage.Get(ctx, m.getActiveKey(token))
	if err != nil {
		return 0, 0, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return decodeActiveValue(value)
}
