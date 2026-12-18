package engine

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// TestLoginReusesExtraEncoding checks encoding counts, nil versus empty maps, and custom Codec buffer reuse. TestLoginReusesExtraEncoding 验证编码次数、nil 与空映射区别及自定义 Codec 缓冲复用。
func TestLoginReusesExtraEncoding(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		extra map[string]any
	}{
		{"nil", nil},
		{"empty", map[string]any{}},
		{"payload", map[string]any{"payload": strings.Repeat("内容", 1024)}},
	} {
		for _, withTerminal := range []bool{false, true} {
			t.Run(tc.name+"/terminal="+testBoolName(withTerminal), func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent = true
					cfg.IsShare = true
				})
				codec := &loginExtraEncodingCodec{Codec: m.serializer, scratch: make([]byte, 0, 64*1024)}
				m.serializer = codec
				original, err := m.Login(ctx, "encoded-extra", "web")
				if err != nil {
					t.Fatal(err)
				}
				codec.maps = 0
				opts := LoginOptions{LoginID: "encoded-extra", Device: "web", Extra: tc.extra}
				wantEncodes := 0
				if tc.extra != nil {
					wantEncodes++
				}
				if withTerminal {
					opts.TerminalExtra = map[string]any{"terminal": "different bytes overwrite the reusable map buffer"}
					wantEncodes++
				}
				token, err := m.LoginWithOptions(ctx, opts)
				if err != nil {
					t.Fatal(err)
				}
				if codec.maps != wantEncodes {
					t.Fatalf("standalone map encodes = %d, want %d", codec.maps, wantEncodes)
				}
				if (token == original) != (tc.extra == nil && !withTerminal) {
					t.Fatal("explicit extensions changed the shared-login policy")
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil || record.HasExtra != (tc.extra != nil) {
					t.Fatalf("extension presence = %+v, %v", record, err)
				}
				if m.storage.Exists(ctx, m.getTokenExtraKey(record.AccessID)) != (tc.extra != nil) {
					t.Fatal("nil and empty extensions were conflated")
				}
				info, err := m.GetTokenInfo(ctx, token)
				if err != nil || !reflect.DeepEqual(info.Extra, tc.extra) {
					t.Fatalf("token extensions = %+v, %v", info, err)
				}
				sess, err := m.getSession(ctx, opts.LoginID)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, terminal := range sess.TerminalInfos {
					if terminal.Token == token {
						found = true
						if !reflect.DeepEqual(terminal.Extra, opts.TerminalExtra) {
							t.Fatalf("terminal extensions = %+v", terminal.Extra)
						}
					}
				}
				if !found {
					t.Fatal("login terminal missing")
				}
			})
		}
	}
}

