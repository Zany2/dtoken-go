[English](auto-renew.md) | 中文文档

# 自动续签设计

本文的 auth 是根包构建的 Auth，dt 表示根包；gindt 表示 Gin 适配器，memory 表示 storage/memory，adapter 表示 contract。HTTP 示例先通过 WithAuth(auth) 绑定请求。内部流程位于 internal/engine/internal_maintenance.go 和 internal_lifecycle.go；应用不直接导入 internal。

## 设计目标

自动续签的目标是：

- 让活跃用户尽量不因 Token 到期而频繁重新登录
- 避免每次登录校验都做重型同步操作
- 通过阈值和节流机制控制续签频率
- 通过协程池提升高并发下的稳定性

## 核心设计

### 异步续签策略

`IsLogin`、`CheckLogin`、`GetLoginID` 和 HTTP 纯登录检查共用 `internal_login_check.go` 中的 `checkLogin`：读取主记录、检查启用的不活跃超时，再调度维护。主记录是 `dtm:2:` 轻量映射，仅识别状态、账号和登录批次，不解码完整 TokenInfo、Extra 或 Session。全局活跃检测及动态配置均关闭时，前台只需一次 Token GET；否则另读一次活跃记录，不包含后续维护及同步回退的读取。设备查询、显式封禁检查及权限检查按需读取详情，不能套用基础校验的读取次数。

`prepareLoginMaintenance` 将同一 Token 生命周期的并发请求合并为一个待执行任务。队列和任务闭包只捕获 `LoginID + AccessID`，不保留完整 TokenInfo 或 Extra。仅按配置决定是否调度自动续期资格检查或活跃维护；Token TTL、续期阈值和间隔检查放在工作线程中执行。启用活跃跟踪时，接收任务会记录最近一次成功请求的时间。既不满足续期条件又无需刷新活跃时间时，工作线程直接结束，不加载 Token 和 Session 记录。

单独删除或损坏 Session 不再使普通 Token 校验失败。撤销凭据应使用注销或踢人 API。依赖 Session 内容的操作仍拒绝无效会话；自动续期只检查 Session key 的 TTL，不再解码内容，缺失时停止续期。仅活跃更新复核主映射身份并读取活跃策略记录，不读取详情、Session 或封禁记录。进入续期分支时检查封禁状态，限制只阻止续期，不阻止纯登录检查已接受的活跃更新；详情读取失败时也回退到轻量活跃更新，仍重新核对主记录身份。

只延长 Session 有效期时，不重新序列化和写回内容：已有更长或永久 TTL 保留，较短 TTL 使用 Expire，需要永久化时优先使用可选 `contract.PersistentStorage.Persist`。Memory 和 Redis 实现该能力；普通存储以读取原始值后 Set(0) 回退，不解码，但不保证跨操作原子性。缺失 Session 不会被续期创建。手动续期仍保留前置完整会话校验，共享登录仍读取终端索引，两者不再为续期写回未变化的 Session。

手动 `RenewTimeout` 只修改活跃标记的有效期，不刷新活跃时间。前置校验后，有限期使用一次 `Expire`，省去再次 Get + Set；永久化优先使用 `Persist`，普通存储以原值 Get + Set(0) 回退。Token、Extra 的有效期跟随请求时长，支持缩短；Session 保留更长或永久有效期。若活跃标记在校验后消失，续期返回错误，不初始化新时间，也不发布续期成功事件；此前已完成的写入不回滚。普通存储的永久化回退不保证原子性，原生 TTL 操作不会覆盖并发更新的值。后台活跃维护仍写入已接受请求的活跃时间。

不活跃超时判断取有效的持久化活跃时间与当前 Manager 内同一生命周期已接受、待写入的活跃时间中的较大值。登录校验、终端查询和过期终端清理统一遵循此规则，避免协程池排队导致已接受的活跃记录被忽略。已取消任务及其他生命周期的记录不参与判断；持久化标记缺失、损坏或读取失败时仍判定校验失败。排队活跃时间仅对当前 Manager 可见，其他实例需等待持久化后才能读取。

`submitAsync` 优先使用配置的协程池。没有池或提交失败时，自动续期跳过本次任务并释放占位，后续请求可再次尝试；启用活跃超时时仅同步回退活跃更新，不顺带执行自动续期。显式 `LoginByToken` 强制维护和事件投递也同步回退。回退工作仍受 Manager 跟踪，不创建额外 goroutine；Manager 关闭期间拒绝新任务。

