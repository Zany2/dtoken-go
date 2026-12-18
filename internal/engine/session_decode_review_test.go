package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	base64codec "github.com/Zany2/dtoken-go/codec/base64"
	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestManagerSessionDecodeRejectsMissingIdentity verifies bundled codecs reject null and unidentified sessions. TestManagerSessionDecodeRejectsMissingIdentity 验证内置编解码器拒绝空值和缺少身份的会话。
func TestManagerSessionDecodeRejectsMissingIdentity(t *testing.T) {
	ctx := context.Background()
	for _, codec := range []adapter.Codec{jsoncodec.NewJSONSerializer(), base64codec.NewBase64Serializer()} {
		for _, state := range []string{"null", "missing auth type", "missing login ID"} {
			t.Run(codec.Name()+"/"+state, func(t *testing.T) {
				mgr := newTestManager(t, nil)
				mgr.serializer = codec
				id := "decode-session"
				token, err := mgr.Login(ctx, id, "web")
				if err != nil {
					t.Fatal(err)
				}
				var stored *Session
				switch state {
				case "missing auth type":
					stored = &Session{LoginID: id}
				case "missing login ID":
					stored = &Session{AuthType: mgr.config.AuthType}
				}
				key := mgr.getSessionKey(id)
				if err = mgr.saveToStorage(ctx, key, stored, time.Hour); err != nil {
					t.Fatal(err)
				}
				before := captureTerminalLifecycle(t, mgr, ctx, []string{key, mgr.getTokenKey(token)})
				sess, err := mgr.GetSession(ctx, id)
				if sess != nil || !errors.Is(err, derror.ErrInvalidToken) {
					t.Fatalf("invalid session = %+v, %v", sess, err)
				}
				if err = mgr.CheckLogin(ctx, token); err != nil {
					t.Fatalf("token authentication unexpectedly loaded invalid session: %v", err)
				}
				if err = mgr.RenewTimeout(ctx, token, time.Minute); !errors.Is(err, derror.ErrInvalidToken) {
					t.Fatalf("invalid session renewal = %v", err)
				}
				assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
			})
		}
	}
}
