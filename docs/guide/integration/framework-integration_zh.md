# 框架集成使用指南

**[English](../integration/framework-integration.md)**

## 概览

根包提供实例 API、默认体系函数及 AuthType 选择器。NewBuilder().Build() 自动注册并返回实例；框架通过 WithAuth(auth) 或 WithManager(auth.Manager()) 显式注入。独立服务通过 WithCapabilities 显式接入请求。

框架只提供 HTTP 适配、中间件和请求快捷方法。框架 NewBuilder() 与根包一致，Build() 自动注册并返回 Auth，BuildInstance() 不注册。根包提供注册表调用；Redis、MsgPack 等组件从各自包导入。

实例选择顺序：显式 WithAuth/WithManager；已有请求实例；显式配置的 ManagerResolver。WithAuthType 通过配置的解析器切换认证类型，未配置解析器时只能匹配当前请求的认证类型。请求未绑定实例且未配置解析器时返回 ErrManagerNotFound。未指定覆盖的中间件保留请求实例与能力绑定；切换实例时清空能力绑定。

`BeforeAuthHandler` 用于查看 `AuthHandleRequest` 元数据并控制流程：`req.Next()` 跳过当前 DToken 校验并继续下游处理；`req.Exit()` 在自定义处理后结束当前 DToken 流程。正常返回且未处理或中止请求时，继续按原中间件规则校验。修改该请求的 `AuthType`、`CheckLogin`、`CheckDisable`、`Permissions`、`Roles` 或 `LogicType` 不会改变校验规则。需要动态规则时，使用 `AccessMiddleware` 配合 `WithRouteAccessHandler`，修改其中的 `RouteAccessRequest`。go-zero 有独立的 [RouteRule 与 DynamicAccessMiddleware 接入方式](go-zero_zh.md)。

WithAuth 返回 (AuthOption, error)，Context 返回 (中间件, error)。启动服务前应检查绑定错误；下文初始化片段放在返回 error 的函数中使用。


## 登录校验与封禁检查

`AuthMiddleware` 只检查凭据有效性，不隐式读取账号或设备封禁。需要这些访问限制时，使用 `AccessMiddleware` 显式设置 `CheckDisable`；该选项同时检查账号、设备类型与具体设备，并复用已读取的 Token 身份。GoFrame 和 go-zero 可在路由元数据中直接声明服务封禁检查。

下面的 Gin 示例假定已通过 `RegisterDTokenContextMiddleware` 绑定实例：

```go
protected := r.Group("/protected")
protected.Use(gindt.AccessMiddleware(ctx,
    gindt.WithRouteAccessHandler(func(_ context.Context, _ *gin.Context, req *gindt.RouteAccessRequest) {
        req.CheckDisable = true
    }),
))
```

`AccessMiddleware` 默认要求登录，回调追加封禁规则；其他框架使用各自的回调签名。注解设置 `CheckDisable: true`，直接调用公共检查则设置 `httpauth.Request.CheckDisable`。从隐式封禁行为升级时，请按[迁移说明](../../design/module-migration_zh.md)同步修改路由声明。

## 安装

```bash
go get github.com/Zany2/dtoken-go
go get github.com/Zany2/dtoken-go/integrations/gin
```

其他集成包同理：

```bash
go get github.com/Zany2/dtoken-go/integrations/echo
go get github.com/Zany2/dtoken-go/integrations/fiber
go get github.com/Zany2/dtoken-go/integrations/chi
go get github.com/Zany2/dtoken-go/integrations/gf
go get github.com/Zany2/dtoken-go/integrations/go-zero
go get github.com/Zany2/dtoken-go/integrations/hertz
go get github.com/Zany2/dtoken-go/integrations/kratos
go get github.com/Zany2/dtoken-go/integrations/beego
```

## 最小框架接入示例

以下片段使用已构建的实例，省略服务启动与业务凭据验证。完整示例中的演示账号应在真实应用中替换为经过验证的身份。

框架包提供中间件、请求上下文助手及共享 HTTP 类型，`NewBuilder` 转发根包构建器。实例、默认体系和 AuthType 选择 API 均从根包导入。下面的示例显式绑定实例，完整可运行示例位于 `examples/`。