Session 内容更新及未续期时的活跃时间更新优先使用可选 `contract.UpdateStorage.Update`，只更新已有值并保留有效期。Redis 通过一条 `SET XX KEEPTTL` 完成，缺失键返回错误。Memory 和普通自定义存储继续使用 TTL + Set 回退；该回退不保证两步之间的原子性。显式续期仍按目标有效期写入。动态模式下，禁用不活跃过期的策略记录也随主 Token 续期，但不刷新其时间戳。

仅维护活跃时间时，若已存储时间覆盖了最新待处理请求时间（例如同一秒内重复请求），则跳过写入；仍会复核主映射身份和活跃策略。完成检查与任务移除共用已有合并锁：更新的合并时间会继续写入，任务完成后的新请求会重新预留任务。无需推进时间时，不调用原生 Update，普通存储也省去 TTL + Set。同步活跃回退同样适用；这不是跨请求认证缓存。凭据续期成功时，即使活跃时间戳不变，也仍更新活跃记录的有效期。

池接收任务时，校验不等待后台维护完成，工作线程可能在调用方收到结果前启动；活跃更新同步回退时会增加当前请求耗时。`contract.Pool.Submit` 必须并发安全、非阻塞，接收后恰好异步执行一次，拒绝时返回错误且不能执行任务。自定义池不得内联执行或等待空闲容量；内置 ants 池在 `NonBlocking=false` 时返回配置错误。任务合并限制同一生命周期的并发维护，任务完成后的新请求仍可再次调度资格检查。

一次 `httpauth.Check` 组合检查复用 Token 身份。纯登录检查只需轻量主记录及按配置启用的活跃记录。封禁、权限或角色规则还会读取详情。正常路径中，仅在权限或角色需要回退到 Session 时读取并解码一次 Session，两类规则可共享该结果。`AccessProvider` 返回非 nil 空切片表示明确无授权，不触发回退。复用仅限本次检查，后台维护独立复核。

## 工作流程

### 同步部分

```text
1. 读取主记录，拒绝缺失、失效状态、撤销或格式错误的凭据
2. 按 Manager 配置决定是否读取活跃记录；读取后解析动态覆盖或使用全局时长
3. 不活跃超时则提交后台清理并返回错误，不同步读取 Session
4. 校验成功后，按配置预留或合并续期、活跃维护任务
5. 提交任务，返回登录校验成功；池拒绝时活跃更新可能同步回退
```

### 异步部分

```text
单个维护任务
  ↓
1. 在账号锁内复核任务代次，检查续期 TTL、阈值和间隔；
   无需续期且无需刷新活跃时间时结束
  ↓
2. 若无需续期，只复核主记录和活跃记录，按需更新活跃时间后结束
   否则读取详情，复核登录代次、启用的活跃策略和封禁状态
  ↓
3. 允许续期时，先确认 Session TTL，再按 Token 自身时长更新凭据
   保留更长或永久的 Session TTL，按配置写入续期间隔标记
  ↓
4. 按需写入最近一次请求的活跃时间
   动态策略禁用不活跃超时时，续期只同步策略记录的 TTL
  ↓
5. 释放账号锁，续期及所需的活跃维护均成功后发布 EventRenew
```

旧任务不能维护后来复用同一 Token 值的新登录。活跃时间采用记录的请求时间，而不是工作线程实际执行时间。

`LoginByToken` 校验已有登录后请求强制维护，不受 `AutoRenew`、阈值和间隔资格检查限制。池接收时异步执行，无池或拒绝时同步回退；维护失败不通过此接口返回，需要同步续期结果时应使用 `RenewTimeout`。

## 续签触发条件

当前实现中，自动续签通常需要同时满足这些条件：

- `AutoRenew = true`
- `Timeout > 0`
- Token 当前 TTL 大于 0
- `TTL <= RenewMaxRefresh`，或者 `RenewMaxRefresh == -1`
- 未命中 `RenewInterval` 的节流限制

节流标记通常使用配置的 `RenewInterval`。当 Token 的正有效期不大于该间隔时，标记时长改为本次有效期的一半。例如 Token 有效期为 60 秒、`RenewInterval = 300` 时，实际间隔为 30 秒。首次登录、共享登录、自动或强制续期及 `RenewTimeout` 均遵循此规则；手动续期会按新有效期重设标记。计算保留时长精度，支持不足一秒的有效期。禁用间隔和无限期 Token 保留原有语义。续期仍需要在 Token 到期前有满足条件的请求，并及时执行维护任务。

默认 `RenewMaxRefresh` 为 15 天。缩短全局有效期时请同时核对[配置约束](../guide/reference/configuration_zh.md)。设置 `RenewMaxRefresh(-1)` 且不启用节流时，每次独立校验都可能触发续期。

## 触发时机

凡是内部走登录校验流程的场景，都可能触发自动续签：

