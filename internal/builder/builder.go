// @Author daixk 2025/12/22 15:56:00
package builder

import (
	"fmt"

	"github.com/Zany2/dtoken-go/config"
	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/banner"
	manager "github.com/Zany2/dtoken-go/internal/engine"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// GeneratorFactory creates a token generator from config GeneratorFactory 根据配置创建 Token 生成器
type GeneratorFactory func(cfg *config.Config) (adapter.Generator, error)

// StorageFactory creates a storage adapter from config StorageFactory 根据配置创建存储适配器
type StorageFactory func(cfg *config.Config) (adapter.Storage, error)

// CodecFactory creates a codec adapter from config CodecFactory 根据配置创建编解码适配器
type CodecFactory func(cfg *config.Config) (adapter.Codec, error)

// LogFactory creates a logger adapter from config LogFactory 根据配置创建日志适配器
type LogFactory func(cfg *config.Config) (adapter.Log, error)

// PoolFactory creates an async task pool from config PoolFactory 根据配置创建异步任务池
type PoolFactory func(cfg *config.Config) (adapter.Pool, error)

// Components groups pluggable runtime components Components 聚合可替换的运行时组件
type Components struct {
	// Generator stores token generator Generator 存储 Token 生成器
	Generator adapter.Generator

	// Storage stores storage adapter Storage 存储存储适配器
	Storage adapter.Storage

	// Codec stores codec adapter Codec 存储编解码适配器
	Codec adapter.Codec

	// Log stores logger adapter Log 存储日志适配器
	Log adapter.Log

	// Pool stores async task pool Pool 存储异步任务池
	Pool adapter.Pool
}

// ComponentFactories groups default component factories ComponentFactories 聚合默认组件工厂
type ComponentFactories struct {
	// Generator stores generator factory Generator 存储生成器工厂
	Generator GeneratorFactory

	// Storage stores storage factory Storage 存储存储工厂
	Storage StorageFactory

	// Codec stores codec factory Codec 存储编解码工厂
	Codec CodecFactory

	// Log stores logger factory Log 存储日志工厂
	Log LogFactory

	// Pool stores pool factory Pool 存储任务池工厂
	Pool PoolFactory
}

// Build validates a config snapshot and resolves components without retaining builder state. Build 校验配置快照并解析组件，不持有构建器状态。
func Build(cfg *config.Config, components Components, factories ComponentFactories, accessProvider manager.AccessProvider, options ...manager.Option) (*manager.Manager, error) {
	cfg = cfg.Clone()

	// Validate config before resolving components 装配组件前先校验配置
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("build manager failed: invalid config: %w", err)
	}

	// A plain nil provider is optional; an interface containing nil is an invalid injection. 普通 nil 提供器表示未配置，接口内的 nil 则属于无效注入。
	if accessProvider != nil && utils.IsNil(accessProvider) {
		return nil, fmt.Errorf("build manager failed: access provider contains nil")
	}

	// Until assembly succeeds only factory results belong to this build, including partial results returned with an error. 装配完成前仅清理本次工厂产物，包括随错误返回的非空组件。
	var candidate *manager.Manager
	var created manager.ComponentOwnership
	assembled := false
	defer func() {
		if assembled {
			return
		}
		if candidate != nil {
			// Drain work started by options before releasing factory resources. 释放工厂资源前等待选项启动的任务退出。
			if !candidate.IsClosed() {
				manager.WithComponentOwnership(created)(candidate)
			}
			candidate.CloseManager()
			return
		}
		if !created.Logger {
			components.Log = nil
		}
		manager.ReleaseComponents(created, components.Pool, components.Storage, components.Log)
	}()

	var err error
	if components.Generator == nil && factories.Generator != nil {
		components.Generator, err = factories.Generator(cfg.Clone())
		if err != nil {
			return nil, fmt.Errorf("build manager failed: create token generator failed: %w", err)
		}
	}
	if utils.IsNil(components.Generator) {
		return nil, fmt.Errorf("build manager failed: token generator is missing, call SetGenerator or SetGeneratorFactory")
	}

	if components.Storage == nil && factories.Storage != nil {
		components.Storage, err = factories.Storage(cfg.Clone())
		created.Storage = !utils.IsNil(components.Storage)
		if err != nil {
			return nil, fmt.Errorf("build manager failed: create storage adapter failed: %w", err)
		}
	}
	if utils.IsNil(components.Storage) {
		return nil, fmt.Errorf("build manager failed: storage adapter is missing, call SetStorage or SetStorageFactory")
	}

	if components.Codec == nil && factories.Codec != nil {
		components.Codec, err = factories.Codec(cfg.Clone())
		if err != nil {
			return nil, fmt.Errorf("build manager failed: create codec adapter failed: %w", err)
		}
	}
	if utils.IsNil(components.Codec) {
		return nil, fmt.Errorf("build manager failed: codec adapter is missing, call SetCodec or SetCodecFactory")
	}

	if !cfg.IsLog {
		components.Log = adapter.NewNopLogger()
	} else if components.Log == nil && factories.Log != nil {
		components.Log, err = factories.Log(cfg.Clone())
		created.Logger = !utils.IsNil(components.Log)
		if err != nil {
			return nil, fmt.Errorf("build manager failed: create log adapter failed: %w", err)
		}
	}
	if utils.IsNil(components.Log) {
		return nil, fmt.Errorf("build manager failed: log adapter is missing, call SetLog or SetLogFactory")
	}

	// Explicit pools also serve events and activity maintenance when auto-renew is disabled. 自动续期关闭时，显式传入的池仍可用于事件和活跃维护。
	if cfg.AutoRenew && components.Pool == nil && factories.Pool != nil {
		components.Pool, err = factories.Pool(cfg.Clone())
		created.Pool = !utils.IsNil(components.Pool)
		if err != nil {
			return nil, fmt.Errorf("build manager failed: create renew task pool failed: %w", err)
		}
	}
	if components.Pool != nil && utils.IsNil(components.Pool) {
		return nil, fmt.Errorf("build manager failed: renew task pool contains nil")
	}

	// Print banner when enabled 开启时打印 Banner
	if cfg.IsPrintBanner {
		banner.PrintBanner(cfg)
	}

	// Assemble manager with resolved components 使用解析后的组件装配 Manager
	candidate = manager.NewManager(
		cfg,
		components.Generator,
		components.Storage,
		components.Codec,
		components.Log,
		components.Pool,
		accessProvider,
	)
	manager.ApplyOptions(candidate, options...)
	if candidate.IsClosed() {
		return nil, derror.ErrManagerNotFound
	}

	assembled = true
	return candidate, nil
}
