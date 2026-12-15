# 配置指南

代码片段的导入别名：dt = github.com/Zany2/dtoken-go.

[English](../reference/configuration.md) | 中文文档

本页整理 DToken-Go 常用配置项、默认行为和配置约束。大多数业务只需要使用 `dt.NewBuilder()`，按需覆盖少量配置即可。

`Build()` 自动注册并返回 Auth，配置片段中的 auth 不是底层 Manager。config 表示公开 config 包，contract 表示组件契约包。auth.Config() 返回独立快照；运行时配置变更应通过 BuildInstance 构建新实例，协调请求排空后再用 SetAuth 显式替换同名体系，不能通过修改快照更新运行中的引擎。

同名 AuthType 重复 Build 返回 ErrManagerAlreadyRegistered。BuildInstance 创建不注册的实例，也允许同名独立实例。下文配置片段是各自独立的方案。

`Builder.Config(cfg)` 用传入配置的副本整体替换核心配置。先调用 `Config`，再用 `Timeout` 等方法覆盖单项。`Config(nil)` 恢复默认核心配置。`Builder.GetConfig()` 返回可修改的构建配置，已构建实例的 `auth.Config()` 和 `Manager.GetConfig()` 返回快照。组件实例与工厂的选择顺序见[组件生态](../integration/component-ecosystem_zh.md)。

## 基本示例

```go
auth, err := dt.NewBuilder().
    // AuthType 用于区分多套认证体系，如 user、admin、app。
    AuthType("user").
    // KeyPrefix 是存储层 key 的公共前缀，用于区分项目或环境。
    KeyPrefix("dtoken").
    // TokenName 是从 Header、Cookie、Query 或 Body 读取 Token 时使用的名称。
    TokenName("Authorization").
    // Timeout 是 Token 绝对有效期，单位是秒。
    Timeout(7200).
    // RefreshTokenTimeout 是 Refresh Token 绝对有效期，单位是秒。
    RefreshTokenTimeout(30 * 24 * 60 * 60).
    // AutoRenew 开启后，校验登录态时可自动延长 Token 有效期。
    AutoRenew(true).
    // RenewMaxRefresh 表示剩余 TTL 小于等于该值时才触发续期。
    RenewMaxRefresh(3600).
    // RenewInterval 表示同一个 Token 两次自动续期之间的最小间隔。
    RenewInterval(60).
    // IsConcurrent 表示同一账号是否允许多端同时在线。
    IsConcurrent(true).
    // IsShare 表示命中共享条件时是否复用已有 Token。
    IsShare(false).
    // MaxLoginCount 表示同一作用域下最多保留多少个在线终端。
    MaxLoginCount(5).
    // Token 默认从 Header 读取，也可以开启 Cookie、Query 或 Body 读取。
    IsReadHeader(true).
    IsReadCookie(false).
    IsReadQuery(false).
    IsReadBody(false).
    // 生产环境一般建议关闭 Banner，日志按业务需要开启。
    IsLog(false).
    IsPrintBanner(false).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

## 常用配置

| 配置 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `AuthType` | `string` | `auth:` | 认证体系标识，用于隔离多套 Manager、Token、Session、权限和角色 |
| `KeyPrefix` | `string` | `dtoken:` | 存储 key 前缀，建议按项目或环境区分 |
| `TokenName` | `string` | `dtoken` | 读取 Token 时使用的 Header、Cookie、Query 或 Body 字段名 |
| `Timeout` | `int64`（秒） | `2592000` | Token 绝对过期时间 |
| `RefreshTokenTimeout` | `int64`（秒） | `2592000` | Refresh Token 绝对过期时间 |
| `AutoRenew` | `bool` | `true` | 是否在登录态校验时自动续期 |
| `RenewMaxRefresh` | `int64`（秒） | `1296000` | 自动续期触发阈值；剩余 TTL 小于等于该值时才考虑续期 |
| `RenewInterval` | `int64`（秒） | `-1` | 同一 Token 最小续期间隔；`-1` 表示不启用节流 |
| `ActiveTimeout` | `int64`（秒） | `-1` | 全局最大不活跃时长；`-1` 表示全局不限制，动态策略仍可启用检查 |
| `DynamicActiveTimeout` | `bool` | `false` | 允许登录时覆盖活跃超时；关闭时非零覆盖返回 `ErrInvalidParam` |
| `ConcurrencyScope` | `config.ConcurrencyScope` | `account` | 并发控制作用域，支持账号级和设备级 |
| `IsConcurrent` | `bool` | `true` | 是否允许同一账号并发登录 |
| `IsShare` | `bool` | `true` | 并发登录时是否复用已有 Token |
| `MaxLoginCount` | `int64`（数量） | `12` | 最大在线终端数量 |
| `ReplacedLoginExitMode` | `config.ReplacedLoginExitMode` | `old_device` | 非并发登录时保留新登录还是拒绝新登录 |
| `OverflowLogoutMode` | `config.LogoutMode` | `kickout` | 超过最大登录数时旧 Token 的处理方式 |
| `TokenStyle` | `contract.TokenStyle` | `uuid` | Token 生成风格 |
| `JwtSecretKey` | `string` | `dtoken-go`（占位值） | JWT 模式必须显式配置密钥；默认值、空字符串及纯空白密钥均会被拒绝 |
| `IsReadHeader` | `bool` | `true` | 是否从 Header 读取 Token |
| `IsReadCookie` | `bool` | `false` | 是否从 Cookie 读取 Token |
| `IsReadQuery` | `bool` | `false` | 是否从 Query 参数读取 Token |
| `IsReadBody` | `bool` | `false` | 是否从请求体读取 Token |
| `AsyncEvent` | `bool` | `true` | 是否异步触发事件监听 |
| `IsLog` | `bool` | `false` | 是否启用日志组件 |
| `IsPrintBanner` | `bool` | `true` | 是否打印启动 Banner |

## 命名空间规则

`AuthType` 和 `KeyPrefix` 会自动补齐结尾的 `:`：

```go
dt.NewBuilder().
    AuthType("admin").
    KeyPrefix("dtoken")
