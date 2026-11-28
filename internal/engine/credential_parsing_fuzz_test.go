package engine

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	djson "github.com/Zany2/dtoken-go/codec/json"
	derror "github.com/Zany2/dtoken-go/errors"
)

// FuzzTokenMapping checks storage representation parity and lossless identity parsing. FuzzTokenMapping 验证存储表示一致性与身份解析无损。
func FuzzTokenMapping(f *testing.F) {
	for _, seed := range []string{"", "KICK_OUT", "LOGOUT", "dtm:1:id\naccount", "dtm:2:id\n账号\n:用户", "dtr:1:id\naccount", "dtm:2:\naccount", "dtm:2:id\n", "\xff\x00"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		text, textErr := readTokenMapping(input)
		binary, binaryErr := readTokenMapping([]byte(input))
		if text != binary || !errors.Is(textErr, binaryErr) {
			t.Fatalf("storage representations disagree: %+v/%v, %+v/%v", text, textErr, binary, binaryErr)
		}
		if textErr != nil {
			if text != (tokenMapping{}) {
				t.Fatal("failed parse returned identity")
			}
			return
		}
		if text.accessID == "" || text.loginID == "" {
			t.Fatal("accepted empty identity")
		}
		record := &tokenRecord{TokenInfo: TokenInfo{LoginID: text.loginID}, AccessID: text.accessID, Revoked: text.revoked}
		if encoded := encodeTokenMapping(record); encoded != input {
			t.Fatalf("identity changed during round trip: %q => %q", input, encoded)
		}
	})
}

// FuzzTokenRecord checks malformed lengths and numeric fields without relaxing metadata validation. FuzzTokenRecord 验证异常长度与数值字段，不放宽元数据校验。
func FuzzTokenRecord(f *testing.F) {
	valid := encodeTokenRecord(&tokenRecord{TokenInfo: TokenInfo{AuthType: "user", LoginID: "账号:\x00", CreateTime: 42, Timeout: -1, ActiveTimeout: -1}, AccessID: "id", TerminalIndex: 7, HasExtra: true})
	for _, seed := range []string{"", valid, valid + "tail", valid[:len(valid)-1], "dtk:2:999999999999999999999999:", "dtk:2:-1:x", "dtk:3:"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		record, err := decodeTokenRecord(input)
		if err != nil {
			if record != nil || !errors.Is(err, derror.ErrInvalidToken) {
				t.Fatalf("invalid decode = %+v, %v", record, err)
			}
			return
		}
		if record == nil || record.LoginID == "" || record.CreateTime < 0 || record.TerminalIndex < 0 || record.Timeout < -1 || record.ActiveTimeout < -1 || record.HasExtra && record.AccessID == "" {
			t.Fatalf("invalid metadata accepted: %+v", record)
		}
		again, err := decodeTokenRecord(encodeTokenRecord(record))
		if err != nil || !reflect.DeepEqual(again, record) {
			t.Fatalf("metadata round trip = %+v, %v", again, err)
		}
	})
}

// FuzzActiveValue checks timestamp and override boundaries across string and byte adapters. FuzzActiveValue 验证字符串与字节适配器中的时间戳及覆盖值边界。
func FuzzActiveValue(f *testing.F) {
	for _, seed := range []string{"", "0", "42", "42,-1", "42,30", "42,0", "-1,30", "42,-2", "9223372036854775807,9223372036854775807", "9223372036854775808", "42,30,1", "NaN"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		at, timeout, err := decodeActiveValue(input)
		byteAt, byteTimeout, byteErr := decodeActiveValue([]byte(input))
		if at != byteAt || timeout != byteTimeout || !errors.Is(err, byteErr) {
			t.Fatal("activity representations disagree")
		}
		if err != nil {
			if at != 0 || timeout != 0 || !errors.Is(err, derror.ErrInvalidToken) {
				t.Fatalf("failed activity = %d, %d, %v", at, timeout, err)
			}
			return
		}
		if at < 0 || timeout < -1 {
			t.Fatalf("invalid activity accepted: %d, %d", at, timeout)
		}
		nextAt, nextTimeout, nextErr := decodeActiveValue(encodeActiveValue(at, timeout))
		if nextErr != nil || at != nextAt || timeout != nextTimeout {
			t.Fatalf("activity round trip = %d, %d, %v", nextAt, nextTimeout, nextErr)
		}
	})
}

// FuzzTokenSnapshotInput checks offline conversion without mutating source bytes or publishing partial plans. FuzzTokenSnapshotInput 验证离线转换不修改源字节、不返回部分失败计划。
func FuzzTokenSnapshotInput(f *testing.F) {
	for _, seed := range []string{"", "null", "{}", "KICK_OUT", "dtm:2:id\naccount", "dtk:2:99999999999999999:", `{"loginId":"account","authType":"user","timeout":60,"activeTimeout":-1,"createTime":42}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		original := bytes.Clone(input)
		values := map[string]any{"token:credential": input}
		changes, err := UpgradeTokenSnapshot(context.Background(), djson.NewJSONSerializer(), "user", values)
		if !bytes.Equal(input, original) || len(values) != 1 || !bytes.Equal(values["token:credential"].([]byte), original) {
			t.Fatal("conversion changed source snapshot")
		}
		if err != nil {
			if changes != nil {
				t.Fatal("failed conversion returned a partial plan")
			}
			return
		}
		for key, change := range changes {
			if _, exists := values[change.TTLSource]; !exists {
				t.Fatalf("%s has missing TTL source %q", key, change.TTLSource)
			}
			values[key] = change.Value
		}
		if tokenStateError(TokenState(input)) != nil {
			return
		}
		mapping, err := readTokenMapping(values["token:credential"])
		if err != nil {
			t.Fatalf("converted primary record = %v", err)
		}
		detail, err := storedTokenString(values["token-detail:"+mapping.accessID])
		if err != nil {
			t.Fatal(err)
		}
		record, err := decodeTokenRecord(detail)
		if err != nil || record.LoginID != mapping.loginID || record.AccessID != mapping.accessID || record.AuthType != "user" || record.Revoked != mapping.revoked {
			t.Fatalf("converted ownership = %+v, %v", record, err)
		}
	})
}