### go-zero

参见 [go-zero REST 接入](go-zero_zh.md)，支持 `.api` 的 `@doc` 声明、原生 `rest.Middleware` 和 Logic 身份复用。

### GoFrame

使用 `group.Bind(user.NewV1())` 的项目请先看 [GoFrame V2 结构体路由鉴权](goframe_zh.md)。下文演示普通函数路由的显式中间件接入。

```go
ctx := context.Background()
authInstance, err := gfdt.NewBuilder().IsPrintBanner(false).Build()
if err != nil {
    panic(err)
}
defer authInstance.Close()

s := g.Server()
authOption1, authErr := gfdt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
s.Use(gfdt.RegisterDTokenContextMiddleware(ctx, authOption1))
s.Group("/", func(group *ghttp.RouterGroup) {
    group.POST("/login", func(r *ghttp.Request) {
        token, _ := authInstance.LoginID(r.Context(), "1000")
        r.Response.WriteJson(g.Map{"token": token})
    })
    group.Group("/", func(group *ghttp.RouterGroup) {
        group.Middleware(gfdt.AuthMiddleware(ctx))
        group.GET("/me", func(r *ghttp.Request) {
            dCtx, _ := gfdt.GetDTokenContext(r)
            loginID, _ := dCtx.Auth().GetLoginID(r.Context())
            r.Response.WriteJson(g.Map{"loginId": loginID})
        })
    })
})
```

### Gin

Gin 和 Echo 都在创建中间件或注解处理器时保存静态规则。后续修改传入的角色、权限切片或 `Annotation` 不会改变已注册的校验。按请求选择规则时，使用 `AccessMiddleware` 配合 `WithRouteAccessHandler`。其中 `SkipPermission()` 仍校验登录和显式启用的封禁项，`SkipAuth()` 跳过本次中间件的所有检查。

两个适配器的 `GetBody()` 都会缓存当前剩余的请求体，返回独立的字节副本，下游仍可读取原始内容。需要完整正文时，在其他处理器消费请求体前调用。大请求应先限制大小。

Gin 鉴权中间件、注解检查及鉴权钩子使用当前 `c.Request.Context()`，保留请求上下文值、截止时间和取消信号；注册函数的 `ctx` 参数保留以兼容现有调用。

钩子替换 `c.Request` 后，后续鉴权读取替换后的请求上下文。钩子的 `req.Next()` 与 `req.Exit()` 只执行首次决定，后续重复调用或相反选择不会再次推进或中止处理链。

Query 和 Body Token 同样从当前请求读取，不沿用替换前 Gin 缓存中的凭据。Body Token 仅使用表单字段，multipart 解析仍遵循 Gin 的 `MaxMultipartMemory` 配置。

通过 `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))` 注入 Manager 后，未指定 Manager 或 `AuthType` 的鉴权中间件会沿用请求中的实例。`...ByContext` 方法也使用请求中的 Manager，并拒绝已关闭的实例。未绑定请求不会自动查全局；注册表查找须显式配置 ManagerResolver。

鉴权失败时会先中止 Gin 处理链，再执行失败回调，因此失败回调中的 `c.Next()` 不会进入业务处理器。前置鉴权钩子或路由规则钩子调用 `c.Abort()` 后，鉴权流程直接结束。

```go
ctx := context.Background()
authInstance, err := gindt.NewBuilder().IsPrintBanner(false).Build()
if err != nil {
    panic(err)
}
defer authInstance.Close()

r := gin.Default()
authOption1, authErr := gindt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
r.Use(gindt.RegisterDTokenContextMiddleware(ctx, authOption1))
r.POST("/login", func(c *gin.Context) {
    token, _ := authInstance.LoginID(c.Request.Context(), "1000")
    c.JSON(http.StatusOK, gin.H{"token": token})
})

auth := r.Group("/")
auth.Use(gindt.AuthMiddleware(ctx))
auth.GET("/me", func(c *gin.Context) {
    dCtx, _ := gindt.GetDTokenContext(c)
    loginID, _ := dCtx.Auth().GetLoginID(c.Request.Context())
    c.JSON(http.StatusOK, gin.H{"loginId": loginID})
})
```

### Echo

