# Redis 存储指南

[English](../integration/redis-storage.md) | 中文文档

## 概览

当前 Redis 存储实现位于：

- `storage/redis`

公开构造方式只有 3 种：

1. `redis.NewStorage(url string)`
2. `redis.NewStorageFromConfig(cfg *redis.Config)`
3. `redis.NewStorageFromClient(client *goredis.Client)`

## 安装

```bash
go get github.com/Zany2/dtoken-go/storage/redis
go get github.com/redis/go-redis/v9
```

## 使用方式

示例中 dt 为根包、redis 为 storage/redis、goredis 为 github.com/redis/go-redis/v9；配置片段中的 time 来自标准库。URL 和配置构造器会执行 PING；注入已有客户端不会自动探测连接。原子读删使用 GETDEL，需要 Redis 6.2+。可选 UpdateStorage 使用 SET XX KEEPTTL 更新已有值并保留有效期，不创建缺失键。显式传入的存储在 Build 失败时仍由调用方关闭；成功后默认由 Auth 关闭。

### 方式一：Redis URL

```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "github.com/Zany2/dtoken-go/storage/redis"
)

func main() {
    storage, err := redis.NewStorage("redis://localhost:6379/0")
    if err != nil {
        panic(err)
    }

    auth, err := dt.NewBuilder().
        Storage(storage).
        Build()
    if err != nil {
        _ = storage.Close()
        panic(err)
    }
    defer auth.Close()
}
```

### 方式二：结构化配置

```go
storage, err := redis.NewStorageFromConfig(&redis.Config{
    Host:         "127.0.0.1",
    Port:         6379,
    Password:     "",
    Database:     0,
    PoolSize:     20,
    DialTimeout:  5 * time.Second,
    ReadTimeout:  3 * time.Second,
    WriteTimeout: 3 * time.Second,
    PoolTimeout:  4 * time.Second,
})
if err != nil {
    panic(err)
}

auth, err := dt.NewBuilder().
    Storage(storage).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

### 方式三：复用现有 go-redis Client

```go
rdb := goredis.NewClient(&goredis.Options{
    Addr:     "127.0.0.1:6379",
    Password: "",
    DB:       0,
})

storage := redis.NewStorageFromClient(rdb)

auth, err := dt.NewBuilder().
    Storage(storage).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

`NewStorageFromClient` 包装传入的客户端，不改变其连接配置。`Storage.Close()` 会关闭该客户端，Manager 默认也会接管注入的存储。若客户端还被其他业务共享，应通过 `ComponentOwnership{Storage: false, Logger: true, Pool: true}` 将存储设为调用方持有，待所有使用者停止后统一关闭，详见[多认证体系](../core/multi-auth_zh.md)。

## Config 字段

当前 `redis.Config` 支持：

| 字段 | 说明 |
|------|------|
| `Host` | 主机 |
| `Port` | 端口 |
| `Password` | 密码 |
| `Database` | 库索引 |
| `PoolSize` | 连接池大小 |
| `DialTimeout` | TCP 建连超时（`time.Duration`） |
| `ReadTimeout` | Redis 读超时（`time.Duration`） |
| `WriteTimeout` | Redis 写超时（`time.Duration`） |
| `PoolTimeout` | 连接池取连接超时（`time.Duration`） |
| `OperationTimeout` | 每次存储操作的上下文超时（`time.Duration`）；在 `NewStorageFromConfig` 中，`<= 0` 使用 3 秒默认值 |

`NewStorage` 同样使用 3 秒的单次操作超时。`NewStorageFromClient` 不启用这一层包装，每次操作的超时由调用方传入的 context 控制。

## 和 DToken 搭配使用

```go
storage, err := redis.NewStorage("redis://localhost:6379/0")
if err != nil {
    panic(err)
}

auth, err := dt.NewBuilder().
    Storage(storage).
    TokenName("dtoken").
    Timeout(2 * 60 * 60).
    RenewMaxRefresh(3600).
    ActiveTimeout(30 * 60).
    AutoRenew(true).
    Build()
if err != nil {
    _ = storage.Close()
    panic(err)
}
defer auth.Close()
```

这时登录态、Session、权限和角色数据使用 Redis。Nonce、OAuth2、Ticket 和 ShortKey 需要显式使用 auth.Storage()、auth.Codec() 及相同命名空间构建服务，才会复用该后端。

## Redis Key 结构

