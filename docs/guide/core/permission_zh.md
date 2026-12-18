# 权限管理

[English](../core/permission.md) | 中文文档

本文 `dt` 表示根包。`Build()` 自动注册；默认体系使用 `dt.XXX()`，其他体系使用 `dt.AuthType("user").XXX()`，业务方法签名与实例一致。见 [Auth API](../../api/auth_zh.md)。

## 概览

权限和角色来自 Session 或 `SetAccessProvider` 注入的业务提供器。配置 Provider 时，其非 nil 结果优先；nil 回退到 Session，空切片表示没有权限或角色。Provider 错误由 Check/Get 方法返回，Has 方法返回 false。

按 Token 授权先校验凭据，再解析 Provider；正常路径只有回退时才读取、解码 Session。HTTP 组合权限与角色检查共享按需加载的 Session，不跨请求缓存。Provider 接管时不要求 Session 存在，详见 [AccessProvider](access-provider_zh.md)。

按账号查询提供认证体系和 loginID；按 Token 查询还包含设备与 Token 信息。旧 CustomPermissionList/CustomRoleList 回调入口已移除，使用 AccessProviderFunc 迁移。

默认权限匹配直接逐段比较，通配比较时不再分配两份拆分切片。原规则保持：单独的 `*` 匹配任意权限；其他模式中，整段 `*` 匹配一个分段（包括空段），分段数量必须一致。模式包含 `/` 时以 `/` 分段，否则以 `:` 分段；`user*` 等部分星号仍按字面量比较。默认角色匹配仍为精确匹配，自定义 Strategy 匹配器的行为和调用顺序保持不变。

## 初始化

<!-- dtoken-compile: complete-example -->
```go
package main

import (
    "context"
    "log"

    dt "github.com/Zany2/dtoken-go"
)

func main() {
    auth, err := dt.NewBuilder().Build()
    if err != nil {
        log.Print(err)
        return
    }
    defer auth.Close()

    ctx := context.Background()
    token, err := auth.LoginID(ctx, "10001")
    if err != nil {
        log.Print(err)
        return
    }
    if err := auth.AddPermissionsByToken(ctx, token, []string{"user:read"}); err != nil {
        log.Print(err)
        return
    }
    if err := auth.CheckPermission(ctx, dt.PermissionOptions{Token: token, Permission: "user:read"}); err != nil {
        log.Print(err)
    }
}
```

## 权限管理

按 Token 添加或删除权限、角色时，即使列表为 `nil`、空列表或仅含空字符串，也会校验凭据有效性。无效、已废弃或活跃超时的 Token 会返回对应错误；可解除的设备封禁需要入口显式检查。有效凭据的空变更不写入 Session、不触发变更事件，也不安排续期或活跃维护任务。

按 Token 增删权限或角色时，正常路径只读取一次 Token 详情和一次 Session。需要写回时，框架会再次读取主记录，核对账号、登录批次（`AccessID`）和撤销状态。如果此时原登录已失效或 Token 已被复用，操作返回 `ErrInvalidToken`，不写回 Session、不发布变更事件，也不为该请求安排维护。复核和写回是两次独立的存储操作。

重复添加已有值或删除不存在的值时，框架跳过写回复核、Session 写入和变更事件。按 Token 提交的非空请求仍按配置参与活跃维护和自动续期。批量删除按原顺序保留未删除项，事件按请求中首次出现的顺序列出实际删除值，每个值只报告一次。

### 添加权限

```go
ctx := context.Background()

token, _ := dt.Login(ctx, dt.LoginOptions{LoginID: "10001"})

_ = dt.AddPermissions(ctx, dt.PermissionOptions{LoginID: "10001", Permissions: []string{
    "user:read",
    "user:write",
    "admin:*",
}})

_ = dt.AddPermissionsByToken(ctx, token, []string{
    "article:publish",
})
```

### 删除权限

```go
ctx := context.Background()

_ = dt.RemovePermissions(ctx, dt.PermissionOptions{LoginID: "10001", Permissions: []string{"user:write"}})
_ = dt.RemovePermissionsByToken(ctx, token, []string{"article:publish"})
```

### 查询权限

