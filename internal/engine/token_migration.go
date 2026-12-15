package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// TokenMigrationValue describes a changed value and the snapshot key supplying its deadline. TokenMigrationValue 描述变更值及提供其截止时间的快照键。
type TokenMigrationValue struct {
	// Value contains the converted storage payload. Value 包含转换后的存储载荷。
	Value any
	// TTLSource identifies a namespace-relative source key. TTLSource 标识命名空间内的相对源键。
	TTLSource string
}

// UpgradeTokenSnapshot converts credential payloads without storage access; keys are namespace-relative and authType must be normalized. UpgradeTokenSnapshot 不访问存储地转换凭据载荷；键须为命名空间内相对键，authType 须已规范化。
func UpgradeTokenSnapshot(ctx context.Context, codec adapter.Codec, authType string, values map[string]any) (map[string]TokenMigrationValue, error) {
	if utils.IsNil(codec) || authType == "" {
		return nil, derror.ErrInvalidParam
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var keys []string
	for key := range values {
		// Details, extensions and activity are reached through their primary records. 详情、扩展和活跃记录由对应主记录定位。
		if strings.HasPrefix(key, config.TokenKeyPrefix) || strings.HasPrefix(key, RefreshTokenKeyPrefix) || strings.HasPrefix(key, SessionKeyPrefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	// migrationToken retains the source identity and the verified layout until refresh conversion. migrationToken 在刷新转换前保留源身份和已核对的存储格式。
	type migrationToken struct {
		original   *tokenRecord
		upgradedID string // upgradedID keeps the original record intact for refresh matching. upgradedID 保留原记录供刷新绑定匹配。
		mapped     bool   // mapped indicates a verified separate detail. mapped 表示已核对独立详情。
		current    bool   // current indicates an already canonical mapping. current 表示主映射已是当前格式。
	}
	tokens := make(map[string]migrationToken)
	refreshes := make(map[string]*refreshTokenRecord)
	usedIDs := make(map[string]bool)

	// Decode all identities before assigning IDs, retaining original binding semantics. 分配标识前先解码所有身份，保留原有绑定判定语义。
	for i, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var err error
		switch {
		case strings.HasPrefix(key, config.TokenKeyPrefix):
			if key == config.TokenKeyPrefix {
				err = derror.ErrInvalidToken
				break
			}
			var raw []byte
			raw, err = utils.ToBytes(values[key])
			if err != nil {
				break
			}
			if tokenStateError(TokenState(raw)) != nil {
				continue
			}
			var record *tokenRecord
			current := strings.HasPrefix(string(raw), tokenMappingPrefix) || strings.HasPrefix(string(raw), tokenRevokedPrefix)
			mapped := current || strings.HasPrefix(string(raw), "dtm:1:")
			if mapped {
				var mapping tokenMapping
				mapping, err = readMigrationTokenMapping(string(raw))
				if err == nil {
					var detail string
					detail, err = storedTokenString(values["token-detail:"+mapping.accessID])
					if err == nil {
						record, err = decodeTokenRecord(detail)
						if err == nil && !migrationMappingMatches(string(raw), mapping, record) {
							err = derror.ErrInvalidToken
						}
					}
				}
			} else if strings.HasPrefix(string(raw), "dtk:") {
				record, err = decodeTokenRecord(string(raw))
			} else {
				record = &tokenRecord{}
				err = codec.Decode(raw, record)
				if err == nil && !validTokenRecordFields(record) {
					err = derror.ErrInvalidToken
				}
			}
			if err != nil {
				break
			}
			if record.AuthType != "" && record.AuthType != authType || record.HasExtra && record.Extra != nil || strings.Contains(record.AccessID, "\n") {
				err = derror.ErrInvalidToken
				break
			}

			if record.AccessID != "" && usedIDs[record.AccessID] {
				err = fmt.Errorf("%w: duplicate access lifecycle", derror.ErrInvalidToken)
				break
			}
			tokens[key] = migrationToken{original: record, upgradedID: record.AccessID, mapped: mapped, current: current}
			if record.AccessID != "" {
				usedIDs[record.AccessID] = true
			}
		case strings.HasPrefix(key, TokenRefreshKeyPrefix):
			// Reverse mappings are checked after forward records have been decoded. 正向记录解码完成后再核对反向映射。
			continue
		case strings.HasPrefix(key, RefreshTokenKeyPrefix):
			info := &refreshTokenRecord{}
			err = decodeMigrationValue(codec, values[key], info)
			if err != nil {
				break
			}
			if key == RefreshTokenKeyPrefix || info.LoginID == "" || info.AccessToken == "" || strings.Contains(info.AccessID, "\n") ||
				info.AuthType != "" && info.AuthType != authType || info.CreateTime < 0 || info.AccessTTL < -1 || info.ActiveTTL < -1 || info.ExpiresIn < -1 {
				err = derror.ErrInvalidRefreshToken
				break
			}
			refreshes[key] = info
		case strings.HasPrefix(key, SessionKeyPrefix):
			var sess *Session
			err = decodeMigrationValue(codec, values[key], &sess)
			if err != nil {
				break
			}
			loginID := strings.TrimPrefix(key, SessionKeyPrefix)
			if sess == nil || loginID == "" || sess.AuthType != "" && sess.AuthType != authType || sess.LoginID != "" && sess.LoginID != loginID || sess.CreateTime < 0 || sess.HistoryTerminalCount < 0 {
				err = derror.ErrInvalidToken
			}
		}
		if err != nil {
			return nil, fmt.Errorf("credential preflight record %d: %w", i+1, err)
		}
	}
	for _, info := range refreshes {
		if info.AccessID != "" {
			usedIDs[info.AccessID] = true
		}
	}
	newID := func() string {
		for {
			id := rand.Text()
			_, extraExists := values["token-extra:"+id]
			_, detailExists := values["token-detail:"+id]
			if !usedIDs[id] && !extraExists && !detailExists {
				usedIDs[id] = true
				return id
			}
		}
	}
	changes := make(map[string]TokenMigrationValue)

	// Preserve existing lifecycle IDs and detach inline Extra with the access deadline. 保留已有生命周期标识，分离内联 Extra 并沿用访问凭据截止时间。
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		token, ok := tokens[key]
		if !ok {
			continue
		}
		record := *token.original
		record.AuthType = authType
		if record.AccessID == "" {
			record.AccessID = newID()
			token.upgradedID = record.AccessID
			tokens[key] = token
		}
		extraKey := "token-extra:" + record.AccessID
		if record.HasExtra {
			var extra map[string]any
			if err := decodeMigrationValue(codec, values[extraKey], &extra); err != nil {
				return nil, fmt.Errorf("credential extension: %w", err)
			}
			if extra == nil {
				return nil, fmt.Errorf("%w: missing credential extension", derror.ErrInvalidToken)
			}
		}
		if record.Extra != nil {
			if _, exists := values[extraKey]; exists {
				return nil, fmt.Errorf("%w: extension key is occupied", derror.ErrInvalidToken)
			}
			encoded, err := codec.Encode(record.Extra)
			if err != nil {
				return nil, err
			}
			changes[extraKey] = TokenMigrationValue{Value: bytes.Clone(encoded), TTLSource: key}
			record.Extra, record.HasExtra = nil, true
		}
		detailKey := "token-detail:" + record.AccessID
		if token.mapped {
			// Only the mapping's verified detail may be normalized in place, using its own deadline. 仅允许规范化映射已核对的详情，沿用详情自身截止时间。
			if token.original.AuthType == "" {
				changes[detailKey] = TokenMigrationValue{Value: encodeTokenRecord(&record), TTLSource: detailKey}
			}
		} else {
			detail := encodeTokenRecord(&record)
			if value, exists := values[detailKey]; !exists {
				changes[detailKey] = TokenMigrationValue{Value: detail, TTLSource: key}
			} else if existing, err := storedTokenString(value); err != nil || existing != detail {
				return nil, fmt.Errorf("%w: detail key is occupied", derror.ErrInvalidToken)
			}
		}
		if !token.current {
			changes[key] = TokenMigrationValue{Value: encodeTokenMapping(&record), TTLSource: key}
		}
		activeKey := ActivePrefix + strings.TrimPrefix(key, config.TokenKeyPrefix)
		if value, exists := values[activeKey]; exists {
			at, duration, err := decodeActiveValue(value)
			if err != nil {
				return nil, err
			}
			if duration != record.ActiveTimeout {
				changes[activeKey] = TokenMigrationValue{Value: encodeActiveValue(at, record.ActiveTimeout), TTLSource: activeKey}
			}
		} else if record.ActiveTimeout == config.NoLimit {
			// Old disabled policies had no marker; preserve that policy with the access deadline. 旧禁用策略没有活跃标记，沿访问凭据截止时间补充该策略。
			changes[activeKey] = TokenMigrationValue{Value: encodeActiveValue(record.CreateTime, config.NoLimit), TTLSource: key}
		}
	}

	// Only matching original lifecycles share the new ID; expired or replaced access credentials stay detached. 仅原生命周期匹配时共用新标识；已过期或被替换的访问凭据保持分离。
	for i, key := range keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.HasPrefix(key, TokenRefreshKeyPrefix) {
			value, err := utils.ToBytes(values[key])
			if err != nil || len(value) == 0 || key == TokenRefreshKeyPrefix {
				return nil, derror.ErrInvalidRefreshToken
			}
			if info := refreshes[RefreshTokenKeyPrefix+string(value)]; info != nil && info.AccessToken != strings.TrimPrefix(key, TokenRefreshKeyPrefix) {
				return nil, fmt.Errorf("%w: reverse binding disagrees with refresh record", derror.ErrInvalidRefreshToken)
			}
			continue
		}
		original := refreshes[key]
		if original == nil {
			continue
		}
		info := *original
		info.AuthType = authType
		if info.AccessID == "" {
			access := tokens[config.TokenKeyPrefix+info.AccessToken]
			if refreshMatchesAccessRecord(original, access.original) {
				info.AccessID = access.upgradedID
			} else {
				info.AccessID = newID()
			}
		}
		if info.AccessID != original.AccessID || info.AuthType != original.AuthType {
			encoded, err := codec.Encode(&info)
			if err != nil {
				return nil, fmt.Errorf("refresh migration record %d: %w", i+1, err)
			}
			changes[key] = TokenMigrationValue{Value: bytes.Clone(encoded), TTLSource: key}
		}
	}
	// The last codec call may have observed cancellation during conversion. 最后一条记录编解码期间也可能发生取消。
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return changes, nil
}

