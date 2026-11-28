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

核心存储 key 使用统一格式，命名空间各部分会独立转义，详见[命名空间规则](../reference/configuration_zh.md)：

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
dtoken:auth:v2:active:{token}                        -> 活跃超时标记
dtoken:auth:v2:disable:{loginID}                     -> 账号封禁信息
dtoken:auth:v2:disable:service:{loginID}:{service}   -> 服务封禁信息
dtoken:auth:v2:disable:device:{loginID}:{device}     -> 设备类型封禁信息
dtoken:auth:v2:oauth2:client:{clientID}              -> OAuth2 客户端
```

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

不会执行全库清空。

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

### 不存在 Key 不算错误

当前实现里：

- `Get()` 取不到 key 时返回 `nil, nil`
- `GetAndDelete()` 取不到 key 时也返回 `nil, nil`
- `Expire()` 如果 key 不存在，则返回 `ErrKeyNotFound`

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