Echo 的静态规则、动态规则和 `GetBody()` 行为与上面的 Gin 一致。`RoleAndPermissionGroup` 在一次引擎调用中校验登录、权限和角色。默认使用 Session 授权时，两组规则共用一次 Session 读取。每组内的所有项都必须满足，权限检查失败会直接返回，跳过角色检查。两组都不满足时，失败回调收到 `ErrPermissionDenied`。

```go
ctx := context.Background()
authInstance, err := echodt.NewBuilder().IsPrintBanner(false).Build()
if err != nil {
    panic(err)
}
defer authInstance.Close()

e := echo4.New()
authOption1, authErr := echodt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
e.Use(echodt.RegisterDTokenContextMiddleware(ctx, authOption1))
e.POST("/login", func(c echo4.Context) error {
    token, _ := authInstance.LoginID(c.Request().Context(), "1000")
    return c.JSON(http.StatusOK, echo4.Map{"token": token})
})

auth := e.Group("")
auth.Use(echodt.AuthMiddleware(ctx))
auth.GET("/me", func(c echo4.Context) error {
    dCtx, _ := echodt.GetDTokenContext(c)
    loginID, _ := dCtx.Auth().GetLoginID(c.Request().Context())
    return c.JSON(http.StatusOK, echo4.Map{"loginId": loginID})
})
```

### Fiber

```go
ctx := context.Background()
authInstance, err := fiberdt.NewBuilder().IsPrintBanner(false).Build()
if err != nil {
    panic(err)
}
defer authInstance.Close()

app := gofiber.New()
authOption1, authErr := fiberdt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
app.Use(fiberdt.RegisterDTokenContextMiddleware(ctx, authOption1))
app.Post("/login", func(c *gofiber.Ctx) error {
    token, _ := authInstance.LoginID(c.UserContext(), "1000")
    return c.JSON(gofiber.Map{"token": token})
})

auth := app.Group("")
auth.Use(fiberdt.AuthMiddleware(ctx))
auth.Get("/me", func(c *gofiber.Ctx) error {
    dCtx, _ := fiberdt.GetDTokenContext(c)
    loginID, _ := dCtx.Auth().GetLoginID(c.UserContext())
    return c.JSON(gofiber.Map{"loginId": loginID})
})
```
## Gin 示例

<!-- dtoken-compile: complete-example -->
```go
package main

import (
    "log"
    "net/http"

    dt "github.com/Zany2/dtoken-go"
    gindt "github.com/Zany2/dtoken-go/integrations/gin"
    "github.com/gin-gonic/gin"
)

func main() {
    auth, err := dt.NewBuilder().TokenName("Authorization").Build()
    if err != nil {
        panic(err)
    }
    defer auth.Close()

    router := gin.Default()
    authMiddleware1, authErr := gindt.Context(auth)
    if authErr != nil {
        log.Print(authErr)
        return
    }
    router.Use(authMiddleware1)
    router.POST("/login", func(c *gin.Context) {
        token, err := auth.LoginID(c.Request.Context(), "user-1001")
        if err != nil {
            c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
            return
        }
        c.JSON(http.StatusOK, gin.H{"token": token})
    })
    users := router.Group("/user")
    users.Use(gindt.RequireLogin())
    users.GET("/me", func(c *gin.Context) {
        loginID, err := gindt.GetLoginIDByContext(c)
        if err != nil {
            c.JSON(http.StatusUnauthorized, gin.H{"error": err.Error()})
            return
        }
        c.JSON(http.StatusOK, gin.H{"loginId": loginID})
    })
    if err := router.Run(":8080"); err != nil {
        panic(err)
    }
}
```

## 常用 API

核心认证通过已构建的 Auth 调用。下例 authInstance 为实例，dt 为根包别名：

```go
token, err := authInstance.LoginID(ctx, "1000")
ok := authInstance.IsLogin(ctx, token)
loginID, err := authInstance.GetLoginID(ctx, token)
err = authInstance.AddPermissions(ctx, dt.PermissionOptions{
    LoginID: "1000", Permissions: []string{"user:read"},
})
hasPermission := authInstance.HasPermission(ctx, "1000", "user:read")
err = authInstance.AddRoles(ctx, dt.RoleOptions{
    LoginID: "1000", Roles: []string{"admin"},
})
hasRole := authInstance.HasRole(ctx, "1000", "admin")
err = authInstance.LogoutByToken(ctx, token)
```