// TestRefreshLoginReusesExtraEncoding checks both initial issuance and rotation through the common login path. TestRefreshLoginReusesExtraEncoding 验证初次签发和刷新轮换均复用共用登录路径的编码结果。
func TestRefreshLoginReusesExtraEncoding(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, nil)
	codec := &loginExtraEncodingCodec{Codec: m.serializer, scratch: make([]byte, 0, 1024)}
	m.serializer = codec
	extra := map[string]any{"payload": "preserved through rotation"}
	pair, err := m.LoginWithRefreshTokenOptions(ctx, RefreshTokenOptions{LoginOptions: LoginOptions{
		LoginID: "encoded-refresh", Extra: extra, TerminalExtra: map[string]any{"terminal": "web"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if codec.maps != 2 {
		t.Fatalf("initial standalone map encodes = %d, want 2", codec.maps)
	}
	codec.maps = 0
	rotated, err := m.RefreshToken(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if codec.maps != 2 {
		t.Fatalf("rotation standalone map encodes = %d, want 2", codec.maps)
	}
	info, err := m.GetTokenInfo(ctx, rotated.AccessToken)
	if err != nil || !reflect.DeepEqual(info.Extra, extra) {
		t.Fatalf("rotated extensions = %+v, %v", info, err)
	}
}

// TestPreparedExtraDistinguishesEmptyBytesFromAbsentArgument keeps successful empty Codec results from triggering a second encoding. TestPreparedExtraDistinguishesEmptyBytesFromAbsentArgument 保证成功的空编码结果不会触发第二次编码。
func TestPreparedExtraDistinguishesEmptyBytesFromAbsentArgument(t *testing.T) {
	for _, data := range [][]byte{nil, {}} {
		t.Run(testBoolName(data == nil), func(t *testing.T) {
			ctx := context.Background()
			m := newTestManager(t, nil)
			codec := &loginExtraEncodingCodec{Codec: m.serializer}
			m.serializer = codec
			record := tokenRecord{TokenInfo: TokenInfo{AuthType: m.config.AuthType, LoginID: "empty-codec", Timeout: 60, Extra: map[string]any{}}, AccessID: "empty-extra", TerminalIndex: 1}
			ok, err := m.createTokenRecord(ctx, "empty-encoded-token", &record, time.Minute, data)
			if err != nil || !ok || !record.HasExtra || codec.maps != 0 {
				t.Fatalf("publication=%v error=%v hasExtra=%v encodes=%d", ok, err, record.HasExtra, codec.maps)
			}
			value, err := m.storage.Get(ctx, m.getTokenExtraKey(record.AccessID))
			if err != nil || value == nil {
				t.Fatalf("prepared bytes missing: %#v, %v", value, err)
			}
			stored, err := utils.ToBytes(value)
			if err != nil || !bytes.Equal(stored, data) {
				t.Fatalf("prepared bytes changed: %#v, %v", value, err)
			}
		})
	}
}

// TestPreparedExtraPublicationFailureCleansCandidate keeps storage failures on the existing cleanup path. TestPreparedExtraPublicationFailureCleansCandidate 保证预编码扩展的存储失败仍走原有候选清理路径。
func TestPreparedExtraPublicationFailureCleansCandidate(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []string{"extra", "detail", "primary"} {
		t.Run(stage, func(t *testing.T) {
			m := newTestManager(t, nil)
			const token, accessID, loginID = "failed-encoded-token", "failed-access-id", "failed-extra-login"
			keys := map[string]string{
				"extra": m.getTokenExtraKey(accessID), "detail": m.getTokenDetailKey(accessID), "primary": m.getTokenKey(token),
			}
			base := m.storage
			m.storage = &retirementCostStorage{Storage: base, gets: make(map[string]int), failSetKey: keys[stage]}
			codec := &loginExtraEncodingCodec{Codec: m.serializer}
			m.serializer = codec
			events := registerTerminalLifecycleEvents(m)
			got, err := m.loginWithOptionsInternal(ctx, LoginOptions{LoginID: loginID, Token: token, Extra: map[string]any{"payload": "data"}}, loginInternalOptions{accessID: accessID})
			if got != "" || !errors.Is(err, derror.ErrStorageUnavailable) || codec.maps != 1 {
				t.Fatalf("failed login=%q error=%v encodes=%d", got, err, codec.maps)
			}
			for _, key := range []string{keys["extra"], keys["detail"], keys["primary"], m.getSessionKey(loginID)} {
				if base.Exists(ctx, key) {
					t.Fatalf("failed publication left %q", key)
				}
			}
			if len(events()) != 0 {
				t.Fatal("failed publication emitted success events")
			}
		})
	}
}

// TestLoginReportsCleanupFailures preserves both errors when publication and its cleanup fail. TestLoginReportsCleanupFailures 验证发布与清理同时失败时保留两项错误。
func TestLoginReportsCleanupFailures(t *testing.T) {
	ctx := context.Background()
	for _, stage := range []string{"detail", "reverse index"} {
		t.Run(stage, func(t *testing.T) {
			m := newTestManager(t, nil)
			const token, accessID = "cleanup-candidate", "cleanup-access"
			store := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int)}
			primary, secondary := "injected state write failure", "injected cleanup failure"
			if stage == "detail" {
				store.failSetKey = m.getTokenDetailKey(accessID)
				store.failDeleteKey = m.getTokenExtraKey(accessID)
			} else {
				store.failDeleteKey = m.getTokenRefreshKey(token)
				store.failGetKey = m.getTokenKey(token)
				primary, secondary = "injected cleanup failure", "injected read failure"
			}
			m.storage = store
			events := registerTerminalLifecycleEvents(m)
			opts := LoginOptions{LoginID: "cleanup-errors", Token: token, Extra: map[string]any{"key": "value"}}
			got, err := m.loginWithOptionsInternal(ctx, opts, loginInternalOptions{accessID: accessID})
			if got != "" || !errors.Is(err, derror.ErrStorageUnavailable) || !strings.Contains(err.Error(), primary) || !strings.Contains(err.Error(), secondary) {
				t.Fatalf("publication result = %q, %v; want both errors", got, err)
			}
			if len(events()) != 0 || store.Exists(ctx, m.getSessionKey(opts.LoginID)) {
				t.Fatal("failed publication reported success or retained a new Session")
			}
		})
	}
}

// loginExtraEncodingCodec uses a custom wire prefix and reuses the buffer for standalone map encodings. loginExtraEncodingCodec 使用自定义数据前缀，并在独立映射编码间复用缓冲区。
type loginExtraEncodingCodec struct {
	adapter.Codec
	maps    int
	scratch []byte
}

// Encode counts standalone maps and makes their previous byte slices invalid on the next map encoding. Encode 统计独立映射，并在下一次映射编码时覆盖先前返回的字节。
func (c *loginExtraEncodingCodec) Encode(value any) ([]byte, error) {
	encoded, err := c.Codec.Encode(value)
	if err != nil {
		return nil, err
	}
	data := append([]byte("custom:"), encoded...)
	if _, ok := value.(map[string]any); ok {
		c.maps++
		c.scratch = append(c.scratch[:0], data...)
		return c.scratch, nil
	}
	return data, nil
}

// Decode verifies that persistence preserves the configured Codec format. Decode 验证持久化保留所配置的 Codec 格式。
func (c *loginExtraEncodingCodec) Decode(data []byte, target any) error {
	encoded, ok := bytes.CutPrefix(data, []byte("custom:"))
	if !ok {
		return errors.New("custom codec prefix missing")
	}
	return c.Codec.Decode(encoded, target)
}
