# 登录认证指南

[English](../core/authentication.md) | 中文文档

本文 `dt` 表示根包。`Build()` 自动注册；默认体系使用 `dt.XXX()`，其他体系使用 `dt.AuthType("user").XXX()`，业务方法签名与实例一致。见 [Auth API](../../api/auth_zh.md)。

## 基本登录

### 初始化

<!-- dtoken-compile: complete-example -->
```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "context"

    "github.com/Zany2/dtoken-go/storage/memory"
)

func initDToken() {
    _, err := dt.NewBuilder().
        Storage(memory.NewStorage()).
        Build()
    if err != nil {
        panic(err)
    }
}

func main() {
    initDToken()
    defer dt.CloseAll()

    ctx := context.Background()
    token, _ := dt.Login(ctx, dt.LoginOptions{LoginID: "10001"})
    _ = token
}
```

### 简单登录

```go
ctx := context.Background()

// 默认登录
token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001"})

// 指定设备类型
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web"})

// 指定设备类型和设备 ID
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "app", DeviceID: "ios-iphone-15"})
```

### 指定过期时间登录

```go
ctx := context.Background()

// 当前 token 单独设置 2 小时过期
token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Timeout: 2*time.Hour})

// 同时指定设备类型和设备 ID
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Timeout: 2*time.Hour, Device: "web", DeviceID: "chrome-mac"})
```

`LoginOptions.Timeout` 为正时，首次签发将原始时长传给存储；否则使用全局有效期。Token 详情以秒保存有效期，非整秒向上取整。共享登录、自动续期及 `LoginByToken` 按该秒数重新设置有效期。例如首次传入 `1500*time.Millisecond`，后续共享时使用 2 秒。需要每次保持相同时长时，请使用整秒值。

### 基于旧 Token 续期登录

```go
ctx := context.Background()

err := dt.LoginByToken(ctx, token)
```

`LoginByToken` 校验 Token 和 Session 后提交强制续期任务，沿用 Token 详情中保存的时长，跳过自动续期阈值与间隔。协程池不可用时在调用线程执行。返回 `nil` 表示前台校验通过，实际续期结果以存储状态和 `EventRenew` 为准。

`RenewTimeout(ctx, token, timeout)` 同步修改有效期。正数使用指定时长，非正数使用全局配置。它保留最近活跃时间，不缩短已有的更长或永久 Session。两个入口在账号锁内各读取一次 Token 详情用于前台校验。手动续期在写入前再次核对主记录，有限期主记录只更新 TTL，详情中的有效期秒数变化时才重新编码。永久化优先使用 `Persist`，普通存储通过读取原值后写回实现。

自动续期使用存储返回的精确剩余时长比较阈值；不足一秒但尚未过期的 Token 仍可续期。共享登录会使此前排队的维护任务失效，防止旧任务覆盖较新的活跃时间。有限期 Token 若在实际续期前过期，不会发送续期成功事件。

自动续期和强制续期在后台复核所需的活跃记录，包括动态模式中单独关闭超时的策略。启用超时时，按存储时间和当前登录批次待写时间中的较大值判断。记录缺失、损坏或排队期间已超时，都会跳过续期。后台复核不增加前台校验的存储请求。

活跃时间或策略 TTL 写入失败时不发布 `EventRenew`。多键续期按顺序执行，后续写入失败不会回滚之前已更新的 TTL。

## 检查登录状态

`IsLogin`、`CheckLogin` 和 `GetLoginID` 共用同一套校验逻辑。Manager 已关闭或 Token 为空时，直接返回，不访问存储。否则先读取一次 Token 主记录，解析身份和状态。主记录缺失、已失效或已撤销时立即返回。主记录有效时，若 `ActiveTimeout > 0 || DynamicActiveTimeout` 成立，再读取一次活跃记录。校验不加载 Token 详情、Session、Extra 或封禁记录，也不调用通用 Codec。续期、活跃刷新和超时清理产生的存储操作另计。

校验失败时，`IsLogin` 返回 `false`，`CheckLogin` 返回具体错误，`GetLoginID` 返回空账号 ID 和同一类错误。读取存储失败返回 `ErrStorageUnavailable`。必需的活跃记录缺失、格式错误，或时间戳为布尔值、小数或负数时，返回 `ErrInvalidToken`。只有确认不活跃超时才返回 `ErrActiveTimeout`。