框架集成包提供中间件：

```go
authOption1, authErr := gindt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
r.Use(gindt.RegisterDTokenContextMiddleware(ctx, authOption1))
r.Use(gindt.AuthMiddleware(ctx))
r.Use(gindt.PermissionMiddleware(ctx, []string{"user:read"}))
r.Use(gindt.RoleMiddleware(ctx, []string{"admin"}))
```

## 中间件选项

各框架集成包都提供类似的中间件选项，用来控制认证体系、权限逻辑和失败返回。

### 自定义失败返回

默认失败返回适合快速验证。正式项目通常建议通过 `WithFailFunc` 统一业务错误结构：

```go
failFunc := gindt.WithFailFunc(func(c *gin.Context, err error) {
    c.JSON(http.StatusUnauthorized, gin.H{
        "code":    401,
        "message": err.Error(),
    })
})

r.Use(gindt.AuthMiddleware(ctx, failFunc))
```

权限、角色中间件也可以使用同一个失败处理：

```go
r.GET("/admin",
    gindt.RoleMiddleware(ctx, []string{"admin"}, failFunc),
    adminHandler,
)
```

### 指定认证体系

通过 Build 构建 user/admin 实例后已自动注册，可以显式注入根包解析器。下例 dtoken 是根包导入名；只指定 WithAuthType 不会自动访问注册表：

```go
userGroup := r.Group("/api")
userGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("user")))

adminGroup := r.Group("/admin")
adminGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("admin")))
adminGroup.Use(gindt.PermissionMiddleware(ctx, []string{"admin:read"}, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("admin")))
```

如果应用不使用全局 Manager 注册表，可以通过 `WithManager` 直接注入 Manager。显式注入的 Manager 优先于 `WithAuthType`，并适用于上下文、认证、访问、权限和角色中间件：

```go
userGroup.Use(gindt.RegisterDTokenContextMiddleware(ctx, gindt.WithManager(authInstance.Manager())))
userGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManager(authInstance.Manager())))
```

注解沿用请求实例；指定其他 AuthType 时，须在注册中间件或注解上配置 ManagerResolver。

### 权限和角色逻辑

权限、角色中间件支持不同逻辑类型。常见用法是：

```go
r.GET("/reports",
    gindt.PermissionMiddleware(
        ctx,
        []string{"report:read", "report:export"},
        gindt.WithLogicType(gindt.LogicAnd),
    ),
    reportHandler,
)

r.GET("/console",
    gindt.RoleMiddleware(
        ctx,
        []string{"admin", "operator"},
        gindt.WithLogicType(gindt.LogicOr),
    ),
    consoleHandler,
)
```

`LogicAnd` 表示必须全部满足，`LogicOr` 表示满足任意一个即可。

## Chi 请求处理

未配置 `WithBeforeAuthHandler` 时，`RoleGroup`、`PermissionGroup` 和 `RoleAndPermissionGroup` 将登录与授权合并为一次引擎调用。组合校验先查权限，再查角色，默认授权数据只读一次 Session。两组都不满足时，失败回调收到 `ErrPermissionDenied`。配置前置钩子后，仍按登录、角色、权限的顺序分别执行已配置的阶段，`req.Next()` 只跳过当前阶段。

`PermissionPathMiddleware` 在每次请求中将当前 `r.URL.Path` 追加到固定权限列表。前置钩子重写路径后，校验使用重写后的路径。路径缺失或仅含空白时，即使已配置其他权限也返回 `ErrInvalidParam`。`GetBody()` 返回剩余正文的独立副本，保留下游读取和关闭原始请求体的能力。

通过 `RegisterDTokenContextMiddleware(WithManager(mgr))` 注册后，Chi 鉴权中间件未显式指定 Manager 或认证类型时，会继承请求中的 Manager。`WithManager` 优先级最高；显式 `WithAuthType` 通过已配置的 ManagerResolver 选择实例，未配置解析器时只能匹配当前请求实例。鉴权中间件和注解处理器会将上下文绑定到当前请求和响应写入器，包括上游中间件做出的修改。替换请求或包装响应写入器的中间件应放在业务处理器使用的 DToken 中间件之前。

