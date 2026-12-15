# 组件生态

代码片段的导入别名：dt = github.com/Zany2/dtoken-go, adapter = github.com/Zany2/dtoken-go/contract.

[English](../integration/component-ecosystem.md) | 中文文档

DToken-Go 将核心认证逻辑和组件实现解耦。核心只依赖接口，应用通过根包 Builder 选择内置默认组件并完成装配，也可以按业务需要替换存储、编解码、日志、Token 生成器和异步任务池。

构建成功后，引擎默认负责关闭显式传入的存储、日志和池；构建失败时显式传入的组件仍由调用方清理。共享组件使用 WithComponentOwnership 声明完整策略，并由应用统一关闭。默认组件随根模块发布，Redis、MsgPack、JSON v2 和 GoFrame 日志是独立模块。

## 组件总览

| 类型 | 接口 / 入口 | 内置实现 | 典型用途 |
| --- | --- | --- | --- |
| 存储 | `adapter.Storage` | Memory、Redis | 保存 Token、Session、封禁、Nonce、OAuth2 数据 |
| 原子存储 | `adapter.AtomicStorage` | Redis、Memory | Nonce 一次性消费等需要原子读删的场景 |
| 保留 TTL 更新 | `adapter.UpdateStorage` | Redis | Update 仅替换已有值；Redis 使用 SET XX KEEPTTL，Memory 与普通存储使用非原子 TTL + Set 回退 |
| 永久化存储 | `adapter.PersistentStorage` | Redis、Memory | 使用 Persist 移除已有键有效期；基础 Storage 不强制实现，普通实现通过原始值读取写回回退 |
| 扫描存储 | `adapter.ScannerStorage` | Redis、Memory | 搜索 Token、Session ID |
| 管理存储 | `adapter.AdminStorage` | Redis、Memory | 测试清理或管理性清空 |
| 编解码 | `adapter.Codec` | JSON、MessagePack、Base64 | 序列化存储结构 |
| 日志 | `adapter.Log` | DLog、GoFrame、Nop | 运行日志、错误日志 |
| Token 生成器 | `adapter.Generator` | `dgenerator` | 生成 UUID、随机串、JWT 等 Token |
| 异步任务池 | `adapter.Pool` | Ants | 自动续期、异步事件等后台任务 |

## 默认 Builder

`dt.NewBuilder()` 会装配默认组件：

<!-- dtoken-compile: default-components -->
```go
package main

import (
	dt "github.com/Zany2/dtoken-go"
	adapter "github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/storage/memory"
)

func main() {
	storage := memory.NewStorage()
	var _ adapter.Storage = storage
	auth, err := dt.NewBuilder().
		Storage(storage).
		Build()
	if err != nil {
		panic(err)
	}
	defer auth.Close()
}
```

默认已经提供内存存储；使用 Redis 或其他后端时再显式设置存储。其他组件没有特殊诉求时，可以继续使用默认实现。

组件选择顺序为：显式传入的实例 → 自定义工厂 → 内置默认工厂。`SetGeneratorFactory(nil)`、`SetStorageFactory(nil)`、`SetCodecFactory(nil)`、`SetLogFactory(nil)` 和 `SetPoolFactory(nil)` 均恢复默认工厂；不会清除已经注入的实例。要取消实例覆盖，传入对应的 `nil` 实例。工厂已经被调用但返回错误或缺失必需组件时，构建失败，不会再静默回退到默认实现。

内置日志和池配置仅在实际创建对应默认组件时校验。关闭日志，或注入自定义日志/池时，未使用的内置实现配置不会影响构建。`RenewPoolPrintStatusInterval` 同样控制自定义池的状态报告，仍要求非负值。未显式注入池时，只有启用 `AutoRenew` 才创建池；自定义池工厂返回 `(nil, nil)` 仍表示不使用池。

## 替换具体组件

```go
auth, err := dt.NewBuilder().
    Storage(storage).
    SetCodec(codec).
    SetLog(logger).
    SetGenerator(generator).
    SetPool(pool).
    Build()
```

也可以通过工厂延迟创建组件：

