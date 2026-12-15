// @Author daixk 2026/08/31
package dtoken

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	corebuilder "github.com/Zany2/dtoken-go/internal/builder"
	manager "github.com/Zany2/dtoken-go/internal/engine"
)

// TestBuilderConfigCopiesInput verifies Config does not retain caller-owned mutable state. TestBuilderConfigCopiesInput 验证 Config 不会保留调用方持有的可变状态。
func TestBuilderConfigCopiesInput(t *testing.T) {
	source := config.DefaultConfig()
	source.AuthType = "source:"
	source.CookieConfig.Path = "/source"

	b := NewBuilder().Config(source)
	source.AuthType = "mutated:"
	source.CookieConfig.Path = "/mutated"

	got := b.GetConfig()
	if got == source {
		t.Fatal("Config() retained the source config pointer")
	}
	if got.CookieConfig == source.CookieConfig {
		t.Fatal("Config() retained the source CookieConfig pointer")
	}
	if got.AuthType != "source:" || got.CookieConfig.Path != "/source" {
		t.Fatalf("builder config changed after source mutation: %+v", got)
	}
}

// TestBuilderConfigNilRestoresDefaults verifies nil Config resets only the mutable config. TestBuilderConfigNilRestoresDefaults 验证 Config(nil) 会重置可变配置。
func TestBuilderConfigNilRestoresDefaults(t *testing.T) {
	b := NewBuilder().AuthType("custom").KeyPrefix("app").Config(nil)
	got := b.GetConfig()

	if got.AuthType != config.DefaultAuthType || got.KeyPrefix != config.DefaultKeyPrefix {
		t.Fatalf("Config(nil) values = %q %q, want defaults", got.AuthType, got.KeyPrefix)
	}
	if got.CookieConfig == nil || got.CookieConfig.Path != config.DefaultCookiePath {
		t.Fatalf("Config(nil) CookieConfig = %+v, want defaults", got.CookieConfig)
	}
}

// TestBuilderCloneCopiesMutableState verifies cloned builders can diverge without changing the original. TestBuilderCloneCopiesMutableState 验证克隆 Builder 可以独立变化。
func TestBuilderCloneCopiesMutableState(t *testing.T) {
	original := NewBuilder().AuthType("original").CookiePath("/original")
	original.UseManagerOption(func(_ *manager.Manager) {})
	clone := original.Clone()

	clone.AuthType("clone").CookiePath("/clone")
	clone.LoggerPrefix("clone").RenewPoolMaxSize(original.GetRenewPoolConfig().MaxSize + 1)
	clone.UseManagerOption(func(_ *manager.Manager) {})

	if original.GetConfig().AuthType != "original:" || original.GetConfig().CookieConfig.Path != "/original" {
		t.Fatalf("original config changed after clone mutation: %+v", original.GetConfig())
	}
	if clone.GetConfig().AuthType != "clone:" || clone.GetConfig().CookieConfig.Path != "/clone" {
		t.Fatalf("clone config = %+v, want clone values", clone.GetConfig())
	}
	if len(original.managerOptions) != 1 || len(clone.managerOptions) != 2 {
		t.Fatalf("manager option lengths = %d %d, want 1 2", len(original.managerOptions), len(clone.managerOptions))
	}
	if original.GetLoggerConfig().Prefix == "clone" || original.GetRenewPoolConfig().MaxSize == clone.GetRenewPoolConfig().MaxSize {
		t.Fatal("clone mutated the original component configuration")
	}
}

// TestBuilderStrategySnapshotSurvivesReuse checks options and cloned builders retain the original hooks. TestBuilderStrategySnapshotSurvivesReuse 检查复用选项和克隆构建器时保留原始策略。
func TestBuilderStrategySnapshotSurvivesReuse(t *testing.T) {
	source := &Strategy{RoleMatcher: strings.EqualFold}
	option := WithStrategy(source)
	b := NewBuilder().IsPrintBanner(false).IsLog(false).AutoRenew(false).UseManagerOption(option)
	clone := b.Clone()
	source.RoleMatcher = func(string, string) bool { return false }
	source.PermissionMatcher = func(string, string) bool { return false }

	for _, builder := range []*Builder{b, clone, b} {
		auth, err := builder.BuildInstance()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(auth.Close)
		strategy := auth.Manager().GetStrategy()
		if !strategy.RoleMatcher("Member", "member") || !strategy.PermissionMatcher("item:*", "item:read") || strategy.CreateSession == nil {
			t.Fatal("option retained the caller's mutable strategy")
		}
	}
	if source.CreateSession != nil {
		t.Fatal("default hooks were written into the caller's strategy")
	}
}