`GetPostForm` 只读取请求体字段，因此关闭 `IsReadQuery` 后，即使启用了 `IsReadBody`，也不会接受仅在查询参数中的 Token。`GetClientIP` 读取 `RemoteAddr`，不会直接信任 `X-Real-IP` 或 `X-Forwarded-For`。代理部署应在 DToken 之前使用中间件验证可信代理地址，并规范化 `RemoteAddr`。

在 Chi 鉴权钩子中，`req.Next()` 最多执行一次后续处理，`req.Exit()` 在自定义处理后终止流程。对已注册的请求适配器调用 `Abort()` 同样会终止 DToken 处理链。显式传入空注解会返回参数错误响应。

## Echo 请求处理

Echo 鉴权中间件、注解处理器和钩子使用 `c.Request().Context()` 获取请求值、截止时间与取消信号。注册处理器时的 `ctx` 参数保留以兼容现有 API。通过 `WithManager(mgr)` 注册后，未显式指定 Manager 或认证类型的鉴权会继承请求 Manager。`WithManager` 优先于 `WithAuthType`，显式认证类型通过已配置的 ManagerResolver 选择实例，未配置解析器时只能匹配当前请求实例。上下文门面操作（包括续期）使用请求中的 Manager。

Token 提取在 `SetRequest` 后读取当前请求 URL，表单字段只从请求体读取。关闭 `IsReadQuery` 后，即使启用了请求体读取，也不会接受仅来自查询参数的 Token。钩子中的 `req.Next()` 最多调用一次后续处理并保留其返回错误；`req.Exit()` 或对已注册请求适配器调用 `Abort()` 会停止 DToken 处理。显式空注解会触发参数错误处理。

客户端 IP 遵循 Echo 的 `IPExtractor`。直接接收客户端连接时，配置 `e.IPExtractor = echo.ExtractIPDirect()`；通过代理部署时，配置带有适当信任规则的代理提取器。Echo 未配置时的旧策略会信任转发头，因此用客户端 IP 做安全判断前应显式配置该策略。

## Fiber 请求处理

Fiber 路由组沿用注解规则，默认每组内满足一项即可。普通角色和权限中间件默认要求组内全部满足。静态规则在注册时保存，按请求切换规则请使用 `AccessMiddleware` 配合 `WithRouteAccessHandler`。

请求适配器返回的请求头集合、路径、URL 和 User-Agent 均独立于 Fiber 的复用缓冲区。请求结束后不要继续使用 `*fiber.Ctx` 或其适配器。

Fiber 鉴权、注解、钩子和上下文门面使用 `c.UserContext()`。需要传递请求值、截止时间和取消信号时，在上游中间件通过 `c.SetUserContext(ctx)` 设置标准上下文；未设置时 Fiber 返回 `context.Background()`，客户端断开连接不会自动取消该上下文。注册时的 `ctx` 参数保留以兼容现有 API。`Locals` 仍可通过请求适配器访问，不会自动合并到 `UserContext`。

鉴权默认继承已注册的请求 Manager，显式 `WithManager` 或 `WithAuthType` 可以覆盖选择，其中 `WithManager` 优先。上下文门面的续期也使用该请求 Manager。请求头、查询参数、Cookie 和表单中的 Token 值会被复制，避免异步维护任务持有 Fiber 可复用的请求缓冲区。请求体 Token 提取不包含查询参数，multipart 表单同样遵循这一规则。`GetBody` 返回原始请求体的副本，不自动解压，也不会将解压错误文本当作正文返回。

前置钩子使用 `req.Next()` 放行一次并保留下游错误，或使用 `req.Exit()` 在自定义处理后终止。对已注册请求适配器调用 `Abort()`，DToken 入口和钩子会遵循该状态。Fiber 没有中止整条处理链的原生机制，因此失败回调只应输出响应，不应调用 `c.Next()`。显式空注解进入参数错误处理流程。客户端 IP 和代理协议识别继续遵循 Fiber 配置的代理信任策略。

## GoFrame 请求处理