// decodeMigrationValue decodes a required snapshot value through the source Codec. decodeMigrationValue 通过源 Codec 解码必需的快照值。
func decodeMigrationValue(codec adapter.Codec, value any, target any) error {
	if value == nil {
		return derror.ErrKeyNotFound
	}
	raw, err := utils.ToBytes(value)
	if err != nil {
		return err
	}
	return codec.Decode(raw, target)
}

// readMigrationTokenMapping accepts the retired mode-based format only during offline conversion. readMigrationTokenMapping 仅在离线转换时接受旧的模式格式。
func readMigrationTokenMapping(data string) (tokenMapping, error) {
	if !strings.HasPrefix(data, "dtm:1:") {
		return readTokenMapping(data)
	}
	if len(data) < 9 || data[7] != ':' || !strings.ContainsRune("inar", rune(data[6])) {
		return tokenMapping{}, derror.ErrInvalidToken
	}
	accessID, loginID, ok := strings.Cut(data[8:], "\n")
	if !ok || accessID == "" || loginID == "" {
		return tokenMapping{}, derror.ErrInvalidToken
	}
	return tokenMapping{accessID: accessID, loginID: loginID, revoked: data[6] == 'r'}, nil
}

// migrationMappingMatches validates old policy metadata before dropping its redundant mode. migrationMappingMatches 删除冗余模式前校验旧策略元数据。
func migrationMappingMatches(data string, mapping tokenMapping, record *tokenRecord) bool {
	if record.AccessID != mapping.accessID || record.LoginID != mapping.loginID || record.Revoked != mapping.revoked {
		return false
	}
	if !strings.HasPrefix(data, "dtm:1:") {
		return encodeTokenMapping(record) == data
	}
	mode := byte('i')
	switch {
	case record.Revoked:
		mode = 'r'
	case record.ActiveTimeout < 0:
		mode = 'n'
	case record.ActiveTimeout > 0:
		mode = 'a'
	}
	return data[6] == mode
}