```go
auth, err := dt.NewBuilder().
    SetStorageFactory(func(cfg *config.Config) (adapter.Storage, error) {
        return redis.NewStorage("redis://localhost:6379/0")
    }).
    Build()
```

工厂适合组件依赖配置项的场景，例如根据 `AuthType`、`KeyPrefix` 或部署环境创建不同实例。

`codec/jsonv2` 提供基于 Go 1.27 标准库 `encoding/json/v2` 的适配器，需要启用 `GOEXPERIMENT=jsonv2`。如果不需要 JSON v2 的实验特性，可继续使用 JSON、MessagePack、Base64，或自行实现 `adapter.Codec`。

## 存储组件建议

- 单进程测试、示例项目、本地开发：使用 Memory Storage。
- 多实例部署、跨服务共享登录态、生产环境：使用 Redis Storage。
- `SearchTokenValue` 和 `SearchSessionId` 需要 `ScannerStorage`。引擎按当前认证体系、键类型和字面关键词筛选扫描结果，排序去重后再分页。
- 登录在下线旧终端前通过 `TTL` 检查候选 Token。只有 `TTLNotFound` 表示键缺失，零值和 `TTLNoExpire` 均视为已占用。查询失败会中止登录。
- 新建访问令牌和刷新令牌时优先使用 `AtomicStorage.SetIfAbsent`。普通存储先查 `TTL`，确认键缺失后再执行 `Set`，这两步无法保证跨实例原子性。
- 需要跨实例原子消费时，存储应实现 `AtomicStorage`。Nonce 消费显式要求此扩展；其他能力是否提供普通存储回退，以各自契约为准。

Redis 接入方式见 [Redis 存储](../integration/redis-storage_zh.md)。

## Token 生成器

默认生成器支持多种 Token 风格：

```go
auth, err := dt.NewBuilder().
    TokenStyle(adapter.TokenStyleRandom64).
    Storage(storage).
    Build()
```

如果需要完全自定义生成规则，实现 `adapter.Generator` 即可：

```go
import (
    "crypto/rand"
    "encoding/hex"
)

type MyGenerator struct{}

func (MyGenerator) Generate(loginID, device, deviceID string) (string, error) {
    var value [32]byte
    if _, err := rand.Read(value[:]); err != nil {
        return "", err
    }
    return hex.EncodeToString(value[:]), nil
}
```

更多风格说明见 [Token 风格](../core/token-style_zh.md)。

## 日志与异步任务

默认 `dlog` 基于 Zap 同步输出日志，由 Lumberjack 负责按文件大小轮转、备份保留和可选 gzip 压缩。核心继续通过 `contract.Log` / `contract.LogControl` 使用日志组件。

带级别日志默认格式为 `2026-11-27 15:30:00 [DTOKEN] [INFO] 日志内容`，前缀位于级别标签之前。可通过 `LoggerConfig.Prefix` 或 Builder 的 `LoggerPrefix("[APP] ")` 自定义，日志实例的 `SetPrefix` 可动态修改；构建时空前缀使用默认的 `[DTOKEN] `。时间格式仍可配置；`Print` / `Printf` 不带级别标签。

<!-- dtoken-compile: logging -->
```go
package main

import dt "github.com/Zany2/dtoken-go"

func main() {
	auth, err := dt.NewBuilder().
		IsLog(true).
		LoggerPath("logs").
		LoggerFilename("dtoken.log").
		LoggerPrefix("[DTOKEN] ").
		LoggerMaxSize(10).
		LoggerMaxBackups(15).
		LoggerMaxAge(15).
		LoggerCompress(true).
		LoggerLocalTime(true).
		Build()
	if err != nil {
		panic(err)
	}
	defer auth.Close()
}
```

默认 Builder 与 `dlog.DefaultLoggerConfig()` 使用以下策略，直接复用 Lumberjack，不增加自定义定时任务、文件命名或清理逻辑：