需要执行访问限制时，HTTP 组合检查显式设置 `CheckDisable: true`，或在业务入口调用对应的 `CheckDisable` / `CheckDisableDevice` / `CheckDisableDeviceAndDeviceID`。角色权限检查和按 Token 访问 Session 也不代表已经执行封禁检查。自省、新登录和刷新签发继续检查限制。

```go
ctx := context.Background()

// 返回布尔值
isLogin := dt.IsLogin(ctx, token)

// 未登录时返回错误
err := dt.CheckLogin(ctx, token)
```

排查失败时，先区分调用入口。直接调用 `dt.CheckLogin` 时，空 Token、主记录不存在（包括自然到期）或已注销均返回 `ErrInvalidToken`。踢出、顶替标记仍在时分别返回 `ErrTokenKickout`、`ErrTokenReplaced`。HTTP 请求上下文 `Auth().CheckLogin` 在绑定有效但没有读到 Token 时返回 `ErrNotLogin`。中间件启用 `CheckLogin` 后可通过 `LoginError` 统一映射凭据错误。详见[验收用例](../integration/validation_zh.md)。

## 获取登录信息

### 获取登录 ID

```go
ctx := context.Background()

loginID, err := dt.GetLoginID(ctx, token)
```

### 获取 Token 信息

`GetTokenInfo` 读取已存储的元数据，成功返回不代表登录态有效；它不检查账号或设备封禁、活跃超时及 Session 有效性。普通登录态判断请使用 `IsLogin` 或 `CheckLogin`。这些方法以及 `GetLoginID` 等身份查询校验凭据及启用的活跃超时，正常路径不读取账号 Session 或封禁记录。访问凭据只解析固定字段，遇到未知格式时直接拒绝；存储 TTL 决定绝对过期，续期资格交由后台维护判断。

依赖 Session 内容的操作及 `IntrospectToken` 仍校验账号 Session。自省查询在读取 `Extra` 前确认 Token 的剩余有效期。按账号或 Token 查询权限、角色时优先使用 AccessProvider，仅在未配置或返回 nil 时加载 Session。单独删除或损坏 Session 不会使普通登录校验中的 Token 失效。撤销凭据请使用注销或踢人 API。

不活跃超时清理会加载 Session。自动续期检查封禁状态和 Session TTL，Session 键缺失时停止，无需解码 Session。仅刷新活跃时间时会复核凭据生命周期，无需读取 Session 或封禁记录。

```go
ctx := context.Background()

info, err := dt.GetTokenInfo(ctx, token)
if err == nil {
    fmt.Println("认证体系:", info.AuthType)
    fmt.Println("登录 ID:", info.LoginID)
    fmt.Println("设备类型:", info.Device)
    fmt.Println("设备 ID:", info.DeviceID)
    fmt.Println("创建时间:", info.CreateTime)
    fmt.Println("有效期:", info.Timeout)
    fmt.Println("不活跃超时:", info.ActiveTimeout)
    fmt.Println("扩展数据:", info.Extra)
}
```

当前 `TokenInfo` 包含：

- `AuthType`
- `LoginID`
- `Device`
- `DeviceID`
- `CreateTime`
- `Timeout`（正秒数或 `-1`，后者表示永久有效）。已存详情中的 `0` 无效。登录参数传 `0` 时，签发前会先解析为配置的有效期。
- `ActiveTimeout`（秒；`0` 表示继承 Manager 配置）
- `Extra`

登录在清理或顶替已有登录之前，先校验 `Extra` 和 `TerminalExtra` 是否可编码。非 nil 的 Token `Extra` 通过配置的 Codec 独立编码一次，本次登录保留该结果的字节副本，写入独立扩展键时直接复用；nil 不创建扩展键，空 map 仍创建。`TerminalExtra` 预检后仍随完整 Session 编码。刷新令牌签发和轮换复用同一登录路径，但完整刷新记录仍需单独编码。本次优化不改变公共 API 或存储格式。

### 获取 Token 其他信息