GoFrame 鉴权中间件、注解处理器及钩子使用当前 `r.Context()`，保留请求上下文值、截止时间和取消信号；注册时的 `ctx` 参数保留以兼容现有调用。通过 `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))` 注入实例后，未显式指定 Manager 或认证类型的检查会继承请求 Manager。上下文门面（包括续期）使用请求 Manager，并拒绝缓存中的空实例或已关闭实例。未绑定请求不会自动查全局；注册表查找须显式配置 ManagerResolver。

鉴权失败时，在执行失败回调前通过 `ExitAll()` 标记整条 GoFrame 处理链已退出，因此回调中的 `r.Middleware.Next()` 无法继续执行受保护处理器。默认失败响应使用 JSON 和对应的 HTTP 状态码。钩子的 `req.Next()` 最多放行一次，`req.Exit()` 退出处理链。调用已注册适配器的 `Abort()` 会停止 DToken 处理，但不会立即退出当前 Go 函数；写完响应后应返回，不要再调用原生 `r.Middleware.Next()`。显式传入空注解会返回参数错误。

GoFrame 在执行中间件前已匹配处理器。`PermissionPathMiddleware` 使用进入中间件时的路径，前置钩子修改 URL 不会改变本次路径权限要求。路径缺失或仅含空白时返回 `ErrInvalidParam`。静态中间件和 `GetHandler` 在创建时复制规则，按请求设置规则请用 `AccessMiddleware` 配合 `WithRouteAccessHandler`。

响应头写入 `r.Response`，设置状态码不会向响应体追加状态文本。`GetBody()` 返回 GoFrame 缓存正文的独立副本，支持重复读取，并将框架的请求体读取异常转换为错误返回。Body Token 读取保留 GoFrame `GetForm` 的语义，包括其支持的 JSON/XML 请求体，不会回退到查询参数。GoFrame 的 `GetClientIp()` 不验证代理地址就信任转发头，因此适配器的 `GetClientIP()` 改为使用连接的 `RemoteAddr`。部署在代理后方时，应在 DToken 之前通过上游中间件验证可信代理地址并规范化 `RemoteAddr`。

## Hertz 请求处理

Hertz 注解及路由组默认在每个列表内按 OR 匹配，普通角色和权限中间件默认按 AND 匹配。创建时会保存固定规则的副本。需要逐请求指定规则时，使用 `AccessMiddleware` 和 `WithRouteAccessHandler`。`GetBody()` 返回独立的正文字节副本，修改返回值不会影响下游读取。

Hertz 鉴权、注解及钩子使用当前处理器收到的标准 `context.Context`，保留上下文值、截止时间和取消信号；注册时的 `ctx` 参数保留以兼容现有调用。DToken 中间件和注解还会为下游 `...ByContext` 门面绑定该标准上下文，嵌套调用返回后恢复外层绑定。应将 DToken 中间件放在派生标准上下文的中间件之后；如果后续处理器又派生新上下文且没有再进入 DToken 中间件或注解，请显式传给 `dCtx.Auth()` 等上下文门面分组。没有 DToken 绑定时，`...ByContext` 保留 `context.Background()` 兜底行为。Hertz 的请求键值不会自动合并到标准上下文，该绑定也不会自行产生客户端断开连接的取消信号。

通过 `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))` 注入实例后，未显式选择实例的鉴权会继承请求 Manager。上下文门面拒绝缓存中的空 Manager 或已关闭 Manager。鉴权失败时先 `Abort()` 再执行失败回调，回调中的 `Next()` 无法进入受保护处理器。钩子的 `req.Next()` 最多放行一次，原生或适配器 `Abort()` 都会停止 DToken 检查。显式空注解返回参数错误。未绑定请求不会自动查全局；注册表查找须显式配置 ManagerResolver。

Cookie 读取会解码 Hertz 写入时的转义，使包含 `+`、`/`、`%` 的自定义 Token 能正确往返。Body Token 只读取表单字段（含 multipart），不会回退到 Query。`IsTLS()` 依据实际连接是否实现 Hertz TLS 接口判断，URL 协议名或转发头不能证明连接已经加密。

