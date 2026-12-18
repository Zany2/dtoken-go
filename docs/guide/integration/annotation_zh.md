# 注解鉴权指南

[English](../integration/annotation.md) | 中文文档

## 概览

当前项目里的“注解式鉴权”本质上是各框架封装出来的装饰器 / 中间件组合，不是 Go 原生注解。

现在每个集成包都提供了统一思路：

- `RegisterDTokenContextMiddleware(...)`
- `GetHandler(...)`
- `CheckLoginMiddleware(...)`
- `CheckRoleMiddleware(...)`
- `CheckPermissionMiddleware(...)`
- `CheckDisableMiddleware(...)`
- `IgnoreMiddleware(...)`

## Annotation 结构

以 `integrations/gin` 为例，当前 `Annotation` 支持这些字段：

| 字段 | 说明 |
|------|------|
| `AuthType` | 指定认证体系 |
| `ManagerResolver` | 显式解析认证实例，可沿用请求中绑定的解析器 |
| `CheckLogin` | 是否校验登录 |
| `CheckRole` | 角色列表 |
| `CheckPermission` | 权限列表 |
| `CheckDisable` | 是否校验账号、设备类型和具体设备封禁 |
| `Ignore` | 是否忽略鉴权 |
| `LogicType` | 多角色 / 多权限逻辑，支持 `OR`、`AND` |

## Gin 中使用

### 初始化上下文中间件

```go
ctx := context.Background()
auth, err := gindt.NewBuilder().Build()
if err != nil { panic(err) }
defer auth.Close()

r := gin.Default()
authOption1, authErr := gindt.WithAuth(auth)
if authErr != nil {
    return authErr
}
r.Use(gindt.RegisterDTokenContextMiddleware(ctx, authOption1))
```

这里 dt 表示根包 github.com/Zany2/dtoken-go。注解复用请求绑定的实例。切换 AuthType 需要显式配置 ManagerResolver，例如注册中间件的 WithManagerResolver(dt.GetManager)；缺少绑定或解析器时返回 ErrManagerNotFound。

Gin 的 `GetHandler` 显式收到空注解指针（`nil`）时会返回参数错误并终止请求；需要跳过检查时使用 `IgnoreMiddleware` 或 `Ignore: true`。

## 基础用法

### 忽略认证

```go
r.GET("/public",
    gindt.IgnoreMiddleware(ctx, nil, nil),
    func(c *gin.Context) {
        c.JSON(200, gin.H{"message": "public"})
    },
)
```

### 检查登录

```go
r.GET("/user/info",
    gindt.CheckLoginMiddleware(ctx, nil, nil),
    func(c *gin.Context) {
        dCtx, _ := gindt.GetDTokenContext(c)
        loginID, _ := dCtx.Auth().GetLoginID(c.Request.Context())
        c.JSON(200, gin.H{"loginId": loginID})
    },
)
```

### 检查权限

```go
r.GET("/admin/users",
    gindt.CheckPermissionMiddleware(ctx, []string{"admin:user:read"}, nil, nil),
    listUsersHandler,
)
```

### 检查角色

```go
r.GET("/admin/dashboard",
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, nil),
    dashboardHandler,
)
```

### 检查封禁

```go
r.GET("/comment/send",
    gindt.CheckDisableMiddleware(ctx, nil, nil),
    sendCommentHandler,
)
```

## 多角色 / 多权限逻辑

### OR 逻辑

下表列出各框架的默认匹配方式。逻辑分别作用于角色列表和权限列表，同时配置两组时必须分别通过。

| 框架 | 注解 | 普通角色或权限中间件 | 路由组（如 `RoleAndPermissionGroup`） |
| --- | --- | --- | --- |
| Gin、Fiber、Hertz、GoFrame | OR | AND | OR |
| Echo、Chi | OR | AND | AND |
| Kratos、Beego | AND | AND | 无路由组助手 |

上表中的八个框架都在创建静态中间件和注解处理器时保存规则快照。Beego 使用 `RouteAccessHandlerFromAnnotations` 保存首个注解，其他七个框架使用 `GetHandler`。后续修改注解、角色或权限切片不会改变已注册的规则。按请求改变规则时，请使用 `AccessMiddleware` 和 `WithRouteAccessHandler`。

go-zero 通过 [`.api` 中的 `@doc` 或原生中间件](go-zero_zh.md) 声明鉴权条件。

GoFrame 的注解列指 `Annotation`。使用 [GoFrame V2 结构体路由](goframe_zh.md) 时，`g.Meta` 的角色和权限标签分别用 `|` 表示 OR、`&` 表示 AND，同一标签内不能混用。

```go
r.GET("/reports",
    gindt.GetHandler(ctx, nil, nil, &gindt.Annotation{
        CheckLogin:      true,
        CheckRole:       []string{"admin", "manager"},
        CheckPermission: []string{"report:read", "report:*"},
        LogicType:       gindt.LogicOr,
    }),
    reportsHandler,
)
```

### AND 逻辑

```go
r.POST("/admin/publish",
    gindt.GetHandler(ctx, nil, nil, &gindt.Annotation{
        CheckLogin:      true,
        CheckRole:       []string{"admin", "editor"},
        CheckPermission: []string{"article:write", "article:publish"},
        LogicType:       gindt.LogicAnd,
    }),
    publishHandler,
)
```

## 组合使用

```go
r.POST("/super-admin",
    gindt.CheckLoginMiddleware(ctx, nil, nil),
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, nil),
    gindt.CheckPermissionMiddleware(ctx, []string{"super:*"}, nil, nil),
    superAdminHandler,
)
```

## 路由组使用

```go
ctx := context.Background()

api := r.Group("/api")

userGroup := gindt.AuthGroup(ctx, api.Group("/user"), nil, nil)
userGroup.GET("/profile", profileHandler)

adminGroup := gindt.RoleGroup(ctx, api.Group("/admin"), []string{"admin"}, nil, nil)
adminGroup.GET("/dashboard", dashboardHandler)

permGroup := gindt.PermissionGroup(ctx, api.Group("/report"), []string{"report:read"}, nil, nil)
permGroup.GET("/list", reportListHandler)
```

## 自定义失败处理

```go
failFunc := func(c *gin.Context, err error) {
    c.JSON(200, gin.H{
        "code": 50001,
        "msg":  err.Error(),
    })
}

r.GET("/admin",
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, failFunc),
    adminHandler,
)
```

## 其他框架

`gf`、`echo`、`fiber`、`chi`、`hertz`、`kratos` 都已经有同风格封装，只是函数签名会贴合各自框架。Beego 使用过滤器模型，通过 `RouteAccessHandlerFromAnnotations` 配合 `AccessMiddleware` 提供等价入口。

核心思路不变：先注册 `DTokenContext`，再挂注解式中间件。

## 相关文档

- [登录认证](../core/authentication_zh.md)
- [权限管理](../core/permission_zh.md)
- [框架集成](../integration/framework-integration_zh.md)