```

最终等价于：

```text
AuthType  = "admin:"
KeyPrefix = "dtoken:"
```

存储 key 通常会组合为：

```text
{编码后的 KeyPrefix}{编码后的 AuthType}v2:{业务前缀}{业务值}
```

例如：

```text
dtoken:admin:v2:token:xxx
dtoken:admin:v2:session:10001
```

两个命名空间分别编码：移除一个末尾分隔符，将内部 `\` 转为 `\\`、内部 `:` 转为 `\:`，再补上末尾 `:`。例如 `AuthType = "admin:token:"` 的存储片段为 `admin\:token:`，不会与 `admin:` 下的 Token 键混淆。随后统一追加固定 `v2:` 段；Manager、Nonce、OAuth2、Ticket、ShortKey 共用此规则。应用不需要把版本段写入 KeyPrefix 或 AuthType，命名空间编码由组件内部统一处理。

所有无版本空间均需显式迁移，即使 AuthType 和 KeyPrefix 没有特殊字符。先停止旧版本写入，再使用 [PrepareAuthUpgrade](../../design/namespace-copy_zh.md) 转换数据并保留剩余 TTL；源与目标可使用相同 KeyPrefix。原先未按当前组件边界编码的历史键仍需先核对和整理归属。新运行时不回退读取旧空间；不要只迁移 Token 而遗漏 Session、封禁及刷新凭证，重新建立登录态也仍须保留原封禁策略。

封禁记录包含内部 `loginId`、`kind`（`account`、`service`、`device`）字段，公开返回结构不变。账号封禁的 `loginID` 同样转义。运行时只访问规范键，并要求这两个字段齐全。缺少 loginId 或 kind 时，返回错误的接口报告 ErrInvalidParam；即使键后缀未变，旧记录也须离线转换。含反斜杠且缺少归属的旧标记无法可靠区分原始和转义账号，须依据可信资料补齐归属后迁移；不能仅凭旧键猜测账号。布尔查询仍沿用出错返回 `false` 的约定，需要错误信息时使用对应的 `Check` 或 `Get` 方法。

`AuthType` 和 `KeyPrefix` 会先去除首尾空白，缺少末尾 `:` 时自动补齐。规范化后必须含有非 `:` 字符，不能包含空白。`TokenName` 不会自动去除空白，必须非空且不含空白。三者各自最多 `64` 个 Unicode 码点，命名空间末尾的 `:` 也计入长度。

启用 `IsReadHeader` 或 `IsReadCookie` 时，`TokenName` 还必须符合 HTTP token 语法：ASCII 字母、数字，以及 `!#$%&'*+-.^_`、反引号、`|`、`~` 这些标点。仅启用 Query/Body 来源时，仍支持 Unicode 名称。