```go
ctx := context.Background()

device, err := dt.GetDevice(ctx, token)
deviceID, err := dt.GetDeviceID(ctx, token)
createTime, err := dt.GetTokenCreateTime(ctx, token)
ttl, err := dt.GetTokenTTL(ctx, token)
```

`GetTokenTTL` 只查询主记录的剩余整秒数，不触发续期。`-2` 表示键不存在，`-1` 表示永不过期，`0` 可能表示剩余不足一秒。失效标记也可能保留正 TTL。判断登录态请调用 `CheckLogin`，不要仅比较 TTL。

## 登出

### 根据 Token 登出

```go
ctx := context.Background()

err := dt.LogoutByToken(ctx, token)
```

### 根据账号维度登出

```go
ctx := context.Background()

// 登出指定账号的所有终端
err := dt.LogoutByLoginID(ctx, "10001")

// 登出指定账号下某个设备类型的所有终端
err = dt.LogoutByDevice(ctx, "10001", "web")

// 登出指定账号下某个设备类型 + 设备 ID 的终端
err = dt.LogoutByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

## 踢人下线

### 根据 Token 踢人

```go
ctx := context.Background()

err := dt.KickoutByToken(ctx, token)
```

### 根据账号维度踢人

```go
ctx := context.Background()

err := dt.KickoutByLoginID(ctx, "10001")
err = dt.KickoutByDevice(ctx, "10001", "web")
err = dt.KickoutByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

被踢下线的 token 不会立即从存储中删除，而是会被标记为 `kickout` 状态，后续校验时会返回对应错误。

## 顶人下线

### 根据 Token 顶人

```go
ctx := context.Background()

err := dt.ReplaceByToken(ctx, token)
```

### 根据账号维度顶人

```go
ctx := context.Background()

err := dt.ReplaceByLoginID(ctx, "10001")
err = dt.ReplaceByDevice(ctx, "10001", "web")
err = dt.ReplaceByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

被顶下线的 token 会被标记为 `replaced` 状态，适合用在“新登录挤掉旧登录”的场景中。

### 下线操作的处理成本

账号、设备类型和具体设备入口在账号锁内读取一次 Session，筛选目标终端。正常有效凭据的主记录每个只读取一次：归属检查、存活判断和 Extra 清理复用该记录，不读取 Extra 的内容。踢下线、顶替直接使用已匹配的终端条目，不逐项重新遍历 Session，也不复制整份终端、角色或权限列表。

普通登出批量删除目标主记录、详情和 Extra。踢下线和顶替逐项保存状态，优先沿用当前剩余 TTL。主记录已过期或已写入下线状态时，批量注销仍清理陈旧的 Session 索引和经核对属于该账号的刷新关联，保留已有下线原因，不补发注销事件。续期键和活跃键统一批量删除。最后只保存一次发生变化的 Session，或删除空 Session，释放账号锁后再发布事件。

直接调用 `Logout`、`Kickout`、`Replace` 时，正常路径读取主记录三次。锁前确定账号和登录批次，入锁后读取一次详情并核对身份，读取 Session 后再核对主记录中的 `AccessID` 和撤销状态。即使账号、设备等终端信息相同，若登录批次已变化，旧请求也会停止处理。正常路径只读取并解码一次 Session，不加载 Extra 内容。以上次数不含活跃检测、TTL 查询及刷新关联清理。

Session 或对应终端缺失时仍可清理显式指定的凭据。Session 损坏、归属不符或存储故障时返回错误。疑似不活跃超时还需加载上下文并在锁内复核，可能产生额外读取。

这些步骤按顺序执行，不提供跨键事务：中途存储失败返回错误，可能已有部分凭据下线；Session 索引在清理成功后才写回，以便再次按账号或设备清理。重试踢下线或顶替时，不会为此前已经写入的状态重复发布事件。

## 在线终端统计

```go
ctx := context.Background()

count, err := dt.GetOnlineTerminalCount(ctx, "10001")
webCount, err := dt.GetOnlineTerminalCountByDevice(ctx, "10001", "web")
singleCount, err := dt.GetOnlineTerminalCountByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

## 登录配置

下面各配置片段是独立的构建方案，不要在同一进程中连续构建同名体系；需要同名独立实例时使用 BuildInstance。

