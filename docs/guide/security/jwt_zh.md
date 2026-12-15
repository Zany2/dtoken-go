# JWT 指南

[English](../security/jwt.md) | 中文文档

本文 dt 表示根包，adapter 表示 contract，dgenerator 表示 generator/dgenerator。Build 自动注册；使用 auth.Login(ctx, dt.LoginOptions{...})、dt.LoginID 或 dt.AuthType(name) 调用。

## 概览

当前项目支持把 Token 生成风格切换为 `JWT`，入口是：

- `dt.NewBuilder().TokenStyle(adapter.TokenStyleJWT).JwtSecretKey(key)`
- `dt.NewBuilder().JwtSecret(key)` 同时设置风格和密钥

## 重要说明

当前版本里的 JWT 只是“Token 字符串格式”改成 JWT，不代表系统完全无状态。

登录后，服务端保存 Token 主记录、详情和 Session，按需写入 Extra、续期间隔和活跃策略记录。普通 `CheckLogin` 依据[服务端登录状态](../core/authentication_zh.md)校验。单独调用 `ValidateJWT` 无法判断服务端是否已注销或踢下线。

所以：

1. `Kickout`、`Replace`、`Logout` 依然可用
2. 权限、角色、封禁、Session 能力依然可用
3. Redis / Memory 这类存储仍然有价值

## JWT Claim

当前生成器里写入的 claim 主要有：

```json
{
  "loginId": "10001",
  "device": "web",
  "deviceId": "chrome-mac",
  "jti": "93a9f2b4-a7ea-4f71-a8f1-679f2c20b249",
  "iat": 1710000000,
  "exp": 1710003600
}
```

其中：

- `loginId`
- `device`
- `deviceId`
- `jti`：每次独立签发的随机标识，避免同一秒内生成相同 Token；旧 Token 不含此字段仍可解析
- `iat`
- `exp`：内置生成器的全局 `Timeout` 为正数时写入

## 基本使用

```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "context"

    "github.com/Zany2/dtoken-go/storage/memory"
    adapter "github.com/Zany2/dtoken-go/contract"
)

func initDToken() {
    _, err := dt.NewBuilder().
        Storage(memory.NewStorage()).
        TokenStyle(adapter.TokenStyleJWT).
        JwtSecretKey("your-very-strong-secret-key").
        Timeout(2 * 60 * 60).
        RenewMaxRefresh(3600).
        Build()
    if err != nil {
        panic(err)
    }
}

func main() {
    initDToken()
    defer dt.CloseAll()

    ctx := context.Background()
    token, _ := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web", DeviceID: "chrome-mac"})
    _ = token
}
```

### 使用快捷方式

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    JwtSecret("your-very-strong-secret-key").
    Timeout(2 * 60 * 60).
    RenewMaxRefresh(3600).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`JwtSecret(...)` 会同时把 `TokenStyle` 切换成 `JWT` 并设置密钥。

## 登录与校验

```go
ctx := context.Background()

token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web"})

isLogin := dt.IsLogin(ctx, token)
loginID, err := dt.GetLoginID(ctx, token)
info, err := dt.GetTokenInfo(ctx, token)
ttl, err := dt.GetTokenTTL(ctx, token)
```

这些 API 和普通 UUID Token 的用法一致。

## 生成器能力

```go
generator := dgenerator.NewGenerator(7200, "your-secret", adapter.TokenStyleJWT)

token, err := generator.Generate("10001", "web", "chrome-mac")
claims, err := generator.ParseJWT(token)
err = generator.ValidateJWT(token)
loginID, device, deviceID, err := generator.GetLoginInfoFromJWT(token)
```

## 配置项

| 配置项 | 说明 |
|------|------|
| `TokenStyle(adapter.TokenStyleJWT)` | 开启 JWT 风格 |
| `JwtSecretKey(key)` | 设置 JWT 密钥 |
| `JwtSecret(key)` | 一步开启 JWT 并设置密钥 |
| `Timeout(seconds)` | 内置生成器计算 `exp` 的依据，也是服务端默认有效期。单次登录的 `LoginOptions.Timeout` 只覆盖服务端有效期 |
| `AutoRenew(true)` | 控制服务端续期逻辑 |

`exp` 在签发时确定。服务端续期不会重写已签名 Token 的 `exp`，因此 `ParseJWT` / `ValidateJWT` 仍按原始声明检查过期时间；需要延长 JWT 声明有效期时，应重新签发 Token。

## 安全建议

### 使用强密钥

`TokenStyleJWT` 开启时，`JwtSecretKey` 必须显式设置，不能是空字符串、纯空白或公开默认值 `dtoken-go`（包括首尾带空白的默认值）。建议使用足够长、足够随机的密钥。有效自定义密钥按原始字节使用，不会自动裁剪空白。

Builder 会在配置校验阶段拒绝这些无效密钥；直接使用 `dgenerator` 签发、解析或校验 JWT 时也会返回参数错误。此前使用默认密钥签发的 Token 将无法通过 JWT 校验，需要配置新密钥并重新登录。

生成器签发和校验只允许 `HS256`，不接受 `HS384`、`HS512` 或其他算法。`GetLoginInfoFromJWT` 允许旧 Token 缺少 `device`、`deviceId`，此时返回空字符串；字段存在时必须是字符串，`null` 或其他类型会返回错误。

### 不要误以为它是纯无状态方案

如果你需要真正完全无状态的认证方案，当前项目并不是这个设计目标。当前 JWT 更适合：

1. 统一 token 表现形式
2. 方便网关或调试工具查看 claim
3. 与现有登录态、Session、权限体系共存

### 配合 HTTPS

JWT 本身只是签名，不是加密，生产环境里仍然应该通过 HTTPS 传输。

## JWT 与普通 Token 对比

| 项目 | JWT 风格 | UUID / Random 风格 |
|------|------|------|
| Token 可读性 | 更高，可解析 claim | 更低 |
| Token 长度 | 更长 | 更短 |
| 服务端存储 | 仍然需要 | 需要 |
| 踢下线 / 顶下线 | 支持 | 支持 |
| 权限 / Session | 支持 | 支持 |

## 相关文档

- [登录认证](../core/authentication_zh.md)
- [Token 风格](../core/token-style_zh.md)
- [Redis 存储](../integration/redis-storage_zh.md)
- [框架集成](../integration/framework-integration_zh.md)