## 数值配置约束

时间类配置使用秒数，支持 `-1` 表示不限制：

| 配置 | 允许值 |
| --- | --- |
| `Timeout` | `-1` 或 `> 0` |
| `RefreshTokenTimeout` | `-1` 或 `> 0` |
| `RenewMaxRefresh` | `-1` 或 `> 0` |
| `RenewInterval` | `-1` 或 `> 0` |
| `ActiveTimeout` | `-1` 或 `> 0` |

`MaxLoginCount` 是数量而不是时长，允许 `-1` 表示不限制，或使用大于 `0` 的数量。

正数时间配置不能超过 `9223372036` 秒，这是 `time.Duration` 可表示的最大整秒数。该上限不适用于 `MaxLoginCount`。

不同配置项中 `-1` 的含义如下：

- `Timeout` 和 `RefreshTokenTimeout`：永不过期。
- `RenewMaxRefresh`：不设置 TTL 阈值，任意正数 TTL 都可以进入续期判断。
- `RenewInterval`：不启用续期节流。
- `ActiveTimeout`：全局不限制不活跃时间；开启动态配置后仍可使用单 Token 策略。

`RenewMaxRefresh` 的初始值是默认 30 天有效期的一半（15 天）。`Timeout` 和 `TimeoutDuration` 不会重新计算这个值。启用自动续期时，若将有效期缩短到两小时，可同时设置 `RenewMaxRefresh(3600)`。保留默认阈值会导致构建失败。

自动续期有额外约束：

- `AutoRenew(true)` 时，`Timeout` 不能为 `-1`。
- `RenewMaxRefresh` 不能大于 `Timeout`。
- `RenewInterval` 必须小于 `Timeout`。
- 如果启用了 `ActiveTimeout`，`RenewInterval` 也必须小于 `ActiveTimeout`。

`TimeoutDuration` 和 `RefreshTokenTimeoutDuration` 只接受正时长，不足一秒的部分向上取整。永久有效请使用 `Timeout(-1).AutoRenew(false)` 或 `RefreshTokenTimeout(-1)`。

```go
dt.NewBuilder().
    TimeoutDuration(2 * time.Hour).
    RenewMaxRefresh(3600).
    RefreshTokenTimeoutDuration(30 * 24 * time.Hour)
```

## Token 读取来源

已启用来源按以下顺序读取：`TokenName` 指定的 Header、`Authorization`、Cookie、Query、表单 Body。Header 支持原始 Token 和 `Bearer` 前缀。空值或无法解析的 Header 会被跳过，`TokenName` 为 `Authorization` 时也遵循此规则。一旦提取出 Token，认证失败不会回退到其他来源。

DToken-Go 至少需要开启一个 Token 来源：

```go
dt.NewBuilder().
    IsReadHeader(true).
    IsReadCookie(false).
    IsReadQuery(false).
    IsReadBody(false)
```

如果四种来源都关闭，构建 Manager 会失败。

## 可选模块

Nonce、OAuth2、Ticket 和 ShortKey 在各自包中配置，通过 Manager 构造器和 NewService 显式组合。根 Builder 只配置认证引擎和基础组件，不提供能力开关。服务可复用 auth.Config()、auth.Storage() 和 auth.Codec()，以 auth 作为事件发布器；HTTP 上下文通过 WithCapabilities 注入。详见[能力指南](../security/advanced-features_zh.md)。

## Cookie 配置

开启 Cookie 读取时，可以配置 Cookie 属性：