```go
ctx := context.Background()

permissions, err := dt.GetPermissions(ctx, "10001")
permissionsByToken, err := dt.GetPermissionsByToken(ctx, token)
```

## 权限校验

### 单个权限

```go
ctx := context.Background()

hasPermission := dt.HasPermission(ctx, "10001", "user:read")
hasPermissionByToken := dt.HasPermissionByToken(ctx, token, "user:read")

err := dt.CheckPermission(ctx, dt.PermissionOptions{LoginID: "10001", Permission: "user:read"})
```

### 多权限 AND

```go
ctx := context.Background()

hasAll := dt.HasPermissionsAnd(ctx, "10001", []string{
    "user:read",
    "user:write",
})

err := dt.CheckPermissionAnd(ctx, "10001", []string{
    "user:read",
    "user:write",
})
```

### 多权限 OR

```go
ctx := context.Background()

hasAny := dt.HasPermissionsOr(ctx, "10001", []string{
    "admin:read",
    "report:read",
})

err := dt.CheckPermissionOr(ctx, "10001", []string{
    "admin:read",
    "report:read",
})
```

## 权限通配符

当前权限匹配支持 `*` 通配符，并按分段匹配：

| 模式 | 说明 | 示例 |
|------|------|------|
| `*` | 匹配全部权限 | 任意权限 |
| `user:*` | 匹配两段式 `user` 权限 | `user:read`、`user:write` |
| `user:*:view` | 匹配三段式权限 | `user:profile:view` |
| `admin/*` | 也支持 `/` 作为分隔符 | `admin/read` |

```go
ctx := context.Background()

_ = dt.AddPermissions(ctx, dt.PermissionOptions{LoginID: "10001", Permissions: []string{
    "admin:*",
    "user:*:view",
}})

dt.HasPermission(ctx, "10001", "admin:read")        // true
dt.HasPermission(ctx, "10001", "admin:delete")      // true
dt.HasPermission(ctx, "10001", "user:profile:view") // true
dt.HasPermission(ctx, "10001", "user:view")         // false
```

## 角色管理

```go
ctx := context.Background()

_ = dt.AddRoles(ctx, dt.RoleOptions{LoginID: "10001", Roles: []string{"admin", "editor"}})
_ = dt.AddRolesByToken(ctx, token, []string{"reviewer"})

_ = dt.RemoveRoles(ctx, dt.RoleOptions{LoginID: "10001", Roles: []string{"editor"}})
_ = dt.RemoveRolesByToken(ctx, token, []string{"reviewer"})

roles, err := dt.GetRoles(ctx, "10001")
rolesByToken, err := dt.GetRolesByToken(ctx, token)

hasRole := dt.HasRole(ctx, "10001", "admin")
hasAnyRole := dt.HasRolesOr(ctx, "10001", []string{"admin", "manager"})
hasAllRoles := dt.HasRolesAnd(ctx, "10001", []string{"admin", "editor"})

err = dt.CheckRole(ctx, dt.RoleOptions{LoginID: "10001", Role: "admin"})
err = dt.CheckRoleOr(ctx, "10001", []string{"admin", "manager"})
err = dt.CheckRoleAnd(ctx, "10001", []string{"admin", "editor"})
```

### 一次获取角色和权限

已知账号 ID 时，可以通过根包、`Auth` 实例或 `Manager` 同时获取两份列表。此方法不校验 Token，查询当前用户时应使用鉴权通过的账号 ID 和对应的认证体系。

```go
roles, permissions, err := dt.GetRolesAndPermissions(ctx, loginID)
```

两份列表分别遵循 `AccessProvider` 的返回约定。返回 `nil` 时从 Session 读取，返回空列表时保留空结果。一次调用最多读取并解码一次 Session，两份列表都由提供器返回时无需读取 Session。任一查询失败时，两份结果都为 `nil`。

## 封禁管理

权限与角色校验不会自动检查服务封禁。要限制发帖等操作，请在业务入口显式检查对应服务。各类封禁的生效范围和解封行为见[封禁体系](disable_zh.md)。

### 账号封禁

