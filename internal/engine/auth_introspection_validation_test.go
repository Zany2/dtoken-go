package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
)

// TestManagerIntrospectionRejectsTokenExpiredBeforeTTLLookup verifies a token cannot remain active after disappearing between storage reads. TestManagerIntrospectionRejectsTokenExpiredBeforeTTLLookup 验证 Token 在两次存储读取之间消失后不会仍被判定为活跃。
func TestManagerIntrospectionRejectsTokenExpiredBeforeTTLLookup(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	token, err := mgr.LoginWithOptions(ctx, LoginOptions{LoginID: "introspection-expiry-boundary", Device: "web", DeviceID: "browser", Extra: map[string]any{"k": "v"}})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	record, err := mgr.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	counted := &managerGetCountingStorage{Storage: mgr.storage}
	mgr.storage = &managerIntrospectionExpireAfterReadStorage{
		Storage:  counted,
		tokenKey: mgr.getTokenKey(token),
	}
	result, err := mgr.IntrospectToken(ctx, token)
	if err != nil {
		t.Fatalf("IntrospectToken() error = %v", err)
	}
	if counted.getCount(mgr.getTokenExtraKey(record.AccessID)) != 0 {
		t.Fatal("inactive introspection read token extensions")
	}
	if result.Active || result.Error != "invalid_token" || result.ExpiresIn != 0 {
		t.Fatalf("IntrospectToken(expired during lookup) = %+v, want inactive invalid_token", result)
	}
}

// TestManagerIntrospectionRejectsForeignAuthType verifies foreign payloads cannot be adopted by the current namespace. TestManagerIntrospectionRejectsForeignAuthType 验证当前命名空间不能接管其他认证体系载荷。
func TestManagerIntrospectionRejectsForeignAuthType(t *testing.T) {
	ctx := context.Background()
	mgr := newTestManager(t, nil)
	token, err := mgr.Login(ctx, "introspection-auth-type", "web", "browser")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	tokenInfo, err := mgr.getTokenRecord(ctx, token)
	if err != nil {
		t.Fatalf("getTokenInfo() error = %v", err)
	}
	tokenInfo.AuthType = "foreign-auth-type:"
	if err = updateTestTokenRecord(ctx, mgr, token, tokenInfo); err != nil {
		t.Fatalf("save mismatched token info error = %v", err)
	}
	if _, err := mgr.GetTokenInfo(ctx, token); !errors.Is(err, derror.ErrInvalidToken) {
		t.Fatalf("GetTokenInfo(foreign namespace) error = %v, want ErrInvalidToken", err)
	}

	result, err := mgr.IntrospectToken(ctx, token)
	if err != nil {
		t.Fatalf("IntrospectToken() error = %v", err)
	}
	if result.Active {
		t.Fatalf("IntrospectToken() = %+v, want inactive foreign record", result)
	}
}

// TestIntrospectionRechecksAfterProvider rejects a stale result even when the token text and account are unchanged. TestIntrospectionRechecksAfterProvider 验证即使 Token 与账号相同也不会返回旧登录的自省结果。
func TestIntrospectionRechecksAfterProvider(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"expired", "revoked", "reused", "kickout", "replaced", "timeout", "read failure"} {
		t.Run(state, func(t *testing.T) {
			m := newTestManager(t, nil)
			token, err := m.LoginWithOptions(ctx, LoginOptions{
				LoginID: "inspect", Device: "web", DeviceID: "browser", Extra: map[string]any{"tenant": "original"},
			})
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			key := m.getTokenKey(token)
			storage := &retirementCostStorage{Storage: m.storage, gets: make(map[string]int)}
			m.storage = storage
			want := "invalid_token"
			m.accessProvider = AccessProviderFunc{
				PermissionFunc: func(context.Context, AccessSubject) ([]string, error) {
					return []string{"read"}, nil
				},
				RoleFunc: func(context.Context, AccessSubject) ([]string, error) {
					var err error
					switch state {
					case "expired":
						err = storage.Delete(ctx, key)
					case "revoked":
						record.Revoked = true
						err = updateTestTokenRecord(ctx, m, token, record)
					case "reused":
						record.AccessID += "-new"
						err = updateTestTokenRecord(ctx, m, token, record)
					case "kickout":
						want = derror.ErrTokenKickout.Error()
						err = storage.Set(ctx, key, string(TokenStateKickOut), time.Minute)
					case "replaced":
						want = derror.ErrTokenReplaced.Error()
						err = storage.Set(ctx, key, string(TokenStateReplaced), time.Minute)
					case "timeout":
						want = derror.ErrActiveTimeout.Error()
						err = storage.Set(ctx, key, string(TokenStateActiveTimeout), time.Minute)
					case "read failure":
						storage.failGetKey = key
					}
					return []string{"reader"}, err
				},
			}
			result, err := m.IntrospectToken(ctx, token)
			if storage.gets[key] != 2 {
				t.Fatalf("primary reads = %d, want 2", storage.gets[key])
			}
			if state == "read failure" {
				if result != nil || !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("final read failure = %+v, %v", result, err)
				}
			} else if err != nil || !reflect.DeepEqual(result, &TokenIntrospection{Error: want}) {
				t.Fatalf("late change = %+v, %v, want only %q", result, err, want)
			}
		})
	}
}