```go
auth, err := dt.NewBuilder().
    IsReadHeader(false).
    IsReadCookie(true).
    CookieDomain("example.com").
    CookiePath("/").
    CookieSecure(true).
    CookieHttpOnly(true).
    CookieSameSite(config.SameSiteNone).
    CookieMaxAge(7200).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

Cookie 配置约束：

- `CookieConfig` 不能为 `nil`，除非没有开启 `IsReadCookie`。
- `CookieDomain` 可以为空；非空时必须是合法的 Cookie 域名，不能包含协议或端口，允许以点开头。
- `CookiePath` 不能为空，必须以 `/` 开头，且不能包含控制字符、分号或非 ASCII 字符。Unicode 路径应使用百分号编码。
- `CookieMaxAge` 必须在 `0` 到当前平台 `int` 最大值之间（32 位平台为 `2147483647`，64 位平台为 `9223372036854775807`）。
- `SameSiteNone` 必须搭配 `CookieSecure(true)`。

Cookie 默认属性如下：

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `Domain` | `string` | `""` | 仅作用于当前主机 |
| `Path` | `string` | `/` | Cookie 路径 |
| `Secure` | `bool` | `false` | 允许通过 HTTP 发送 |
| `HttpOnly` | `bool` | `true` | JavaScript 不可读取 Cookie |
| `SameSite` | `config.SameSiteMode` | `Lax` | SameSite 策略 |
| `MaxAge` | `int64`（秒） | `0` | 会话 Cookie，不设置显式最大存活时间 |

## 内置日志和协程池

`GetLoggerConfig()` 和 `GetRenewPoolConfig()` 返回 Builder 内部可修改的配置。请在构建前调整。传入 `LoggerConfig(nil)` 或 `RenewPoolConfig(nil)` 会恢复相应默认配置，已构建的实例不受影响。

启用 `IsLog(true)` 后，内置日志默认使用 Info 级别，同时输出到文件和控制台。`LoggerLevel` 和 `LoggerTimeFormat` 设置级别与时间格式。`LoggerStdout(false)` 关闭控制台输出，`LoggerStdoutOnly(true)` 仅输出到控制台。文件大小与备份策略见[组件生态](../integration/component-ecosystem_zh.md)。

| Builder 方法 | 默认值 | 约束 |
| --- | --- | --- |
| `RenewPoolMinSize`、`RenewPoolMaxSize` | 20、200 | 初始容量为最小值，要求 `0 < MinSize <= MaxSize <= 2147483647` |
| `RenewPoolScaleDownRate`、`RenewPoolScaleUpRate` | 0.3、0.8 | 缩容和扩容阈值满足 `0 <= Down < Up <= 1` |
| `RenewPoolCheckInterval`、`RenewPoolExpiry` | 30 秒、1 分钟 | 检查间隔和空闲回收时间均为正的 `time.Duration` |
| `RenewPoolPreAlloc`、`RenewPoolNonBlocking` | `false`、`true` | 内置池动态扩缩容和非阻塞提交要求保持这两个值 |
| `RenewPoolPrintStatusInterval` | 0 | 负值构建失败。正值且启用日志时定期输出池状态，也适用于自定义池 |

未直接注入池时，Builder 仅在 `AutoRenew(true)` 时调用池工厂。仅开启活跃检测或异步事件不会自动创建池。无池或池拒绝任务时，活跃更新和事件分发可能在调用线程执行，普通自动续期跳过本次机会。详见[异步维护](../../design/auto-renew_zh.md)。

## 配置组合建议

| 场景 | 建议配置 |
| --- | --- |
| 普通后台系统 | `IsConcurrent(true)`、`IsShare(false)`、`MaxLoginCount(3~5)` |
| 同端复用 Token | `IsConcurrent(true)`、`IsShare(true)`、`ConcurrencyScope(device)` |
| 只允许单端登录 | `IsConcurrent(false)`、`ReplacedLoginExitMode(old_device)` |
| 保留旧登录拒绝新登录 | `IsConcurrent(false)`、`ReplacedLoginExitMode(new_device)` |
| 多认证体系 | 为每套体系设置独立 `AuthType`，共享或隔离 `KeyPrefix` 按部署策略决定 |
| Redis 生产部署 | 使用 Redis Storage，并按环境设置明确的 `KeyPrefix` |

## 相关文档

- [多认证体系](../core/multi-auth_zh.md)
- [并发登录策略](../core/concurrency-login_zh.md)
- [Token 风格](../core/token-style_zh.md)
- [Redis 存储](../integration/redis-storage_zh.md)