```go
ctx := context.Background()

_ = dt.Disable(ctx, dt.DisableOptions{LoginID: "10001", Duration: 2*time.Hour, Reason: "abuse"})

disabled := dt.IsDisable(ctx, "10001")
err := dt.CheckDisable(ctx, "10001")

info, err := dt.GetDisableInfo(ctx, "10001")
ttl, err := dt.GetDisableTTL(ctx, "10001")

_ = dt.Untie(ctx, "10001")
```

`GetDisableTTL` 按整秒返回，剩余不足一秒时可能为 `0`。完整返回值见[封禁体系](disable_zh.md)。

### 服务级封禁

```go
ctx := context.Background()

_ = dt.DisableService(ctx, dt.ServiceDisableOptions{LoginID: "10001", Service: "comment", Duration: 30*time.Minute})
_ = dt.DisableServiceWithReason(ctx, "10001", "comment", 30*time.Minute, "spam")
_ = dt.DisableServiceLevel(ctx, "10001", "comment", 2, 30*time.Minute)
_ = dt.DisableServiceLevelWithReason(ctx, "10001", "comment", 3, 30*time.Minute, "risk")

serviceDisabled := dt.IsDisableService(ctx, "10001", "comment")
levelDisabled := dt.IsDisableServiceLevel(ctx, "10001", "comment", 2)

services := []string{"comment", "post"}
err := dt.CheckDisableService(ctx, "10001", services...)
err = dt.CheckDisableServiceLevel(ctx, "10001", "comment", 2)

serviceInfo, err := dt.GetDisableServiceInfo(ctx, "10001", "comment")
serviceTTL, err := dt.GetDisableServiceTTL(ctx, "10001", "comment")

_ = dt.UntieService(ctx, "10001", "comment")
```

## 自定义权限与角色提供器

下面配置并注册使用自定义提供器的实例。请用它替换前面的初始化，避免重复注册默认体系。PermissionFunc 与 RoleFunc 使用同一个 AccessSubject，不再区分普通和 Ext 回调。

```go
provider := dt.AccessProviderFunc{
    PermissionFunc: func(ctx context.Context, subject dt.AccessSubject) ([]string, error) {
        if subject.Device == "app" {
            return []string{"mobile:read", "mobile:write"}, nil
        }
        return nil, nil
    },
    RoleFunc: func(ctx context.Context, subject dt.AccessSubject) ([]string, error) {
        if subject.LoginID == "10001" {
            return []string{"admin"}, nil
        }
        return []string{}, nil
    },
}
auth, err := dt.NewBuilder().SetAccessProvider(provider).Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

Build 自动注册实例，前文根包调用可直接使用；用于 HTTP 时通过 WithAuth(auth) 注入同一个实例。详见 [AccessProvider](access-provider_zh.md)。

## Gin 路由中使用

```go
ctx := context.Background()

auth, err := dt.NewBuilder().Build()
if err != nil { panic(err) }
defer auth.Close()

authOption1, authErr := gindt.WithAuth(auth)
if authErr != nil {
    return authErr
}
r.Use(gindt.RegisterDTokenContextMiddleware(ctx, authOption1))

r.GET("/users",
    gindt.CheckPermissionMiddleware(ctx, []string{"user:read"}, nil, nil),
    listUsersHandler,
)

r.POST("/admin",
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, nil),
    adminHandler,
)
```

权限与角色校验只在事件系统需要观察时构造校验事件参数。专用监听器、通配监听器、过滤器、统计或非空日志均视为观察需求；关闭事件不会跳过实际权限判断。异步事件仍在提交时保存权限/角色列表快照，调用后修改传入列表不会改变已排队的事件。

## 最佳实践

1. 先登录，再维护角色和权限，避免因为 Session 不存在导致写入失败
2. 业务权限变化频繁时，优先使用自定义回调而不是长期缓存到 Session
3. 对外接口建议使用 `Check*`，内部逻辑判断建议使用 `Has*`
4. 服务级封禁适合评论、发帖、支付等细粒度能力，不必总是封禁整个账号

## 相关文档

- [登录认证](../core/authentication_zh.md)
- [注解鉴权](../integration/annotation_zh.md)
- [AccessProvider](../core/access-provider_zh.md)
- [封禁体系](../core/disable_zh.md)
- [JWT 指南](../security/jwt_zh.md)