客户端 IP 沿用 Hertz 配置的 `ClientIP` 函数。其默认配置会信任所有代理地址；直接接入时可使用 `h.SetClientIPFunc(app.ClientIPWithOption(app.ClientIPOptions{}))`，通过代理接入时应显式配置 `TrustedCIDRs` 和 `RemoteIPHeaders`。

## Kratos 请求处理

Kratos HTTP 与一元 gRPC 鉴权中间件、注解、钩子和上下文门面使用当前处理器的 `context.Context`，保留值、截止时间及取消信号。通过 `RegisterDTokenContextMiddleware(WithManager(mgr))` 注册后，未显式选择实例的检查继承请求 Manager。上下文门面拒绝缓存中的空 Manager 或已关闭 Manager，续期也使用所选实例。切换 Manager 时保留请求适配器中的值及中止状态。未绑定请求不会自动查全局；注册表查找须显式配置 ManagerResolver。

钩子的 `req.Next()` 最多调用一次下游处理器，并保留其返回值和错误；`req.Exit()` 在自定义处理后退出。DToken 入口及钩子遵守已注册适配器的 `Abort()` 状态。失败分发会先将适配器标为中止，再调用 `FailFunc`；回调返回的错误交给 Kratos，返回 nil 表示回调已自行处理响应，两种情况都不会执行受保护处理器。默认失败保留原始错误链，并转换为 Kratos 的 HTTP/gRPC 状态错误。显式空注解返回参数错误；未传注解仍直接放行。注解和普通中间件默认按 AND 匹配，创建时保存规则快照。按请求选择规则请使用 `AccessMiddleware` 和 `WithRouteAccessHandler`。

`PermissionPathMiddleware` 将 HTTP 路径或 RPC 操作名加入权限列表，使用前置钩子执行后的值。缺失或仅含空白时，即使还有固定权限也返回 `ErrInvalidParam`。仅需校验固定权限时使用 `PermissionMiddleware`。

HTTP 请求和 Cookie 操作支持 Kratos 的公开传输接口，包括传输包装器。若上游通过派生上下文替换传输对象，请将新上下文传给后续鉴权和辅助方法。原生适配器使用当前传输的凭据和响应写入器，保留请求值与中止状态。`GetBody()` 返回剩余 HTTP 正文的独立副本，并保留下游读取与关闭能力。Body Token 支持 URL 编码和 multipart 表单字段，不回退到 Query。Cookie 写入保持标准 `net/http` 的值及 SameSite 行为。Cookie 和原始 HTTP 响应写入仅适用于 HTTP；gRPC 使用请求及响应元数据，路径权限检查采用 RPC 的操作名。

HTTP 客户端 IP 使用 `RemoteAddr`，gRPC 使用连接对端地址，不自动信任转发头。HTTP 代理部署应在上游校验可信代理并规范化 `RemoteAddr`。TLS 判断依据 HTTP 请求的 TLS 状态或 gRPC 对端 TLS 凭据，不依据转发头或 URL 协议名。

流式 RPC 需要单独接入鉴权：Kratos v2.9.1 中，仅通过 `grpc.Middleware` 注册这些处理器不会在建立流时执行鉴权。`grpc.StreamMiddleware` 作用于逐条消息的发送和接收；若要求在进入流式服务处理器前鉴权，应使用流拦截器。

## Beego 请求处理

Beego 鉴权过滤器及钩子使用当前 `c.Request.Context()`，保留请求值、截止时间和取消信号；注册时的 `ctx` 参数保留以兼容现有 API。通过 `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))` 注册后，未显式指定 Manager 或认证类型的过滤器继承请求 Manager。上下文门面拒绝缓存中的空 Manager 或已关闭 Manager，续期使用请求 Manager。未绑定请求不会自动查全局；注册表查找须显式配置 ManagerResolver。

鉴权失败会先标记 `ResponseWriter.Started`，再调用 `FailFunc`。即使回调不输出响应，原生过滤器链也会停止；回调仍可写入自己的状态码和响应体。适配器 `Abort()` 和钩子 `req.Exit()` 使用相同的原生状态，上游钩子已输出响应时，DToken 过滤器也会停止。Beego 过滤器没有嵌套的 `Next` 调用：`req.Next()` 仅跳过当前 DToken 检查，后续过滤器仍由 Beego 分发。`Next()` 和 `Exit()` 只遵循第一次选择。

