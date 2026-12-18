# Annotation Style Guide

[中文文档](../integration/annotation_zh.md) | English

## Overview

In the current project, “annotation-style authentication” is implemented as decorator-style middleware wrappers for each web framework, not as native Go annotations.

Each integration package follows the same pattern:

- `RegisterDTokenContextMiddleware(...)`
- `GetHandler(...)`
- `CheckLoginMiddleware(...)`
- `CheckRoleMiddleware(...)`
- `CheckPermissionMiddleware(...)`
- `CheckDisableMiddleware(...)`
- `IgnoreMiddleware(...)`

## Annotation Structure

Using `integrations/gin` as the example, the current `Annotation` struct supports:

| Field | Description |
|------|------|
| `AuthType` | target auth system |
| `ManagerResolver` | Explicit instance resolver; may reuse the request-bound resolver |
| `CheckLogin` | whether login is required |
| `CheckRole` | required roles |
| `CheckPermission` | required permissions |
| `CheckDisable` | whether account, device type, and concrete device restrictions should be checked |
| `Ignore` | skip auth entirely |
| `LogicType` | `OR` or `AND` for multi-role and multi-permission checks |

## Gin Usage

### Register Context Middleware First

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

Here dt names the root package github.com/Zany2/dtoken-go. Annotations reuse the bound request instance. Switching AuthType requires an explicit ManagerResolver, such as WithManagerResolver(dt.GetManager) on registration middleware. Missing bindings or resolvers return ErrManagerNotFound.

Passing an explicit nil annotation pointer to Gin's `GetHandler` returns an invalid-parameter error and aborts the request. Use `IgnoreMiddleware` or `Ignore: true` when authentication should be skipped.

## Basic Examples

### Ignore Authentication

```go
r.GET("/public",
    gindt.IgnoreMiddleware(ctx, nil, nil),
    func(c *gin.Context) {
        c.JSON(200, gin.H{"message": "public"})
    },
)
```

### Check Login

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

### Check Permission

```go
r.GET("/admin/users",
    gindt.CheckPermissionMiddleware(ctx, []string{"admin:user:read"}, nil, nil),
    listUsersHandler,
)
```

### Check Role

```go
r.GET("/admin/dashboard",
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, nil),
    dashboardHandler,
)
```

### Check Disable

```go
r.GET("/comment/send",
    gindt.CheckDisableMiddleware(ctx, nil, nil),
    sendCommentHandler,
)
```

## Multi-Role and Multi-Permission Logic

### OR Logic

The defaults below apply within each list. When both roles and permissions are configured, each list must pass.

| Framework | Annotation | Ordinary role or permission middleware | Group helpers such as `RoleAndPermissionGroup` |
| --- | --- | --- | --- |
| Gin, Fiber, Hertz, GoFrame | OR | AND | OR |
| Echo, Chi | OR | AND | AND |
| Kratos, Beego | AND | AND | No group helpers |

The eight frameworks listed above capture rules when creating static middleware and annotation handlers. Beego uses `RouteAccessHandlerFromAnnotations` to capture the first annotation. The other seven frameworks use `GetHandler`. Later changes to annotations or input slices leave registered rules unchanged. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`.

For go-zero use [`@doc` or native middleware](go-zero.md).

The GoFrame annotation column refers to `Annotation`. For [GoFrame V2 struct routes](goframe.md), each `g.Meta` role or permission tag uses `|` for OR or `&` for AND. Use only one operator within each tag.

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

### AND Logic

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

## Combining Middlewares

```go
r.POST("/super-admin",
    gindt.CheckLoginMiddleware(ctx, nil, nil),
    gindt.CheckRoleMiddleware(ctx, []string{"admin"}, nil, nil),
    gindt.CheckPermissionMiddleware(ctx, []string{"super:*"}, nil, nil),
    superAdminHandler,
)
```

## Route Group Helpers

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

## Custom Failure Handling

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

## Other Frameworks

`gf`, `echo`, `fiber`, `chi`, `hertz`, and `kratos` already follow the same structure, with signatures adjusted for each framework. Beego uses its filter model and exposes the equivalent entry point through `RouteAccessHandlerFromAnnotations` plus `AccessMiddleware`.

The core idea stays the same: register `DTokenContext` first, then attach annotation-style middleware.

## Related Documentation

- [Authentication Guide](../core/authentication.md)
- [Permission Management](../core/permission.md)
- [Framework Integration Guide](../integration/framework-integration.md)
