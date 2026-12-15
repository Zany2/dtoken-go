# 并发登录策略

代码片段的导入别名：dt = github.com/Zany2/dtoken-go.

[English](../core/concurrency-login.md) | 中文文档

config 表示 github.com/Zany2/dtoken-go/config。以下配置在构建 Auth 时生效。

## 账号写锁的范围

同一个 `Manager` 按登录 ID 串行处理账号写入。登录、下线、Session 数据修改、权限和角色变更以及后台续期共用这把锁。例如，同一账号同时添加角色和修改 Session 数据时，后取得锁的操作会读取前一次写入后的 Session。不同账号可以并行处理。

等待中的操作也持有锁条目的引用，最后一个使用者退出后引擎会回收条目。引擎在解锁后分发变更事件和提交按 Token 修改权限或角色时预留的维护任务，同步监听器和内联执行的任务可以再次操作同一账号。

锁仅在当前 `Manager` 内生效。即使多个实例连接同一个 Redis，它们也不会共享账号锁。存储提供的单键原子操作不能保证跨实例的整个读改写流程原子执行。

## 概览

DToken-Go 的并发登录由几个配置共同决定：

- `IsConcurrent`
- `IsShare`
- `MaxLoginCount`
- `ConcurrencyScope`
- `OverflowLogoutMode`
- `ReplacedLoginExitMode`

这些配置会影响同一账号是否能多端在线、是否复用 Token、超过最大登录数时如何处理旧 Token，以及非并发登录时是顶掉旧端还是拒绝新端。

## IsConcurrent

`IsConcurrent(true)` 允许同一账号同时存在多个在线终端。

```go
auth, err := dt.NewBuilder().
    IsConcurrent(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`IsConcurrent(false)` 表示同一作用域下不允许并发登录，新登录会按 `ReplacedLoginExitMode` 处理。

## IsShare

`IsShare(true)` 表示在允许并发登录时，重复登录可以复用已有 Token。

当单次登录设置了 `Token`、`Timeout`、`ActiveTimeout`、`Extra` 或 `TerminalExtra` 时，本次登录会创建独立 Token，确保这些选项不会因复用旧 Token 而被忽略。

复用是否发生取决于设备维度：

- 同时提供设备类型和设备 ID 时，复用二者均匹配的 Token
- 只提供其中一个字段时，按该字段筛选；只提供设备 ID 也会生效
- 两个字段均未提供时，可以复用账号已有 Token
- `IsShare(false)` 时，每次登录都生成新 Token

## MaxLoginCount

`MaxLoginCount` 控制同一作用域下允许保留的最大登录数量。

```go
auth, err := dt.NewBuilder().
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(2).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

新登录需要预留一个名额，共享登录复用已有名额。例如上限为 2 且已有两个有效终端时，新增终端需要淘汰一个旧终端，复用其中一个则无需淘汰。如果本次登录调低了上限，共享登录会保留复用的 Token，按从旧到新的顺序淘汰其他超额终端。

只有当前作用域的终端记录数可能导致超限时，引擎才会为限额检查整理失效记录，再按剩余数量决定需要淘汰多少个终端。

## ConcurrencyScope

`ConcurrencyScope` 决定并发控制的作用域。

### 账号级

```go
builder.ConcurrencyScope(config.ConcurrencyScopeAccount)
```

账号下所有设备一起计数。比如 `MaxLoginCount(2)` 时，web、mobile、desktop 总共最多两个终端。

### 设备级

```go
builder.ConcurrencyScope(config.ConcurrencyScopeDevice)
```

按设备类型分别计数。比如 web 最多两个，mobile 也可以再有两个。

## OverflowLogoutMode

当登录数超过 `MaxLoginCount` 时，旧 Token 的处理模式由 `OverflowLogoutMode` 决定：

| 模式 | 行为 |
|------|------|
| `config.LogoutModeLogout` | 删除旧 Token 映射 |
| `config.LogoutModeKickout` | 标记旧 Token 为 kickout |
| `config.LogoutModeReplaced` | 标记旧 Token 为 replaced |

## ReplacedLoginExitMode

当 `IsConcurrent(false)` 时，非并发登录策略由 `ReplacedLoginExitMode` 决定：

| 模式 | 行为 |
|------|------|
| `config.ReplacedLoginExitModeOldDevice` | 新登录成功，旧终端被标记为 replaced |
| `config.ReplacedLoginExitModeNewDevice` | 保留旧终端，拒绝新登录 |

临时封禁设备不会释放其登录名额；该设备解封后原 Token 仍可恢复使用。只有退出或过期等使原登录失效的操作才会释放名额。此规则同样适用于 `MaxLoginCount` 计数。

拒绝新登录时，检查到首个占用名额的终端即返回，不清理 Session 中的失效索引。

## 登录与下线事件

共享登录事件中的设备类型和设备 ID 来自实际复用的终端，即使登录请求省略了其中的字段。

顶替或超限淘汰时，存储确认旧 Token 主记录已更新或删除后，引擎会发布对应的下线事件。如果后续清理失败，本次登录返回错误，保留清理失败的终端索引，不发布新登录成功事件。多个存储键的变更不保证整体回滚。

## 推荐组合

### 常见多端登录

```go
dt.NewBuilder().
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(5).
    ConcurrencyScope(config.ConcurrencyScopeAccount)
```

适合大多数 Web + App 场景。

### 同设备复用 Token

```go
dt.NewBuilder().
    IsConcurrent(true).
    IsShare(true).
    ConcurrencyScope(config.ConcurrencyScopeDevice)
```

适合同一个设备重复登录时避免产生大量 Token。

### 新登录顶掉旧登录

```go
dt.NewBuilder().
    IsConcurrent(false).
    ReplacedLoginExitMode(config.ReplacedLoginExitModeOldDevice)
```

适合只允许单端在线的后台、管理端。

### 保留旧登录，拒绝新登录

```go
dt.NewBuilder().
    IsConcurrent(false).
    ReplacedLoginExitMode(config.ReplacedLoginExitModeNewDevice)
```

适合高安全场景。

## 测试覆盖

`tests/gin_core_flow` 中的 `TestConcurrencyPolicyFlow` 覆盖了：

- 同设备 Token 复用
- 不同设备 ID 生成新 Token
- 账号级最大登录数溢出
- 设备级最大登录数溢出
- logout、kickout、replaced 三种溢出模式
- 非并发登录替换旧端
- 非并发登录拒绝新端

## 相关文档

- [登录认证指南](../core/authentication_zh.md)
- [Session 与终端管理](../core/session-terminal_zh.md)
- [核心流程测试指南](../integration/core-flow-testing_zh.md)