鉴权过滤器应注册在受保护处理器之前，并保留 Beego 默认的 `WithReturnOnOutput(true)`。`RegisterAuthFilter`、`RegisterAccessFilter`、`RegisterPermissionFilter` 和 `RegisterRoleFilter` 均在 `BeforeRouter` 显式设置此选项。设为 false 可能使 Beego 在拒绝请求后仍继续进入控制器。静态资源可能在 `BeforeRouter` 之前已被响应，需要保护时应配置适当的 `BeforeStatic` 过滤器。

静态过滤器在创建时复制角色和权限列表，`RouteAccessHandlerFromAnnotations` 在创建时保存首个注解的快照。`BeforeAuthHandler` 收到的是规则副本。按请求决定角色和权限时，建议用一个 `AccessMiddleware` 配合 `WithRouteAccessHandler`，让登录、权限和角色校验复用一次身份解析和同一份 Session。

`PermissionPathMiddleware` 将前置钩子执行后的 `c.Request.URL.Path` 加入权限列表，路径缺失或仅含空白时返回 `ErrInvalidParam`。请在鉴权前完成路径重写，避免后续过滤器再改变目标路由。

Query Token 仅读取 URL 查询参数，Body Token 仅读取 URL 编码或 multipart 表单字段，两者不相互回退，也不使用路由参数。客户端 IP 来自 `RemoteAddr`；代理部署应在上游校验可信代理并规范化 `RemoteAddr`。TLS 判断使用 HTTP 请求的真实 TLS 状态。`SetStatusCode` 后调用适配器 `Write` 会提交 Beego 暂存的状态码。`GetBody` 优先返回非空 `Input.RequestBody` 的副本。没有缓存时读取并恢复当前请求体，保留原始 `Close`。修改返回的字节不会影响后续读取。Beego 可能已按 `CopyRequestBody` 配置处理正文。

`RouteAccessHandlerFromAnnotations(nil)` 通过配置的 `FailFunc` 返回参数错误。未传注解时保留 `AccessMiddleware` 的登录检查；空注解或 `Ignore: true` 跳过鉴权，保持 Beego 原有注解策略。

## 推荐别名

| 框架 | 导入路径 | 推荐别名 |
| --- | --- | --- |
| Gin | `github.com/Zany2/dtoken-go/integrations/gin` | `gindt` |
| Echo | `github.com/Zany2/dtoken-go/integrations/echo` | `echodt` |
| Fiber | `github.com/Zany2/dtoken-go/integrations/fiber` | `fiberdt` |
| Chi | `github.com/Zany2/dtoken-go/integrations/chi` | `chidt` |
| GoFrame | `github.com/Zany2/dtoken-go/integrations/gf` | `gfdt` |
| go-zero | `github.com/Zany2/dtoken-go/integrations/go-zero` | `gozerodt` |
| Hertz | `github.com/Zany2/dtoken-go/integrations/hertz` | `hertzdt` |
| Kratos | `github.com/Zany2/dtoken-go/integrations/kratos` | `kratosdt` |
| Beego | `github.com/Zany2/dtoken-go/integrations/beego` | `beegodt` |

## 框架无关的应用与扩展

与框架无关的应用和共享库使用根包 `dtoken`，通过公开的 `Manager`、`ManagerOption`、`Strategy` 扩展，实现 `contract` 中的接口，并从各自组件包导入实现。`internal/builder`、`internal/engine` 属于私有实现，不作为外部导入入口。需要框架请求处理时再导入对应集成包。

## 相关文档

- [DToken API](../../api/dtoken_zh.md)
- [登录认证](../core/authentication_zh.md)
- [注解使用](../integration/annotation_zh.md)
- [多认证体系](../core/multi-auth_zh.md)
- [AccessProvider](../core/access-provider_zh.md)

默认响应保留业务错误码，使用标准消息。存储、序列化和未知故障返回 `internal server error`，`message` 和 `data` 均不包含包装的底层详情。自定义失败回调仍接收原始错误，便于服务端记录日志。自定义 `DTokenError.Message` 视为公开消息，但 `CodeServerError` 和 `CodeStorageError` 除外。