| 参数 | 默认值 | 含义 |
| --- | --- | --- |
| `MaxSize` | `10` | 单文件上限，单位 MiB（1024 × 1024 字节） |
| `MaxAge` | `15` | 历史备份从文件名中的轮转时间起保留 15 × 24 小时 |
| `MaxBackups` | `15` | 最多 15 个历史备份，另有 1 个活动文件；`0` 表示不限备份数量 |
| `Compress` | `true` | gzip 压缩历史文件 |
| `LocalTime` | `true` | 备份文件名使用本地时间，设为 `false` 使用 UTC；不改变日志内容的时间格式 |

活动文件默认为 `dtoken_logs/DTOKEN.log`。下一次写入会超过大小上限时，Lumberjack 将其归档为 `DTOKEN-2026-11-27T15-30-00.123.log`（压缩后为 `.log.gz`），再写入新的活动文件。文件名时间表示轮转时间，不保证文件内容只属于某一天；不提供每日自动切分或日期模板。单条日志超过 `MaxSize` 时，Lumberjack 拒绝该次文件写入，Zap 将错误报告到标准错误输出。

`MaxBackups` 或 `MaxAge` 为零时，不启用对应限制；两者都配置时，超龄或超数量任一条件满足即清理较旧备份，因此设置数量上限后可能不足 15 天。清理随 Lumberjack 打开或轮转文件触发，不是固定时间清理，也不是整个目录的容量限制。`MaxAge` 不限制活动文件的存活时间。传入 `nil` 配置使用完整默认值；自定义部分配置中的零值保留限制及 `false` 开关不会被覆盖。要保留其余默认值，先获取 `dlog.DefaultLoggerConfig()` 再修改需要的字段。

本次重构移除自研异步队列和时间切分：`QueueSize`、`RotateExpire` 及对应 Builder 方法不再提供；`FileFormat` 改为 `Filename`，不再支持日期模板；原字节单位的 `RotateSize` 改为 MiB 单位的 `MaxSize`；`RotateBackupLimit`、`RotateBackupDays` 分别改为 `MaxBackups`、`MaxAge`，Builder 方法也使用对应新名称。

默认使用 `[DTOKEN]` 标识，保留 `Prefix`、`SetPrefix` 和 `LoggerPrefix` 自定义入口。`Print` / `Printf` 不受级别阈值过滤；`DropCount()` 固定返回零，表示没有异步队列溢出丢弃，不代表所有文件写入均成功。启用文件输出时，初始化与 `SetConfig` 会预先创建或以追加方式打开目标文件，检查后关闭，不修改已有内容；检查失败时保留当前输出。`MaxAge` 最大为 106751 天，超过此值会导致底层时长计算溢出，因此会拒绝该配置。每个活动日志文件应由单个日志器实例管理轮转。`Close` 等待正在进行的同步写入并关闭自有文件，不关闭标准输出。`Flush` 调用 Zap 的同步接口；Lumberjack 不提供文件 `fsync` 接口，标准输出也不执行 `fsync`，以避免 Windows 管道同步阻塞。备份压缩与清理由 Lumberjack 异步执行，`Flush` 和 `Close` 不等待这些维护任务。

- `IsLog(false)` 时会使用空日志实现，不需要额外注入日志组件。
- `IsLog(true)` 时应确保存在可用日志组件或日志工厂。
- `AutoRenew(true)` 时，默认 Builder 可装配异步任务池，用于续期任务。
- `AsyncEvent(true)` 时，事件监听可以异步执行，适合审计、日志、通知等不阻塞主流程的操作。

## 使用建议

- 优先使用 `dt.NewBuilder()`，只替换确实需要替换的组件。
- 自定义组件时先满足核心接口，再考虑额外接口能力。
- 生产环境建议使用 Redis Storage，并设置清晰的 `KeyPrefix`。
- 自定义 Token 生成器要保证足够随机性和不可预测性。
- 编解码组件应保持版本稳定，避免历史数据无法反序列化。新 Token 主记录使用引擎固定格式，绕过 Codec；Session、Token Extra、刷新凭据和独立能力对象仍使用 Codec。自定义 Codec 的压缩或加密不会覆盖新 Token 主记录中的身份字段。

## 相关文档

- [配置指南](../reference/configuration_zh.md)
- [Redis 存储](../integration/redis-storage_zh.md)
- [Token 风格](../core/token-style_zh.md)
- [事件监听](../core/listener_zh.md)