### 并发登录

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`IsConcurrent(true)` 表示允许同账号多端并发登录。  
`IsConcurrent(false)` 表示新登录时会处理旧终端。

### 共享 Token

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    IsShare(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

同时启用 `IsConcurrent` 和 `IsShare` 时，按终端列表从新到旧查找第一个可复用的 Token。去除首尾空白后，只匹配非空的设备字段：

| 本次提供的字段 | 候选终端 |
|---|---|
| 均未提供 | 不限定设备 |
| 仅 `Device` | 设备类型相同 |
| 仅 `DeviceID` | 设备 ID 相同，不限定类型 |
| 两者都提供 | 类型和 ID 均相同 |

同一次登录只查询一次相同的封禁范围；候选终端有额外设备字段时，仍会检查对应范围。结果不跨请求复用。

指定非空 `Token`、非零 `Timeout` 或 `ActiveTimeout`、非 nil 的 `Extra` 或 `TerminalExtra` 时跳过共享。关闭共享或使用双 Token 登录时也会独立签发。

共享登录保留原 Token 身份和超时策略。主映射与详情值未变化时，有限期使用 `Expire`，永久有效期优先使用可选 `Persist`；Extra 跟随延期，不解码其内容。不支持 Persist 的普通存储通过读取原值后写回实现永久化，两步之间不保证原子性。Session 保留更长或永久有效期，活跃时间及续期标记仍会刷新，成功复用仍发布共享登录事件。续期操作发现键缺失时返回错误，不重新创建缺失凭据。这项优化减少值重写，不保证减少命令数。

### 最大登录数

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(3).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

当 `MaxLoginCount > 0` 时，超过上限的旧终端会被自动清理。

### 登录中的 Session 写入

新登录将过期终端整理、超限淘汰或顶替，以及新终端追加合并到一次最终 Session 保存，不再每移除一个终端就序列化并写回整个会话。共享登录未改变列表时不保存 Session 内容；需要整理或淘汰时，完成后保存一次。Token 状态、附属键及 TTL 维护仍单独执行，上述次数仅指 Session 内容写入。

这里统计的是一次内部登录阶段；刷新令牌轮换还包含旧终端退出，退出阶段的 Session 写入另计。

普通顶替保留账号数据、历史计数及更长的已有 Session TTL；如果按需整理发现所有旧终端都失效，则仍按原规则重建 Session，重置账号数据和历史计数，并采用本次登录的有效期。重建成功时直接写入新会话，省去中间的 Session 删除，销毁、创建及登录事件仍在释放账号锁后按顺序发布。

登录触发的顶替、超限淘汰及共享登录淘汰，会将账号锁内核对过的主记录直接用于状态写入和 Extra 删除，不再次读取主记录或 Extra 内容。登录前核实有效占位仍有独立读取：正常候选被检查一次、选中下线后再核对一次；这不表示整个登录只有一次 GET。下线状态沿用当前剩余 TTL，TTL 不可用时复用已知凭据的期限。

中途失败会尝试保存已完成的列表清理；新 Token 持久化失败仍移除本次追加的终端。失败路径可能有额外写入，不恢复已经下线的旧凭据，也不提供跨键事务保证。

若旧 Session 已成功删除或被新会话覆盖，后续签发失败仍会在解锁后发布一次旧会话的 `EventDestroySession`。删除失败或仅回收未成功签发的新会话不会触发该事件。

普通登录的访问凭证签发阶段失败时，不发布本次的 `EventCreateSession` 或 `EventLogin`。双 Token 登录先完成访问凭证签发并发布相应事件，再签发刷新凭证。即使后一个阶段失败，先前已发布的事件也不会撤回；需要确认整对凭证已签发时，请检查接口返回值或监听 `EventRefreshTokenCreate`。

## 自动续期

### 配置方式

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(24 * 60 * 60).
    AutoRenew(true).
    RenewMaxRefresh(30 * 60).
    RenewInterval(60).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 工作机制

1. 开启 `AutoRenew` 后，前台登录校验通过即提交维护任务，同一登录批次的并发请求共用待执行任务。
2. 后台任务确认 Token 剩余 TTL 为正。若 `RenewMaxRefresh > 0`，剩余 TTL 还需小于或等于该阈值。若 `RenewInterval > 0`，仅在确认间隔标记不存在时续期。标记仍在或查询失败时跳过本次续期，不影响前台校验结果。
3. 达到续期条件后，复核凭据归属、活跃策略、账号和设备封禁以及 Session TTL。Session 不存在时停止续期。
4. 更新凭据和相关记录的有效期，释放账号锁后发布 `EventRenew`。未达到续期条件的有效请求仍可刷新活跃时间。

## 活跃超时

### 配置方式

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(24 * 60 * 60).
    ActiveTimeout(30 * 60).
    RenewMaxRefresh(3600).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 工作机制

开启 `ActiveTimeout` 后，系统会为 token 维护活跃时间：

1. 登录成功时初始化活跃时间
2. 取存储时间与当前 Manager 已接收、尚待写入的同一登录代次活跃时间中的较大值。按 Unix 秒计算，空闲时长严格大于有效超时时间才算超时。
3. 校验通过后提交维护任务。无可用池或提交失败时，活跃更新可同步执行，本次普通自动续期跳过。
4. 超时返回 `ErrActiveTimeout`，无需等待清理完成。后台任务复核身份和活跃时间后，仍超时才尝试写入 `ACTIVE_TIMEOUT`。池拒绝清理任务时不会同步清理。

`Timeout` 表示绝对过期时间，`ActiveTimeout` 表示不活跃超时，两者可以同时存在。

### 单次登录自定义活跃策略

默认只使用 Manager 的 `ActiveTimeout`。需要单 Token 覆盖时，在 Builder 中显式设置 `DynamicActiveTimeout(true)`，或使用 `config.Config.SetDynamicActiveTimeout(true)`。

<!-- dtoken-compile: dynamic-activity -->
```go
package main

import (
    "context"
    "log"
    "time"

    dt "github.com/Zany2/dtoken-go"
)

func main() {
    auth, err := dt.NewBuilder().
        ActiveTimeout(30 * 60).
        DynamicActiveTimeout(true).
        BuildInstance()
    if err != nil {
        log.Print(err)
        return
    }
    defer auth.Close()

    ctx := context.Background()
    token, err := auth.Login(ctx, dt.LoginOptions{
        LoginID: "1001",
        ActiveTimeout: 10 * time.Minute,
    })
    if err != nil {
        log.Print(err)
        return
    }
    if err := auth.CheckLogin(ctx, token); err != nil {
        log.Print(err)
    }
}
```

`LoginOptions.ActiveTimeout` 使用 `time.Duration`：`0` 继承全局、正数为自定义时长、负数不限制。开关关闭时，任何非零覆盖都在登录副作用之前返回 `ErrInvalidParam`，不会静默忽略或顶替旧登录。Manager 配置和 TokenInfo 中的时长单位为秒。

校验先读 Token 身份及状态，再根据 Manager 的 `ActiveTimeout > 0 || DynamicActiveTimeout` 决定是否读取活跃记录。动态模式从该记录解析覆盖值；没有覆盖值则继承全局。单 Token 不限制也必须读取记录才能得知，缺失或损坏不能当作“不限制”。基础校验、终端存活判断和超时清理使用同一规则，不加载 Extra。

活跃策略记录在登录时创建，刷新令牌轮换保留覆盖值；手动和自动续期维护其 TTL。禁用不活跃过期时不必持续刷新时间戳，但不能让策略记录提前过期。关闭 `AutoRenew` 不会关闭有效请求的活跃刷新；池拒绝时仍同步回退活跃更新。

同一命名空间的实例必须使用一致的活跃配置。不要对已有 Token 静默切换动态开关：它会改变覆盖值的解释；有覆盖值的刷新凭据在动态配置关闭时会在消费前被拒绝。

## 完整配置示例

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    TokenName("dtoken").
    Timeout(24 * 60 * 60).
    ActiveTimeout(30 * 60).
    AutoRenew(true).
    RenewMaxRefresh(30 * 60).
    RenewInterval(60).
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(3).
    IsReadHeader(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

## 相关文档

- [快速开始](../../tutorial/quick-start_zh.md)
- [权限管理](../core/permission_zh.md)
- [注解鉴权](../integration/annotation_zh.md)
- [JWT 指南](../security/jwt_zh.md)
