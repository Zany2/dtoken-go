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
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/storage/memory"
)

// TestSharedLoginOnlyUpdatesCredentialLifetime verifies unchanged values, original policy and lifetime operations. TestSharedLoginOnlyUpdatesCredentialLifetime 验证原值、原登录策略及有效期操作。
func TestSharedLoginOnlyUpdatesCredentialLifetime(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		unlimited  bool
		sessionTTL time.Duration
		active     time.Duration
	}{
		{"finite short session", false, time.Minute, 30 * time.Second},
		{"finite long session", false, time.Hour, 30 * time.Second},
		{"finite permanent session", false, 0, 30 * time.Second},
		{"unlimited short session", true, time.Minute, 30 * time.Second},
		{"unlimited permanent session", true, 0, 30 * time.Second},
		{"disabled activity", false, time.Hour, -1},
	} {
		for _, native := range []bool{false, true} {
			t.Run(tc.name+"/native="+testBoolName(native), func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.IsConcurrent = true
					cfg.IsShare = true
					cfg.Timeout = 3600
					if tc.unlimited {
						cfg.Timeout = config.NoLimit
					}
					cfg.DynamicActiveTimeout = true
					cfg.RenewInterval = 30
				})
				base := memory.NewStorage()
				m.storage = base
				opts := LoginOptions{LoginID: "shared-lifetime", Device: "web", DeviceID: "browser", ActiveTimeout: tc.active, Extra: map[string]any{"payload": "keep original bytes"}}
				if !tc.unlimited {
					opts.Timeout = 10 * time.Minute
				}
				token, err := m.LoginWithOptions(ctx, opts)
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				keys := []string{m.getTokenKey(token), m.getTokenDetailKey(record.AccessID), m.getTokenExtraKey(record.AccessID)}
				for _, key := range keys {
					if err := base.Expire(ctx, key, time.Minute); err != nil {
						t.Fatal(err)
					}
				}
				sessionKey := m.getSessionKey(opts.LoginID)
				sessionValue, err := base.Get(ctx, sessionKey)
				if err != nil {
					t.Fatal(err)
				}
				if err := base.Set(ctx, sessionKey, sessionValue, tc.sessionTTL); err != nil {
					t.Fatal(err)
				}
				old := time.Now().Add(-5 * time.Second).Unix()
				if err := base.Set(ctx, m.getActiveKey(token), encodeActiveValue(old, record.ActiveTimeout), time.Minute); err != nil {
					t.Fatal(err)
				}
				before := captureTerminalLifecycle(t, m, ctx, append(append([]string{}, keys...), sessionKey))
				observed := newSharedLifetimeStorage(base, sessionKey)
				m.storage = observed
				if native {
					m.storage = &sharedPersistentStorage{sharedLifetimeStorage: observed}
				}
				codec := &loginSessionWriteCodec{Codec: m.serializer}
				m.serializer = codec
				events := registerTerminalLifecycleEvents(m)
				shared, err := m.Login(ctx, opts.LoginID, opts.Device, opts.DeviceID)
				if err != nil || shared != token {
					t.Fatalf("shared login = %q, %v", shared, err)
				}
				// Inspect counters before snapshot assertions add their own reads. 在快照断言产生额外读取前检查计数。
				for _, key := range keys {
					wantSet, wantExpire, wantPersist := 0, 1, 0
					if tc.unlimited {
						wantExpire = 0
						if native {
							wantPersist = 1
						} else {
							wantSet = 1
						}
					}
					if observed.sets[key] != wantSet || observed.expires[key] != wantExpire || observed.persists[key] != wantPersist {
						t.Fatalf("%s Set/Expire/Persist = %d/%d/%d, want %d/%d/%d", key, observed.sets[key], observed.expires[key], observed.persists[key], wantSet, wantExpire, wantPersist)
					}
				}
				wantExtraGets := 0
				if tc.unlimited && !native {
					wantExtraGets = 1
				}
				if observed.gets[keys[2]] != wantExtraGets || codec.sessions != 0 {
					t.Fatal("shared login decoded extensions or re-encoded the Session")
				}
				for key, value := range before.values {
					if got, err := base.Get(ctx, key); err != nil || !reflect.DeepEqual(got, value) {
						t.Fatalf("shared login changed %s: %v", key, err)
					}
				}
				for _, key := range append(keys, m.getActiveKey(token)) {
					ttl, err := base.TTL(ctx, key)
					if err != nil || tc.unlimited && ttl != adapter.TTLNoExpire || !tc.unlimited && (ttl < 9*time.Minute || ttl > 10*time.Minute) {
						t.Fatalf("credential TTL = %v, %v", ttl, err)
					}
				}
				ttl, err := base.TTL(ctx, sessionKey)
				wantPermanent := tc.unlimited || tc.sessionTTL == 0
				if err != nil || wantPermanent && ttl != adapter.TTLNoExpire || !wantPermanent && ttl < max(tc.sessionTTL, 10*time.Minute)-time.Second {
					t.Fatalf("Session TTL = %v, %v", ttl, err)
				}
				at, override, err := m.getLoginActivity(ctx, token)
				if err != nil || at <= old || override != record.ActiveTimeout {
					t.Fatalf("activity = %d/%d, %v", at, override, err)
				}
				gotEvents := events()
				if len(gotEvents) != 1 || gotEvents[0].Event != listener.EventLogin || gotEvents[0].Extra[listener.ExtraKeyShared] != true {
					t.Fatalf("shared events = %+v", gotEvents)
				}
				if markerTTL, err := base.TTL(ctx, m.getRenewKey(token)); err != nil || markerTTL <= 0 || markerTTL > 30*time.Second {
					t.Fatalf("renew marker TTL = %v, %v", markerTTL, err)
				}
			})
		}
	}
}