// TestBuilderOptionsSeeFinalNamespace verifies hooks use the same storage keys as the returned Manager. TestBuilderOptionsSeeFinalNamespace 验证构建钩子和最终引擎使用相同的存储键。
func TestBuilderOptionsSeeFinalNamespace(t *testing.T) {
	ctx := context.Background()
	var token string
	auth, err := NewBuilder().AuthType("staff").KeyPrefix("hooks").IsPrintBanner(false).IsLog(false).AutoRenew(false).
		UseManagerOption(func(m *Manager) {
			var loginErr error
			token, loginErr = m.Login(ctx, "account")
			if loginErr != nil {
				t.Fatal(loginErr)
			}
		}).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(auth.Close)
	if !auth.Storage().Exists(ctx, "hooks:staff:v2:token:"+token) || !auth.Manager().IsLogin(ctx, token) {
		t.Fatal("option wrote outside the configured namespace")
	}
}

// TestBuilderRejectsClosedCandidate checks both construction paths reject a manager closed by an option. TestBuilderRejectsClosedCandidate 检查两种构建入口均拒绝选项已关闭的候选引擎。
func TestBuilderRejectsClosedCandidate(t *testing.T) {
	const namespace = "closed-during-assembly"
	for _, build := range []func(*Builder) (*Auth, error){(*Builder).BuildInstance, (*Builder).Build} {
		storage := &builderClosableStorage{}
		b := NewBuilder().AuthType(namespace).IsPrintBanner(false).IsLog(false).AutoRenew(false).
			SetStorageFactory(func(*config.Config) (adapter.Storage, error) { return storage, nil }).
			UseManagerOption(func(m *Manager) { m.CloseManager() }).
			UseManagerOption(func(*Manager) { t.Error("option received a closed manager") })
		auth, err := build(b)
		if auth != nil || !errors.Is(err, derror.ErrManagerNotFound) || storage.closeCalls != 1 {
			t.Fatalf("auth=%v err=%v storage closes=%d", auth, err, storage.closeCalls)
		}
		if _, err = GetManager(namespace); !errors.Is(err, derror.ErrManagerNotFound) {
			t.Fatalf("closed candidate registered: %v", err)
		}
	}
}

// TestBuilderInterruptedAssembly checks that only factory products are released when callbacks interrupt a build. TestBuilderInterruptedAssembly 验证回调中断构建时只释放工厂产物。
func TestBuilderInterruptedAssembly(t *testing.T) {
	for _, stage := range []string{"factory", "option"} {
		t.Run(stage, func(t *testing.T) {
			storage, logger, pool := &builderClosableStorage{}, &builderClosableLogger{}, &testPool{}
			var candidate *Manager
			b := NewBuilder().IsPrintBanner(false).IsLog(true).AutoRenew(true).
				SetStorageFactory(func(*config.Config) (adapter.Storage, error) { return storage, nil }).
				SetLog(logger).
				SetPoolFactory(func(*config.Config) (adapter.Pool, error) {
					if stage == "factory" {
						panic("factory")
					}
					return pool, nil
				}).
				UseManagerOption(func(m *Manager) {
					candidate = m
					m.StartRenewPoolStatusLogger(time.Hour)
					panic("option")
				})
			func() {
				defer func() {
					if got := recover(); got != stage {
						t.Fatalf("unexpected interruption: %v", got)
					}
				}()
				_, _ = b.BuildInstance()
			}()
			if storage.closeCalls != 1 || logger.flushCalls != 0 || logger.closeCalls != 0 || pool.stopped != (stage == "option") {
				t.Fatalf("storage closes=%d logger flush/close=%d/%d pool stopped=%v", storage.closeCalls, logger.flushCalls, logger.closeCalls, pool.stopped)
			}
			if stage == "option" && (candidate == nil || !candidate.IsClosed() || candidate.GetPool() != nil) {
				t.Fatal("interrupted option left the candidate running")
			}
		})
	}
}

