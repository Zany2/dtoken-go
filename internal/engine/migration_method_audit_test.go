package engine

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	adapter "github.com/Zany2/dtoken-go/contract"
)

// migrationAuditCodec injects conversion failures without changing snapshot data. migrationAuditCodec 注入转换故障而不修改快照数据。
type migrationAuditCodec struct {
	adapter.Codec
	encodes, failAt int
	err             error
	afterDecode     func()
}

// Encode fails at the requested conversion write. Encode 在指定的转换编码次数返回故障。
func (c *migrationAuditCodec) Encode(value any) ([]byte, error) {
	c.encodes++
	if c.encodes == c.failAt {
		return nil, c.err
	}
	return c.Codec.Encode(value)
}

// Decode optionally cancels the conversion after a real decode. Decode 在实际解码后可取消转换。
func (c *migrationAuditCodec) Decode(data []byte, target any) error {
	err := c.Codec.Decode(data, target)
	if c.afterDecode != nil {
		c.afterDecode()
	}
	return err
}

// copyMigrationAuditValues snapshots raw fixture bytes to detect in-place mutation. copyMigrationAuditValues 快照原始用例字节以检测原地修改。
func copyMigrationAuditValues(values map[string]any) map[string]any {
	copy := make(map[string]any, len(values))
	for key, value := range values {
		if data, ok := value.([]byte); ok {
			value = bytes.Clone(data)
		}
		copy[key] = value
	}
	return copy
}

// TestEngineSnapshotConversionFailuresPreserveInput checks failed conversion returns no partial changes or modified inputs. TestEngineSnapshotConversionFailuresPreserveInput 检查转换失败不返回部分变更且不修改输入。
func TestEngineSnapshotConversionFailuresPreserveInput(t *testing.T) {
	for _, scenario := range []string{"token Extra encode", "refresh encode", "disable encode", "token cancellation", "disable cancellation"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			codecErr := errors.New("audit conversion encode failure")
			codec := &migrationAuditCodec{Codec: jsoncodec.NewJSONSerializer(), failAt: 2, err: codecErr}
			values := make(map[string]any)
			for _, id := range []string{"a", "b"} {
				switch scenario {
				case "token Extra encode", "token cancellation":
					values["token:"+id] = migrationEncoded(t, tokenRecord{TokenInfo: TokenInfo{LoginID: id, Extra: map[string]any{"owner": id}}, AccessID: "life-" + id})
				case "refresh encode":
					values["refresh:"+id] = migrationEncoded(t, refreshTokenRecord{RefreshTokenInfo: RefreshTokenInfo{LoginID: id, AccessToken: id}, AccessID: "life-" + id})
				default:
					values["disable:"+id] = migrationEncoded(t, DisableInfo{DisableReason: id})
				}
			}
			wantErr := codecErr
			if scenario == "token cancellation" || scenario == "disable cancellation" {
				codec.afterDecode, wantErr = cancel, context.Canceled
			}
			before := copyMigrationAuditValues(values)
			var err error
			if scenario == "disable encode" || scenario == "disable cancellation" {
				var changes map[string]DisableMigrationValue
				changes, err = UpgradeDisableSnapshot(ctx, codec, values)
				if changes != nil {
					t.Fatal("failed conversion returned partial disable changes")
				}
			} else {
				var changes map[string]TokenMigrationValue
				changes, err = UpgradeTokenSnapshot(ctx, codec, "user:", values)
				if changes != nil {
					t.Fatal("failed conversion returned partial credential changes")
				}
			}
			if !errors.Is(err, wantErr) || !reflect.DeepEqual(values, before) {
				t.Fatalf("conversion error=%v, want %v; input preserved=%v", err, wantErr, reflect.DeepEqual(values, before))
			}
			if wantErr == codecErr && codec.encodes != 2 {
				t.Fatal("failure did not follow an earlier successful conversion")
			}
		})
	}
}

// TestEngineTokenSnapshotRejectsMalformedBoundaries checks malformed legacy structures and destination collisions. TestEngineTokenSnapshotRejectsMalformedBoundaries 检查畸形旧结构及目标键冲突。
func TestEngineTokenSnapshotRejectsMalformedBoundaries(t *testing.T) {
	codec := jsoncodec.NewJSONSerializer()
	legacy := tokenRecord{TokenInfo: TokenInfo{LoginID: "account", Extra: map[string]any{"owner": "account"}}, AccessID: "life"}
	for name, invalid := range map[string]map[string]any{
		"empty token suffix":        {"token:": migrationEncoded(t, legacy)},
		"wrong token type":          {"token:z": true},
		"corrupt refresh":           {"refresh:z": "{"},
		"corrupt session":           {"session:z": "{"},
		"occupied Extra":            {"token-extra:life": []byte(`{"other":true}`)},
		"occupied detail":           {"token-detail:life": "other"},
		"corrupt activity":          {"active:a": "invalid"},
		"empty reverse":             {"refresh:token:z": ""},
		"wrong reverse type":        {"refresh:token:z": true},
		"old mode invalid":          {"token:z": "dtm:1:x:life\naccount"},
		"old mode truncated":        {"token:z": "dtm:1:i"},
		"old mode missing identity": {"token:z": "dtm:1:i:life"},
	} {
		t.Run(name, func(t *testing.T) {
			values := map[string]any{"token:a": migrationEncoded(t, legacy), "custom:untouched": []byte("raw")}
			for key, value := range invalid {
				values[key] = value
			}
			before := copyMigrationAuditValues(values)
			changes, err := UpgradeTokenSnapshot(context.Background(), codec, "user:", values)
			if err == nil || changes != nil || !reflect.DeepEqual(values, before) {
				t.Fatalf("invalid snapshot changes=%v, error=%v, input preserved=%v", changes, err, reflect.DeepEqual(values, before))
			}
		})
	}
}