// TestSharedLoginDoesNotRecreateMissingCredential covers keys disappearing after candidate validation. TestSharedLoginDoesNotRecreateMissingCredential 覆盖候选校验后键消失的情况。
func TestSharedLoginDoesNotRecreateMissingCredential(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{"finite", "unlimited fallback", "unlimited native"} {
		for _, missing := range []string{"primary", "detail", "extra", "session"} {
			t.Run(mode+"/"+missing, func(t *testing.T) {
				m := newTestManager(t, func(cfg *config.Config) {
					cfg.IsShare = true
					cfg.IsConcurrent = true
					if mode != "finite" {
						cfg.Timeout = config.NoLimit
					}
				})
				base := memory.NewStorage()
				m.storage = base
				token, err := m.LoginWithOptions(ctx, LoginOptions{LoginID: "vanished-shared", Extra: map[string]any{"data": "keep"}})
				if err != nil {
					t.Fatal(err)
				}
				record, err := m.getTokenRecord(ctx, token)
				if err != nil {
					t.Fatal(err)
				}
				key := map[string]string{"primary": m.getTokenKey(token), "detail": m.getTokenDetailKey(record.AccessID), "extra": m.getTokenExtraKey(record.AccessID), "session": m.getSessionKey(record.LoginID)}[missing]
				observed := newSharedLifetimeStorage(base, m.getSessionKey(record.LoginID))
				observed.beforeSessionTTL = func() error { return base.Delete(ctx, key) }
				m.storage = observed
				if mode == "unlimited native" {
					m.storage = &sharedPersistentStorage{sharedLifetimeStorage: observed}
				}
				events := registerTerminalLifecycleEvents(m)
				shared, err := m.Login(ctx, record.LoginID)
				if shared != "" || err == nil || !errors.Is(err, derror.ErrKeyNotFound) && !errors.Is(err, derror.ErrStorageUnavailable) {
					t.Fatalf("missing credential login = %q, %v", shared, err)
				}
				if observed.beforeSessionTTL != nil || base.Exists(ctx, key) || observed.sets[key] != 0 || len(events()) != 0 {
					t.Fatal("missing credential was recreated or reported as a successful shared login")
				}
			})
		}
	}
}

// sharedLifetimeStorage counts key operations and can remove a candidate after its validation. sharedLifetimeStorage 统计键操作，并可在候选校验后删除其数据。
type sharedLifetimeStorage struct {
	adapter.Storage
	sessionKey                    string
	gets, sets, expires, persists map[string]int
	beforeSessionTTL              func() error
}

// newSharedLifetimeStorage initializes counters without exposing optional persistence. newSharedLifetimeStorage 初始化计数，不暴露可选永久化能力。
func newSharedLifetimeStorage(storage adapter.Storage, sessionKey string) *sharedLifetimeStorage {
	return &sharedLifetimeStorage{Storage: storage, sessionKey: sessionKey, gets: make(map[string]int), sets: make(map[string]int), expires: make(map[string]int), persists: make(map[string]int)}
}

// Get records reads while retaining backend values. Get 记录读取并保留后端原值。
func (s *sharedLifetimeStorage) Get(ctx context.Context, key string) (any, error) {
	s.gets[key]++
	return s.Storage.Get(ctx, key)
}

// Set counts value replacements. Set 统计值替换。
func (s *sharedLifetimeStorage) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	s.sets[key]++
	return s.Storage.Set(ctx, key, value, ttl)
}

// Expire counts finite lifetime changes. Expire 统计有限有效期修改。
func (s *sharedLifetimeStorage) Expire(ctx context.Context, key string, ttl time.Duration) error {
	s.expires[key]++
	return s.Storage.Expire(ctx, key, ttl)
}

// TTL invokes the one-shot hook when shared renewal reaches the Session lifetime. TTL 在共享续期检查 Session 有效期时执行一次钩子。
func (s *sharedLifetimeStorage) TTL(ctx context.Context, key string) (time.Duration, error) {
	if key == s.sessionKey && s.beforeSessionTTL != nil {
		hook := s.beforeSessionTTL
		s.beforeSessionTTL = nil
		if err := hook(); err != nil {
			return 0, err
		}
	}
	return s.Storage.TTL(ctx, key)
}

// sharedPersistentStorage exposes the backend's real persistence operation. sharedPersistentStorage 暴露后端真实的永久化操作。
type sharedPersistentStorage struct{ *sharedLifetimeStorage }

// Persist records native persistence without reading or replacing the value through Set. Persist 记录原生永久化，不通过 Set 读取替换值。
func (s *sharedPersistentStorage) Persist(ctx context.Context, key string) error {
	s.persists[key]++
	return s.Storage.(adapter.PersistentStorage).Persist(ctx, key)
}