// TestBuildIsolatesFactoryConfigs verifies factories cannot mutate another factory or the Manager runtime config. TestBuildIsolatesFactoryConfigs 验证工厂无法修改其他工厂或 Manager 的运行时配置。
func TestBuildIsolatesFactoryConfigs(t *testing.T) {
	var retained []*config.Config
	allSawOriginal := true
	capture := func(cfg *config.Config) {
		if cfg.AuthType != config.DefaultAuthType || cfg.CookieConfig.Path != config.DefaultCookiePath {
			allSawOriginal = false
		}
		retained = append(retained, cfg)
		cfg.AuthType = "factory-mutated:"
		cfg.CookieConfig.Path = "/factory-mutated"
	}

	b := NewBuilder().
		IsPrintBanner(false).
		IsLog(true).
		SetGeneratorFactory(func(cfg *config.Config) (adapter.Generator, error) {
			capture(cfg)
			return &testGenerator{}, nil
		}).
		SetStorageFactory(func(cfg *config.Config) (adapter.Storage, error) {
			capture(cfg)
			return &testStorage{}, nil
		}).
		SetCodecFactory(func(cfg *config.Config) (adapter.Codec, error) {
			capture(cfg)
			return &testCodec{}, nil
		}).
		SetLogFactory(func(cfg *config.Config) (adapter.Log, error) {
			capture(cfg)
			return &testLogger{}, nil
		}).
		SetPoolFactory(func(cfg *config.Config) (adapter.Pool, error) {
			capture(cfg)
			return &testPool{}, nil
		})

	mgr, err := b.buildManager()
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	defer mgr.CloseManager()

	if !allSawOriginal || len(retained) != 5 {
		t.Fatal("a factory mutation leaked into a later factory config")
	}
	for i, factoryConfig := range retained {
		if factoryConfig == mgr.GetConfig() {
			t.Fatalf("factory %d retained the Manager runtime config pointer", i)
		}
		for j := 0; j < i; j++ {
			if factoryConfig == retained[j] {
				t.Fatalf("factories %d and %d received the same config pointer", j, i)
			}
		}
	}
	retained[0].AuthType = "retained-mutated:"
	retained[0].CookieConfig.Path = "/retained-mutated"
	if got := mgr.GetConfig(); got.AuthType != config.DefaultAuthType || got.CookieConfig.Path != config.DefaultCookiePath {
		t.Fatalf("Manager config changed through retained factory config: %+v", got)
	}
}

// TestBuilderCookieConfigCopiesInput verifies CookieConfig copies the caller value. TestBuilderCookieConfigCopiesInput 验证 CookieConfig 会复制调用方传入的值。
func TestBuilderCookieConfigCopiesInput(t *testing.T) {
	source := &config.CookieConfig{Domain: "example.com", Path: "/source", SameSite: config.SameSiteLax}
	b := NewBuilder().CookieConfig(source)
	source.Path = "/mutated"
	source.Domain = "mutated.example.com"

	got := b.GetConfig().CookieConfig
	if got == source {
		t.Fatal("CookieConfig() retained the source pointer")
	}
	if got.Path != "/source" || got.Domain != "example.com" {
		t.Fatalf("builder cookie config changed after source mutation: %+v", got)
	}
}

// TestBuilderCookieSettersInitializeConfig verifies cookie setters restore a missing cookie config. TestBuilderCookieSettersInitializeConfig 验证 Cookie Setter 会恢复缺失的 Cookie 配置。
func TestBuilderCookieSettersInitializeConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.CookieConfig = nil
	b := NewBuilder().Config(cfg)
	b.CookieDomain("example.com").CookiePath("/admin").CookieSecure(true).CookieHttpOnly(false).CookieSameSite(config.SameSiteNone).CookieMaxAge(3600)

	got := b.GetConfig().CookieConfig
	if got == nil {
		t.Fatal("cookie setters left CookieConfig nil")
	}
	if got.Domain != "example.com" || got.Path != "/admin" || !got.Secure || got.HttpOnly || got.SameSite != config.SameSiteNone || got.MaxAge != 3600 {
		t.Fatalf("cookie setter values = %+v", got)
	}
}