核心存储 key 使用统一格式，命名空间各部分会独立转义，详见[命名空间规则](../reference/configuration_zh.md#命名空间规则)：

```text
编码后的 KeyPrefix + 编码后的 AuthType + v2: + 业务前缀 + 业务标识
```

默认配置下：

```text
KeyPrefix = dtoken:
AuthType  = auth:
```

常见 key 示例：

```text
dtoken:auth:v2:token:{token}                         -> 轻量身份/状态映射
dtoken:auth:v2:token-detail:{accessID}               -> 固定字段详情
dtoken:auth:v2:token-extra:{accessID}                -> Extra
dtoken:auth:v2:session:{loginID}                     -> Session 信息
dtoken:auth:v2:renew:{token}                         -> 续期间隔标记
dtoken:auth:v2:active:{token}                        -> 上次活跃时间与单次登录策略
dtoken:auth:v2:refresh:{refreshToken}                -> 刷新凭据
dtoken:auth:v2:refresh:token:{token}                 -> 访问 Token 到刷新凭据的关联
dtoken:auth:v2:disable:{loginID}                     -> 账号封禁信息
dtoken:auth:v2:disable:service:{loginID}:{service}   -> 服务封禁信息
dtoken:auth:v2:disable:device:{loginID}:{device}     -> 设备类型封禁信息
dtoken:auth:v2:disable:device:id:{loginID}:{device}:{deviceID} -> 具体设备封禁信息
dtoken:auth:v2:oauth2:client:{clientID}              -> OAuth2 客户端
```

这些键按需创建。`token-detail` 和 `token-extra` 使用登录批次 `accessID`，只有 `Extra` 非 nil 时才会创建扩展记录。封禁键中的账号、服务和设备字段会转义反斜杠与冒号。存储格式属于内部实现，升级前请查看[离线迁移](../../design/namespace-copy_zh.md)。

| 键 | 有效期与清理 |
| --- | --- |
| `token`、`token-detail`、`token-extra` | 正常签发和续期使用同一访问凭据时长。踢下线或顶替后主键可保留失效标记，键存在不能证明已登录 |
| `active` | 全局启用不活跃检测或开启动态策略时创建。TTL 跟随访问凭据，空闲窗口由记录中的时间和有效策略判断 |
| `renew` | 仅在 `RenewInterval > 0` 时用于节流。当间隔不短于本次有限有效期时，改用有效期的一半 |
| `session` | 同一账号的终端共享，登录和续期保留更长或永久的 TTL。单个 Token 到期不立即移除终端索引 |
| `refresh`、`refresh:token` | 凭据和反向索引使用刷新有效期。访问凭据自然到期后仍可尝试轮换，访问凭据续期不会延长刷新有效期 |

这些规则描述正常完成的操作。多键写入按顺序执行，不保证事务原子性。详见[自动续期](../../design/auto-renew_zh.md)、[终端整理](../core/session-terminal_zh.md)和[刷新流程](../security/refresh-token_zh.md)。

### 多认证体系

多认证体系通过 `AuthType` 隔离。同一个 Redis DB 中可以同时存在：

```text
dtoken:user-auth:v2:token:{token}
dtoken:user-auth:v2:session:{loginID}

dtoken:admin-auth:v2:token:{token}
dtoken:admin-auth:v2:session:{loginID}
```

同一个 `loginID` 在不同 `AuthType` 下互不影响，Token、Session、权限、角色、封禁和 OAuth2 数据都会按认证体系隔离。

### 测试前缀

`tests/gin_core_flow` 为每个测试实例生成随机前缀，不同测试进程之间也保持隔离：

```text
dt-gcf-<32 位十六进制字符串>:
```

测试清理时只删除当前前缀下的 key，例如：

```text
dt-gcf-<当前实例的 32 位十六进制字符串>:*
```

上述清理范围仅适用于 Gin 流程测试。**`storage/redis` 的存储契约测试会调用 `Clear`，通过 `FLUSHDB` 清空所选数据库。** 只能在允许整库清空的专用测试库运行。参见[分层验收](validation_zh.md)。

## 当前存储能力

当前 Redis 适配器实现了这些基础操作：

- `Set`
- `Get`
- `GetAndDelete`
- `SetIfAbsent`
- `Delete`
- `Exists`
- `Keys`
- `Expire`
- `Update`
- `Persist`
- `TTL`
- `Clear`
- `Ping`
- `Close`
- `GetClient`

## 注意事项

### 不存在 Redis Builder

当前包里**没有** `redis.NewBuilder()` 这一套 API，旧文档里这部分已经过时。

### NewStorageFromClient 只接收 *redis.Client

当前 `NewStorageFromClient` 的签名是：

```go
func NewStorageFromClient(client *goredis.Client) *Storage
```

这意味着：

1. 直接传入标准单机 `*redis.Client` 没问题
2. Redis Cluster / Sentinel 目前没有现成的同名适配入口
3. 如果你要接其他客户端形态，需要自己补一层 `adapter.Storage`

### 缺失键和有效期

| 操作 | 行为 |
| --- | --- |
| `Get`、`GetAndDelete` | 缺失时返回 `nil, nil` |
| `TTL` | 返回 `time.Duration`。键不存在时为 `contract.TTLNotFound`，永久键为 `contract.TTLNoExpire` |
| `Set`、`SetIfAbsent` | 写入时非正有效期表示永久保存 |
| `Expire` | 非正有效期立即删除。键不存在时返回 `ErrKeyNotFound` |
| `Update` | 使用 `SET XX KEEPTTL` 替换已有值并保留过期时间。键不存在时返回 `ErrKeyNotFound` |
| `Persist` | 移除已有键的过期时间。永久键也返回成功，缺失键返回 `ErrKeyNotFound` |

单键原子操作不会把 Token、详情和 Session 的多次写入合并成一个事务。跨实例并发场景需用实际部署的存储单独验证。

## 简单排查

```go
ctx := context.Background()

if err := storage.Ping(ctx); err != nil {
    panic(err)
}

client := storage.GetClient()
_ = client
```

## 最佳实践

1. 开发环境可以先用内存存储，联调或生产再切 Redis
2. 生产环境建议显式配置连接池大小和超时
3. JWT 风格并不会绕开存储层，配 Redis 仍然有意义
4. 用完自定义 client 后记得在应用退出时关闭连接

## 相关文档

- [登录认证](../core/authentication_zh.md)
- [JWT 指南](../security/jwt_zh.md)
- [OAuth2 指南](../security/oauth2_zh.md)
- [核心流程测试指南](../integration/core-flow-testing_zh.md)
