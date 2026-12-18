package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/Zany2/dtoken-go/config"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestManagerSharedLoginRejectsMismatchedTerminalMetadata verifies sharing trusts the token mapping instead of stale terminal fields. TestManagerSharedLoginRejectsMismatchedTerminalMetadata 验证共享登录以 Token 映射为身份真值，不信任错位终端字段。
func TestManagerSharedLoginRejectsMismatchedTerminalMetadata(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.IsConcurrent = true
		cfg.IsShare = false
		cfg.AutoRenew = false
		cfg.ActiveTimeout = config.NoLimit
	})

	loginID := "shared-terminal-owner"
	sharedCandidate, err := mgr.Login(ctx, loginID, "web", "browser")
	if err != nil {
		t.Fatalf("Login(shared candidate) error = %v", err)
	}
	mismatchedToken, err := mgr.Login(ctx, loginID, "mobile", "phone")
	if err != nil {
		t.Fatalf("Login(mismatched candidate) error = %v", err)
	}

	sess, err := mgr.GetSession(ctx, loginID)
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}
	for i := range sess.TerminalInfos {
		if sess.TerminalInfos[i].Token == mismatchedToken {
			sess.TerminalInfos[i].LoginID = "mismatched-terminal-owner"
			sess.TerminalInfos[i].Device = "web"
			sess.TerminalInfos[i].DeviceID = "browser"
		}
	}
	if err = mgr.saveToStorage(ctx, mgr.getSessionKey(loginID), *sess); err != nil {
		t.Fatalf("save mismatched session error = %v", err)
	}

	mgr.config.IsShare = true
	sharedToken, err := mgr.Login(ctx, loginID, "web", "browser")
	if err != nil {
		t.Fatalf("shared Login() error = %v", err)
	}
	if sharedToken != sharedCandidate {
		t.Fatalf("shared Login() token = %q, want valid candidate %q", sharedToken, sharedCandidate)
	}

	info, err := mgr.GetTokenInfo(ctx, mismatchedToken)
	if err != nil {
		t.Fatalf("GetTokenInfo(mismatched candidate) error = %v", err)
	}
	if info.LoginID != loginID || info.Device != "mobile" || info.DeviceID != "phone" {
		t.Fatalf("mismatched candidate identity = %q/%q/%q, want %q/mobile/phone", info.LoginID, info.Device, info.DeviceID, loginID)
	}
	if mgr.storage.Exists(ctx, mgr.getSessionKey("mismatched-terminal-owner")) {
		t.Fatal("shared login created a session from mismatched terminal identity")
	}

	terminals, err := mgr.GetTerminalListByLoginID(ctx, loginID)
	if err != nil {
		t.Fatalf("GetTerminalListByLoginID() error = %v", err)
	}
	if len(terminals) != 2 || terminals[0].Token != sharedCandidate || terminals[1].Token != mismatchedToken {
		t.Fatalf("shared login should retain unneeded index entries: %+v", terminals)
	}
}

// TestManagerSharedLoginRejectsForeignSession verifies a foreign session cannot supply grants or redirect writes. TestManagerSharedLoginRejectsForeignSession 验证错位会话不能提供授权数据或重定向写入。
func TestManagerSharedLoginRejectsForeignSession(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, func(cfg *config.Config) {
		cfg.IsConcurrent = true
		cfg.IsShare = true
		cfg.AutoRenew = false
		cfg.ActiveTimeout = config.NoLimit
	})

	victimToken, err := mgr.Login(ctx, "session-key-victim", "mobile", "phone")
	if err != nil {
		t.Fatalf("Login(victim) error = %v", err)
	}
	ownerToken, err := mgr.Login(ctx, "session-key-owner", "web", "browser")
	if err != nil {
		t.Fatalf("Login(owner) error = %v", err)
	}

	ownerSession, err := mgr.GetSession(ctx, "session-key-owner")
	if err != nil {
		t.Fatalf("GetSession(owner) error = %v", err)
	}
	ownerSession.LoginID = "session-key-victim"
	ownerSession.Roles = []string{"admin"}
	ownerSession.Permissions = []string{"user:delete"}
	if err = mgr.saveToStorage(ctx, mgr.getSessionKey("session-key-owner"), *ownerSession); err != nil {
		t.Fatalf("save corrupted owner session error = %v", err)
	}

	before := captureTerminalLifecycle(t, mgr, ctx, []string{
		mgr.getSessionKey("session-key-owner"), mgr.getSessionKey("session-key-victim"),
		mgr.getTokenKey(ownerToken), mgr.getTokenKey(victimToken),
	})
	events := registerTerminalLifecycleEvents(mgr)
	if roles, permissions, err := mgr.GetRolesAndPermissions(ctx, "session-key-owner"); !errors.Is(err, derror.ErrInvalidToken) || roles != nil || permissions != nil {
		t.Fatalf("foreign grants = %v, %v, %v", roles, permissions, err)
	}
	if token, err := mgr.Login(ctx, "session-key-owner", "web", "browser"); !errors.Is(err, derror.ErrInvalidToken) || token != "" {
		t.Fatalf("shared login = %q, %v", token, err)
	}
	if len(events()) != 0 {
		t.Fatal("rejected session emitted lifecycle events")
	}
	assertTerminalLifecycleUnchanged(t, mgr, ctx, before)
}

// TestManagerGetTokenAndShareHandlesNilSession verifies the internal sharing helper safely handles a missing session. TestManagerGetTokenAndShareHandlesNilSession 验证内部共享辅助方法可安全处理空 Session。
func TestManagerGetTokenAndShareHandlesNilSession(t *testing.T) {
	mgr := newTestManager(t, nil)
	shared, err := mgr.getTokenAndShare(context.Background(), nil, "web", "browser", nil)
	if err != nil || shared.Token != "" {
		t.Fatalf("getTokenAndShare(nil) = %q, %v, want empty token and nil error", shared.Token, err)
	}
}
