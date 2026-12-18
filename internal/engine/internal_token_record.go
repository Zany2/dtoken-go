package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
)

const tokenRecordPrefix = "dtg:d:v1:" // tokenRecordPrefix identifies the compact detail format. tokenRecordPrefix 标识紧凑详情格式。

// encodeTokenRecord encodes fixed credential fields without serializing extension data. encodeTokenRecord 编码固定凭据字段，不序列化扩展数据。
func encodeTokenRecord(record *tokenRecord) string {
	var out strings.Builder
	out.Grow(96 + len(record.AuthType) + len(record.LoginID) + len(record.Device) + len(record.DeviceID) + len(record.AccessID))
	out.WriteString(tokenRecordPrefix)
	for _, value := range [...]string{record.AuthType, record.LoginID, record.Device, record.DeviceID, record.AccessID} {
		out.WriteString(strconv.Itoa(len(value)))
		out.WriteByte(':')
		out.WriteString(value)
	}
	flags := int64(0)
	if record.Revoked {
		flags |= 1
	}
	if record.HasExtra {
		flags |= 2
	}
	for _, value := range [...]int64{record.CreateTime, record.Timeout, record.ActiveTimeout, record.TerminalIndex, flags} {
		out.WriteString(strconv.FormatInt(value, 10))
		out.WriteByte(':')
	}
	return out.String()
}

// decodeTokenRecord parses bounded fields and rejects truncated or unknown credential data. decodeTokenRecord 解析有边界的字段，拒绝截断或未知凭据数据。
func decodeTokenRecord(data string) (*tokenRecord, error) {
	if !strings.HasPrefix(data, tokenRecordPrefix) {
		return nil, derror.ErrInvalidToken
	}
	data = data[len(tokenRecordPrefix):]
	record := &tokenRecord{}
	for _, field := range [...]*string{&record.AuthType, &record.LoginID, &record.Device, &record.DeviceID, &record.AccessID} {
		length, rest, found := strings.Cut(data, ":")
		if !found {
			return nil, derror.ErrInvalidToken
		}
		size, err := strconv.ParseUint(length, 10, 63)
		if err != nil || size > uint64(len(rest)) {
			return nil, derror.ErrInvalidToken
		}
		*field, data = rest[:int(size)], rest[int(size):]
	}
	var flags int64
	for _, field := range [...]*int64{&record.CreateTime, &record.Timeout, &record.ActiveTimeout, &record.TerminalIndex, &flags} {
		value, rest, found := strings.Cut(data, ":")
		if !found {
			return nil, derror.ErrInvalidToken
		}
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, derror.ErrInvalidToken
		}
		*field, data = parsed, rest
	}
	if data != "" || flags < 0 || flags > 3 {
		return nil, derror.ErrInvalidToken
	}
	record.Revoked, record.HasExtra = flags&1 != 0, flags&2 != 0
	if !validTokenRecordFields(record) {
		return nil, derror.ErrInvalidToken
	}
	return record, nil
}

// validAccessID keeps the lifecycle identifier separate from the unrestricted LoginID. validAccessID 确保登录批次标识与允许包含分隔符的 LoginID 可明确区分。
func validAccessID(id string) bool {
	return id != "" && !strings.ContainsAny(id, ":\n")
}

// validTokenRecordFields requires the complete v1 identity and terminal binding. validTokenRecordFields 要求完整的 v1 身份和终端关联。
func validTokenRecordFields(record *tokenRecord) bool {
	return record.AuthType != "" && record.LoginID != "" && validAccessID(record.AccessID) &&
		record.CreateTime >= 0 && record.TerminalIndex > 0 && validIssuedLifetime(record.Timeout) && record.ActiveTimeout >= -1
}

// loadTokenExtra loads extensions only for operations returning or copying token details. loadTokenExtra 仅为返回或复制 Token 详情的操作加载扩展数据。
func (m *Manager) loadTokenExtra(ctx context.Context, record *tokenRecord) error {
	if !record.HasExtra || record.Extra != nil {
		return nil
	}
	data, err := m.storage.Get(ctx, m.getTokenExtraKey(record.AccessID))
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if data == nil {
		return fmt.Errorf("%w: token extension data is missing", derror.ErrKeyNotFound)
	}
	encoded, err := utils.ToBytes(data)
	if err != nil {
		return fmt.Errorf("%w: %v", derror.ErrTypeConvert, err)
	}
	if err = m.serializer.Decode(encoded, &record.Extra); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
	}
	if record.Extra == nil {
		return fmt.Errorf("%w: token extension data is null", derror.ErrSerializeFailed)
	}
	return nil
}