// TestIntrospectionMissingExtra distinguishes retirement from incomplete live credentials. TestIntrospectionMissingExtra 区分下线清理和有效凭据的扩展数据缺失。
func TestIntrospectionMissingExtra(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"live", "kickout"} {
		t.Run(state, func(t *testing.T) {
			m := newTestManager(t, nil)
			token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "inspect-extra", Extra: map[string]any{"k": "v"}})
			if err != nil {
				t.Fatal(err)
			}
			record, err := m.getTokenRecord(ctx, token)
			if err != nil {
				t.Fatal(err)
			}
			base := m.storage
			m.storage = &managerAccountSwapStorage{
				Storage: base, key: m.getSessionKey(record.LoginID),
				afterRead: func() error {
					if state == "kickout" {
						if err := base.Set(ctx, m.getTokenKey(token), string(TokenStateKickOut), time.Minute); err != nil {
							return err
						}
					}
					return base.Delete(ctx, m.getTokenExtraKey(record.AccessID))
				},
			}
			m.accessProvider = AccessProviderFunc{PermissionFunc: func(context.Context, AccessSubject) ([]string, error) {
				t.Fatal("missing Extra reached provider")
				return nil, nil
			}}
			result, err := m.IntrospectToken(ctx, token)
			if state == "live" {
				if result != nil || !errors.Is(err, derror.ErrKeyNotFound) {
					t.Fatalf("missing live Extra = %+v, %v", result, err)
				}
			} else if err != nil || !reflect.DeepEqual(result, &TokenIntrospection{Error: derror.ErrTokenKickout.Error()}) {
				t.Fatalf("retired credential = %+v, %v", result, err)
			}
		})
	}
}

// TestIntrospectionUsesCheckedActivityPolicy verifies that the policy used for validation is reported without a second activity read. TestIntrospectionUsesCheckedActivityPolicy 验证自省返回实际校验策略而不重复读取活跃记录。
func TestIntrospectionUsesCheckedActivityPolicy(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t, func(cfg *config.Config) {
		cfg.DynamicActiveTimeout, cfg.ActiveTimeout = true, 60
	})
	token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "inspect-policy", ActiveTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	key := m.getActiveKey(token)
	for _, tc := range []struct{ override, want int64 }{{0, 60}, {15, 15}, {-1, 0}} {
		if err := m.storage.Set(ctx, key, encodeActiveValue(time.Now().Unix(), tc.override), time.Minute); err != nil {
			t.Fatal(err)
		}
		counted := &managerGetCountingStorage{Storage: m.storage}
		m.storage = counted
		result, err := m.IntrospectToken(ctx, token)
		m.storage = counted.Storage
		if err != nil || result == nil || !result.Active || result.ActiveTimeout != tc.want || counted.getCount(key) != 1 {
			t.Fatalf("override %d: result=%+v error=%v activity reads=%d", tc.override, result, err, counted.getCount(key))
		}
	}

	// If the initial check times out, the successful locked recheck supplies the effective policy. 首次校验超时时，以锁内复核通过时的策略为准。
	if err := m.storage.Set(ctx, key, encodeActiveValue(time.Now().Add(-time.Minute).Unix(), 15), time.Minute); err != nil {
		t.Fatal(err)
	}
	base := m.storage
	m.storage = &managerAccountSwapStorage{
		Storage: base, key: m.getSessionKey("inspect-policy"),
		afterRead: func() error {
			return base.Set(ctx, key, encodeActiveValue(time.Now().Unix(), 45), time.Minute)
		},
	}
	if result, err := m.IntrospectToken(ctx, token); err != nil || result == nil || !result.Active || result.ActiveTimeout != 45 {
		t.Fatalf("locked recheck = %+v, %v", result, err)
	}
}

type managerIntrospectionExpireAfterReadStorage struct {
	adapter.Storage
	tokenKey string
}

func (s *managerIntrospectionExpireAfterReadStorage) Get(ctx context.Context, key string) (any, error) {
	value, err := s.Storage.Get(ctx, key)
	if err == nil && key == s.tokenKey {
		_ = s.Storage.Delete(ctx, key)
	}
	return value, err
}