// TestDurationToSecondsBoundaries verifies exact and fractional positive durations. TestDurationToSecondsBoundaries 验证整秒和亚秒正时长转换边界。
func TestDurationToSecondsBoundaries(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want int64
	}{
		{name: "zero", in: 0, want: 0},
		{name: "exact second", in: time.Second, want: 1},
		{name: "fractional second", in: time.Second + time.Nanosecond, want: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := durationToSeconds(tt.in); got != tt.want {
				t.Fatalf("durationToSeconds(%s) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

// TestNegativeDurationCannotBecomeNoLimit verifies negative durations never become the -1 sentinel. TestNegativeDurationCannotBecomeNoLimit 验证负时长不会误变成 -1 无限值。
func TestNegativeDurationCannotBecomeNoLimit(t *testing.T) {
	for _, duration := range []time.Duration{-time.Second, -1500 * time.Millisecond} {
		t.Run(duration.String(), func(t *testing.T) {
			_, err := NewBuilder().
				IsPrintBanner(false).
				AutoRenew(false).
				RefreshTokenTimeoutDuration(duration).
				buildManager()
			if err == nil {
				t.Fatalf("Build() accepted negative duration %s as unlimited", duration)
			}
			if !strings.Contains(err.Error(), "RefreshTokenTimeout") {
				t.Fatalf("Build() error = %q, want RefreshTokenTimeout validation", err)
			}
		})
	}
}

// TestBuildRejectsMissingComponentsByStage verifies required components fail at the correct stage. TestBuildRejectsMissingComponentsByStage 验证缺失组件会在对应阶段失败。
func TestBuildRejectsMissingComponentsByStage(t *testing.T) {
	tests := []struct {
		name       string
		components Components
		want       string
	}{
		{name: "generator", want: "token generator is missing"},
		{name: "storage", components: Components{Generator: &testGenerator{}}, want: "storage adapter is missing"},
		{name: "codec", components: Components{Generator: &testGenerator{}, Storage: &testStorage{}}, want: "codec adapter is missing"},
		{name: "logger", components: Components{Generator: &testGenerator{}, Storage: &testStorage{}, Codec: &testCodec{}}, want: "log adapter is missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.IsPrintBanner = false
			cfg.IsLog = true
			mgr, err := corebuilder.Build(cfg, tt.components, ComponentFactories{}, nil)
			if mgr != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Build() = (%v, %v), want missing component error %q", mgr, err, tt.want)
			}
		})
	}
}

// TestBuildPoolFactoryFollowsAutoRenew verifies pool factories are only used when auto-renew is enabled. TestBuildPoolFactoryFollowsAutoRenew 验证协程池工厂只在启用自动续期时调用。
func TestBuildPoolFactoryFollowsAutoRenew(t *testing.T) {
	pool := &testPool{}
	calls := 0
	b := NewBuilder().
		IsPrintBanner(false).
		SetGenerator(&testGenerator{}).
		Storage(&testStorage{}).
		SetCodec(&testCodec{}).
		SetPoolFactory(func(_ *config.Config) (adapter.Pool, error) {
			calls++
			return pool, nil
		})

	b.AutoRenew(false)
	withoutRenew, err := b.buildManager()
	if err != nil {
		t.Fatalf("Build() with AutoRenew(false) error = %v", err)
	}
	if withoutRenew.GetPool() != nil || calls != 0 {
		t.Fatalf("pool = %v, factory calls = %d with AutoRenew(false), want nil and 0", withoutRenew.GetPool(), calls)
	}
	withoutRenew.CloseManager()

	b.AutoRenew(true)
	withRenew, err := b.buildManager()
	if err != nil {
		t.Fatalf("Build() with AutoRenew(true) error = %v", err)
	}
	defer withRenew.CloseManager()
	if withRenew.GetPool() != pool || calls != 1 {
		t.Fatalf("pool = %v, factory calls = %d with AutoRenew(true), want injected pool and 1", withRenew.GetPool(), calls)
	}
}

// TestBuildClosesFactoryStorageOnLaterFailure verifies factory-created storage is released when assembly fails later. TestBuildClosesFactoryStorageOnLaterFailure 验证后续装配失败时会释放工厂创建的存储。
func TestBuildClosesFactoryStorageOnLaterFailure(t *testing.T) {
	storage := &builderClosableStorage{}
	sentinel := errors.New("codec factory failed")

	mgr, err := NewBuilder().
		IsPrintBanner(false).
		SetGenerator(&testGenerator{}).
		SetStorageFactory(func(_ *config.Config) (adapter.Storage, error) {
			return storage, nil
		}).
		SetCodecFactory(func(_ *config.Config) (adapter.Codec, error) {
			return nil, sentinel
		}).
		buildManager()

	if mgr != nil {
		t.Fatal("Build() returned manager after codec factory failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("Build() error = %v, want wrapped codec factory error", err)
	}
	if storage.closeCalls != 1 {
		t.Fatalf("factory storage close calls = %d, want 1", storage.closeCalls)
	}
}

// TestBuildClosesFactoryResourcesOnPoolFailure verifies storage and logger are released when pool assembly fails. TestBuildClosesFactoryResourcesOnPoolFailure 验证协程池装配失败时会释放存储和日志资源。
func TestBuildClosesFactoryResourcesOnPoolFailure(t *testing.T) {
	storage := &builderClosableStorage{}
	logger := &builderClosableLogger{}
	sentinel := errors.New("pool factory failed")

	mgr, err := NewBuilder().
		IsPrintBanner(false).
		IsLog(true).
		SetGenerator(&testGenerator{}).
		SetStorageFactory(func(_ *config.Config) (adapter.Storage, error) {
			return storage, nil
		}).
		SetCodec(&testCodec{}).
		SetLogFactory(func(_ *config.Config) (adapter.Log, error) {
			return logger, nil
		}).
		SetPoolFactory(func(_ *config.Config) (adapter.Pool, error) {
			return nil, sentinel
		}).
		buildManager()

	if mgr != nil {
		t.Fatal("Build() returned manager after pool factory failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("Build() error = %v, want wrapped pool factory error", err)
	}
	if storage.closeCalls != 1 {
		t.Fatalf("factory storage close calls = %d, want 1", storage.closeCalls)
	}
	if logger.flushCalls != 1 || logger.closeCalls != 1 {
		t.Fatalf("factory logger lifecycle = flush %d close %d, want 1 1", logger.flushCalls, logger.closeCalls)
	}
}

// TestBuilderCleansPartialFactoryResults checks returned resources are released even alongside errors. TestBuilderCleansPartialFactoryResults 检查工厂同时返回组件和错误时仍释放已创建资源。
func TestBuilderCleansPartialFactoryResults(t *testing.T) {
	for _, stage := range []string{"storage", "logger", "pool"} {
		t.Run(stage, func(t *testing.T) {
			storage, logger, pool := &builderClosableStorage{}, &builderClosableLogger{}, &testPool{}
			failure := errors.New("partial factory result")
			failAt := func(name string) error {
				if stage == name {
					return failure
				}
				return nil
			}
			auth, err := NewBuilder().IsPrintBanner(false).IsLog(true).AutoRenew(true).
				SetStorageFactory(func(*config.Config) (adapter.Storage, error) { return storage, failAt("storage") }).
				SetLogFactory(func(*config.Config) (adapter.Log, error) { return logger, failAt("logger") }).
				SetPoolFactory(func(*config.Config) (adapter.Pool, error) { return pool, failAt("pool") }).
				BuildInstance()
			wantLog := 1
			if stage == "storage" {
				wantLog = 0
			}
			if auth != nil || !errors.Is(err, failure) || storage.closeCalls != 1 || logger.flushCalls != wantLog ||
				logger.closeCalls != wantLog || pool.stopped != (stage == "pool") {
				t.Fatalf("auth=%v err=%v closes=%d/%d/%d pool stopped=%v", auth, err, storage.closeCalls, logger.flushCalls, logger.closeCalls, pool.stopped)
			}
		})
	}
}

type builderClosableStorage struct {
	testStorage
	closeCalls int
}

func (s *builderClosableStorage) Close() error {
	s.closeCalls++
	return nil
}

type builderClosableLogger struct {
	testLogger
	flushCalls int
	closeCalls int
}

func (l *builderClosableLogger) Close() {
	l.closeCalls++
}

func (l *builderClosableLogger) Flush() {
	l.flushCalls++
}

func (l *builderClosableLogger) SetLevel(adapter.LogLevel) {}

func (l *builderClosableLogger) SetPrefix(string) {}

func (l *builderClosableLogger) SetStdout(bool) {}

func (l *builderClosableLogger) LogPath() string { return "" }

func (l *builderClosableLogger) DropCount() uint64 { return 0 }