// prepareTokenRecord saves extensions using optional pre-encoded bytes; an omitted argument invokes Codec. prepareTokenRecord 保存扩展数据，可传入预编码字节；省略参数时调用 Codec。
func (m *Manager) prepareTokenRecord(ctx context.Context, record *tokenRecord, expiration time.Duration, encodedExtra ...[]byte) error {
	if record == nil || record.AuthType != m.config.AuthType || !validTokenRecordFields(record) {
		return derror.ErrInvalidToken
	}

	if record.Extra == nil {
		return nil
	}
	var data []byte
	if len(encodedExtra) > 0 {
		data = encodedExtra[0]
	} else {
		var err error
		data, err = m.serializer.Encode(record.Extra)
		if err != nil {
			return fmt.Errorf("%w: %v", derror.ErrSerializeFailed, err)
		}
	}
	if err := m.storage.Set(ctx, m.getTokenExtraKey(record.AccessID), data, expiration); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	record.HasExtra = true
	return nil
}

// createTokenRecord publishes a fresh credential, optionally reusing pre-encoded extensions, without overwriting an existing token. createTokenRecord 发布新凭据，可复用预编码扩展，不覆盖已存在的 Token。
func (m *Manager) createTokenRecord(ctx context.Context, token string, record *tokenRecord, expiration time.Duration, encodedExtra ...[]byte) (bool, error) {
	if err := m.prepareTokenRecord(ctx, record, expiration, encodedExtra...); err != nil {
		return false, err
	}
	if err := m.storage.Set(ctx, m.getTokenDetailKey(record.AccessID), encodeTokenRecord(record), expiration); err != nil {
		if record.HasExtra {
			if cleanupErr := m.storage.Delete(ctx, m.getTokenExtraKey(record.AccessID)); cleanupErr != nil {
				return false, fmt.Errorf("%w: %v (extra cleanup failed: %v)", derror.ErrStorageUnavailable, err, cleanupErr)
			}
		}
		return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	saved, err := m.setStoredValueIfAbsent(ctx, m.getTokenKey(token), encodeTokenMapping(record), expiration)
	if !saved || err != nil {
		err = errors.Join(err, m.storage.Delete(ctx, m.getTokenDetailKey(record.AccessID)))
		if record.HasExtra {
			err = errors.Join(err, m.storage.Delete(ctx, m.getTokenExtraKey(record.AccessID)))
		}
		if err != nil {
			return false, fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
		}
		return false, nil
	}
	return true, nil
}

// saveTokenRecord updates fixed metadata while preserving separately stored extensions. saveTokenRecord 更新固定元数据并保留独立存储的扩展数据。
func (m *Manager) saveTokenRecord(ctx context.Context, token string, record *tokenRecord, expiration time.Duration) error {
	if err := m.prepareTokenRecord(ctx, record, expiration); err != nil {
		return err
	}
	if err := m.storage.Set(ctx, m.getTokenDetailKey(record.AccessID), encodeTokenRecord(record), expiration); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if err := m.storage.Set(ctx, m.getTokenKey(token), encodeTokenMapping(record), expiration); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	if record.Revoked || record.Extra != nil {
		return nil
	}
	return m.renewTokenExtra(ctx, record, expiration)
}

// renewTokenExtra updates extension lifetime without decoding or re-encoding its value. renewTokenExtra 调整扩展数据有效期，不解码或重新编码其内容。
func (m *Manager) renewTokenExtra(ctx context.Context, record *tokenRecord, expiration time.Duration) error {
	if !record.HasExtra {
		return nil
	}
	return m.setStoredLifetime(ctx, m.getTokenExtraKey(record.AccessID), expiration)
}

// deleteTokenRecords removes mappings, details and extensions without decoding details. deleteTokenRecords 无需解码详情即可批量删除映射、详情和扩展数据。
func (m *Manager) deleteTokenRecords(ctx context.Context, tokens ...string) error {
	if len(tokens) == 0 {
		return nil
	}
	keys := make([]string, 0, len(tokens)*3)
	for _, token := range tokens {
		mapping, err := m.getTokenMapping(ctx, token)
		if err != nil && !isTokenInactiveError(err) && !errors.Is(err, derror.ErrTypeConvert) {
			return err
		}
		keys = append(keys, m.getTokenKey(token))
		if err == nil {
			keys = append(keys, m.getTokenDetailKey(mapping.accessID), m.getTokenExtraKey(mapping.accessID))
		}
	}
	if err := m.storage.Delete(ctx, keys...); err != nil {
		return fmt.Errorf("%w: %v", derror.ErrStorageUnavailable, err)
	}
	return nil
}
