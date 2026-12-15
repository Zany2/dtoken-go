// @Author daixk 2025/12/22 15:56:00
package engine

import (
	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	listener "github.com/Zany2/dtoken-go/event"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// Option configures optional manager modules. Option 配置 Manager 的可选模块。
type Option func(m *Manager)

// ComponentOwnership declares which runtime components are owned and closed by Manager. ComponentOwnership 声明由 Manager 持有并负责关闭的运行时组件。
type ComponentOwnership struct {
	// Storage marks the storage adapter as manager-owned. Storage 标记存储适配器由 Manager 持有。
	Storage bool
	// Logger marks the logger as manager-owned. Logger 标记日志器由 Manager 持有。
	Logger bool
	// Pool marks the task pool as manager-owned. Pool 标记任务池由 Manager 持有。
	Pool bool
}

// WithStrategy snapshots the supplied hooks now and gives each Manager its own copy. WithStrategy 创建选项时快照策略钩子，每个 Manager 使用独立副本。
func WithStrategy(strategy *Strategy) Option {
	if strategy == nil {
		return func(*Manager) {}
	}
	snapshot := *strategy
	snapshot.normalize()
	return func(m *Manager) {
		current := snapshot
		m.strategy = &current
	}
}

// WithComponentOwnership configures the complete runtime ownership policy; false fields remain caller-owned. WithComponentOwnership 配置完整的运行时所有权策略，值为 false 的组件仍由调用方持有。
func WithComponentOwnership(ownership ComponentOwnership) Option {
	return func(m *Manager) {
		m.ownership = ownership
	}
}

// NewManager creates a manager with the provided core components and owns them by default. NewManager 使用提供的核心组件创建管理器，并默认持有这些组件。
func NewManager(
	cfg *config.Config,
	generator adapter.Generator,
	storage adapter.Storage,
	serializer adapter.Codec,
	logger adapter.Log,
	pool adapter.Pool,
	accessProvider AccessProvider,
	options ...Option,
) *Manager {
	if cfg == nil {
		cfg = config.DefaultConfig()
	} else {
		// Own the configuration, including nested cookie settings. 持有独立配置，包括嵌套 Cookie 设置。
		cfg = cfg.Clone()
	}
	if logger == nil {
		logger = adapter.NewNopLogger()
	}

	mgr := &Manager{
		config:       cfg,
		namespace:    utils.StorageNamespace(cfg.KeyPrefix, cfg.AuthType),
		generator:    generator,
		storage:      storage,
		serializer:   serializer,
		logger:       logger,
		pool:         pool,
		eventManager: listener.NewManager(logger),
		managerRuntime: managerRuntime{
			ownership: ComponentOwnership{Storage: true, Logger: true, Pool: true},
		},
		accessProvider: accessProvider,
		strategy:       DefaultStrategy(),
	}

	ApplyOptions(mgr, options...)
	return mgr
}

// ApplyOptions runs construction hooks on an initialized candidate, stopping if one closes it. ApplyOptions 在已初始化的候选引擎上执行构建钩子，遇到关闭即停止。
func ApplyOptions(mgr *Manager, options ...Option) {
	for _, option := range options {
		if mgr.IsClosed() {
			break
		}
		if option != nil {
			option(mgr)
		}
	}
}