### 1. 中间件认证

```go
r.Use(gindt.AuthMiddleware(ctx))
```

### 2. 注解式登录校验

```go
router.GET("/profile",
    gindt.CheckLoginMiddleware(ctx, nil, handleAuthFail),
    handleProfile,
)
```

### 3. 手动检查登录

```go
auth.IsLogin(ctx, token)
auth.CheckLogin(ctx, token)
```

### 4. 获取已校验的登录信息

```go
auth.GetLoginID(ctx, token)
auth.GetDevice(ctx, token)
```

`auth.GetTokenInfo` 只读取存储中的 Token 信息，不执行登录校验，因此不会触发自动续签。

## 配置选项

### 启用自动续签

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(86400).
    RenewMaxRefresh(-1).
    AutoRenew(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 指定续签触发阈值

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(86400).
    AutoRenew(true).
    RenewMaxRefresh(3600). // 剩余 1 小时内才触发续签
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 指定最小续期间隔

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(86400).
    AutoRenew(true).
    RenewMaxRefresh(3600).
    RenewInterval(300). // 同一 Token 至少 5 分钟才续一次
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 结合最大不活跃时长

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(86400).
    ActiveTimeout(1800).
    AutoRenew(true).
    RenewMaxRefresh(3600).
    RenewInterval(300).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

**效果**：
- 活跃用户在接近过期时自动续签
- 超过 `ActiveTimeout` 后，登录校验返回 `ErrActiveTimeout`，与主动踢下线的状态不同
- 续签不会因高频请求无限制执行

## 并发安全

### Storage 接口是上下文化的

```go
type Storage interface {
    Set(ctx context.Context, key string, value any, expiration time.Duration) error
    Get(ctx context.Context, key string) (any, error)
    Delete(ctx context.Context, keys ...string) error
    Exists(ctx context.Context, key string) bool
    Expire(ctx context.Context, key string, expiration time.Duration) error
    TTL(ctx context.Context, key string) (time.Duration, error)
    Ping(ctx context.Context) error
}
```

### 协程池支持

`Builder.SetPool` 直接注入实现 `adapter.Pool` 的实例，优先于池工厂。没有注入实例时，只有 `AutoRenew(true)` 才会调用池工厂，默认使用 `pool/ants`。仅开启活跃检测或异步事件不会创建默认池。详见[组件选择](../guide/integration/component-ecosystem_zh.md)。

## 续签失败处理

### 处理策略

池已接收的维护任务独立于校验结果执行。池拒绝时，活跃维护可能同步回退并增加请求耗时；该回退会跳过可选的自动续期。

1. 维护失败不追溯改变本次已经成功的校验结果
2. 续期涉及多个键，失败时此前的 TTL 更新可能已生效，不执行回滚
3. 后续满足条件的请求可重试；活跃写入失败可能影响之后的不活跃超时判断

### 影响范围

- 剩余有效期取决于实际成功的写入；续期失败不保证各键仍保持原 TTL。
- 自动和强制续期中，若活跃时间或策略记录 TTL 更新失败，工作线程记录错误并跳过 `EventRenew`。此时凭据 TTL 可能已延长。
- 手动 `RenewTimeout` 同步返回错误，仅在所需步骤完成后发布成功事件；此前已完成的写入同样不回滚。

## 最佳实践

### 生产环境建议

```go
auth, err := dt.NewBuilder().
    Storage(redisStorage).
    Timeout(86400).
    ActiveTimeout(1800).
    AutoRenew(true).
    RenewMaxRefresh(3600).
    RenewInterval(300).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 开发环境建议

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(7200).
    RenewMaxRefresh(3600).
    AutoRenew(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### 安全优先配置

```go
auth, err := dt.NewBuilder().
    Storage(redisStorage).
    Timeout(1800).
    AutoRenew(false).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

## 下一步

- [架构设计](architecture_zh.md)
- [模块化设计](modular_zh.md)
- [DToken API 文档](../api/dtoken_zh.md)

## 验证记录

当前验收步骤及最近一次内存回归见[逻辑正确性与稳定性验收](../guide/integration/validation_zh.md)。[真实工作池用例](../../memory_maintenance_acceptance_test.go)先暂停维护任务，对比校验返回时和任务完成后的存储状态。

续期、活跃维护、池拒绝回退及生命周期隔离的代表性测试结果，统一记录在 [Memory 全模块验收](memory-test-acceptance-20261128_zh.md)和 [engine 逐方法审计](engine-method-audit-20261129_zh.md)。两份记录均为 2026-11-29 的验证结果，不代表穷尽所有并发时序；Redis 联机、race、实际部署负载和迁移仍需单独验收。
