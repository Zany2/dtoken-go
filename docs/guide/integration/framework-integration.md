# Framework Integration Usage Guide

**[中文文档](../integration/framework-integration_zh.md)**

## Overview

The root exposes instance APIs, default namespace functions, and AuthType selectors. NewBuilder().Build() automatically registers and returns Auth. Bind HTTP explicitly with WithAuth(auth) or WithManager(auth.Manager()). Bind independent request services with WithCapabilities.

Frameworks provide HTTP adapters, middleware, and request helpers. Their NewBuilder() returns the root Builder and Build() automatically registers and returns Auth; BuildInstance() does not register. Use root default functions or AuthType selectors. Import Redis, MsgPack, and other components from their own packages.

Selection order: explicit WithAuth/WithManager, the bound request instance, then an explicitly configured ManagerResolver. WithAuthType selects a namespace through that resolver; without one, it must match the bound instance. A request without either a binding or a resolver returns ErrManagerNotFound. Checks without an override preserve instance and capability bindings; switching instances clears capability bindings.

`BeforeAuthHandler` observes the `AuthHandleRequest` metadata and controls flow: `req.Next()` skips the current DToken checks and continues downstream; `req.Exit()` ends the current DToken flow after custom handling. Returning without handling or aborting the request continues the original middleware checks. Changing `AuthType`, `CheckLogin`, `CheckDisable`, `Permissions`, `Roles`, or `LogicType` on this request does not change those rules. For dynamic rules, use `AccessMiddleware` with `WithRouteAccessHandler` and modify its `RouteAccessRequest`. For go-zero, use [RouteRule and DynamicAccessMiddleware](go-zero.md) instead of the hooks described here.

## Login validation and restriction checks

`AuthMiddleware` validates credentials without implicit account or device restriction reads. To enforce these restrictions, use `AccessMiddleware` and explicitly set `CheckDisable`. This checks the account, device type, and concrete device while reusing the token identity already read. Service restrictions can be declared in GoFrame and go-zero route metadata.

This Gin example assumes an instance is already bound through `RegisterDTokenContextMiddleware`:

```go
protected := r.Group("/protected")
protected.Use(gindt.AccessMiddleware(ctx,
    gindt.WithRouteAccessHandler(func(_ context.Context, _ *gin.Context, req *gindt.RouteAccessRequest) {
        req.CheckDisable = true
    }),
))
```

`AccessMiddleware` requires login by default; the callback adds restrictions. Other frameworks use their own callback signatures. Annotations set `CheckDisable: true`; direct shared checks set `httpauth.Request.CheckDisable`. When upgrading from implicit bans, update route declarations according to the [migration guide](../../design/module-migration.md).

## Installation

```bash
go get github.com/Zany2/dtoken-go
go get github.com/Zany2/dtoken-go/integrations/gin
```

Other supported integration packages follow the same pattern:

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

WithAuth returns (AuthOption, error); Context returns (middleware, error). Check binding errors before starting the server. The setup fragments below belong in functions returning error.

## Minimal Framework Examples

The following examples bind an Auth instance explicitly. Full runnable examples live under examples/.

### go-zero

See [go-zero REST integration](go-zero.md) for `.api` declarations, native `rest.Middleware` and identity access in Logic.

### GoFrame

For `group.Bind(user.NewV1())`, see [GoFrame V2 controller authorization](goframe.md). The following example uses explicit middleware for plain handlers.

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

Gin and Echo capture static rules when creating middleware or annotation handlers. Later edits to the supplied role and permission slices or the `Annotation` leave registered checks unchanged. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`. Calling `SkipPermission()` retains login and explicitly enabled disable checks. Calling `SkipAuth()` skips all checks in that middleware.

Both adapters buffer the remaining request body on `GetBody()` and return an independent byte slice. Downstream handlers can still read the original content. Call it before any other handler consumes the body if you need the full payload. Apply a size limit first for large requests.

Gin authentication middleware, annotation checks, and authentication hooks use the current `c.Request.Context()`, preserving request values, deadlines, and cancellation. The registration functions retain their `ctx` parameter for source compatibility.

If a hook replaces `c.Request`, subsequent authentication checks use the replacement request context. Hook calls to `req.Next()` and `req.Exit()` honor the first decision; repeated calls or a later opposite choice do not advance or abort the chain again.

Query and body token lookup also reads the current request instead of credentials cached by Gin before replacement. Body tokens come only from form fields, and multipart parsing continues to honor Gin's `MaxMultipartMemory` setting.

After `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))` injects a manager, authentication middleware without an explicit manager or `AuthType` reuses that request instance. The `...ByContext` helpers also use the request manager and reject closed instances. Registry lookup requires an explicit ManagerResolver; unbound requests never select a global instance implicitly.

Authentication failures abort the Gin handler chain before invoking the failure callback, so calling `c.Next()` from that callback cannot run business handlers. If a before-auth or route-access hook calls `c.Abort()`, authentication processing stops immediately.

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

Echo follows the Gin rules above for static checks, dynamic rules, and `GetBody()`. Its `RoleAndPermissionGroup` checks login, permissions, and roles in one engine call. With the default Session-backed grants, both lists share one Session read. All items in each list must match. A permission failure skips the role check, so the failure callback receives `ErrPermissionDenied` when both lists would fail.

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
## Gin Example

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

## Common API Surface

Call core authentication through a built Auth. Below, authInstance is the instance and dt aliases the root package:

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

Integration packages expose framework middleware:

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

## Middleware Options

Each framework integration package provides similar middleware options for auth system selection, access logic, and failure responses.

### Custom Failure Response

The default failure response is useful for quick validation. Production projects usually define a unified business error shape with `WithFailFunc`:

```go
failFunc := gindt.WithFailFunc(func(c *gin.Context, err error) {
    c.JSON(http.StatusUnauthorized, gin.H{
        "code":    401,
        "message": err.Error(),
    })
})

r.Use(gindt.AuthMiddleware(ctx, failFunc))
```

Permission and role middleware can use the same failure handler:

```go
r.GET("/admin",
    gindt.RoleMiddleware(ctx, []string{"admin"}, failFunc),
    adminHandler,
)
```

### Select Auth System

After Build automatically registers user/admin instances, explicitly inject the root resolver. Here dtoken imports github.com/Zany2/dtoken-go; WithAuthType alone does not enable registry lookup:

```go
userGroup := r.Group("/api")
userGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("user")))

adminGroup := r.Group("/admin")
adminGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("admin")))
adminGroup.Use(gindt.PermissionMiddleware(ctx, []string{"admin:read"}, gindt.WithManagerResolver(dtoken.GetManager), gindt.WithAuthType("admin")))
```

For applications that do not use a registry, inject the Manager from a root-built Auth with `WithManager`. The explicit manager takes precedence over `WithAuthType` and works with context, auth, access, permission, and role middleware:

```go
userGroup.Use(gindt.RegisterDTokenContextMiddleware(ctx, gindt.WithManager(authInstance.Manager())))
userGroup.Use(gindt.AuthMiddleware(ctx, gindt.WithManager(authInstance.Manager())))
```

Annotation handlers with an empty `AuthType` reuse the manager already stored in the request context. An explicit annotation AuthType uses the configured ManagerResolver; no registry is enabled implicitly.

### Permission And Role Logic

Permission and role middleware support different logic modes:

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

`LogicAnd` requires every item, while `LogicOr` requires any item.

## Chi Request Handling

Without `WithBeforeAuthHandler`, `RoleGroup`, `PermissionGroup`, and `RoleAndPermissionGroup` combine login and authorization in one engine call. Combined checks evaluate permissions before roles and share one Session read with default grants. If both lists fail, the failure callback receives `ErrPermissionDenied`. With a before-auth hook, configured stages still run separately in login, role, then permission order. Calling `req.Next()` skips only the current stage.

`PermissionPathMiddleware` appends the current `r.URL.Path` to the fixed permission list for each request. A path rewritten by the before-auth hook is checked using its new value. A missing or whitespace-only path returns `ErrInvalidParam` even when other permissions are configured. `GetBody()` returns an independent copy of the remaining payload and preserves downstream reads and the original close operation.

After `RegisterDTokenContextMiddleware(WithManager(mgr))`, Chi authentication middleware without an explicit manager or auth type inherits that request manager. `WithManager` takes precedence; an explicit `WithAuthType` selects a manager through the explicitly configured ManagerResolver. Authentication middleware and annotation handlers bind their context to the current request and response writer, including changes made by earlier middleware. Install middleware that replaces requests or wraps response writers before the DToken middleware used by your handlers.

`GetPostForm` reads body fields only, so disabling `IsReadQuery` also excludes query-only tokens when `IsReadBody` is enabled. `GetClientIP` reads `RemoteAddr` and does not trust `X-Real-IP` or `X-Forwarded-For` directly. Behind a proxy, use middleware that validates trusted proxy addresses and normalizes `RemoteAddr` before DToken runs.

In Chi authentication hooks, `req.Next()` continues downstream at most once, and `req.Exit()` stops processing after custom handling. Calling `Abort()` on the registered request adapter also stops the DToken chain. An explicitly nil annotation returns a bad-request response.

## Echo Request Handling

Echo authentication middleware, annotation handlers, and hooks use `c.Request().Context()` for request values, deadlines, and cancellation. The `ctx` argument accepted when registering handlers remains for API compatibility. After registration with `WithManager(mgr)`, authentication without an explicit manager or auth type inherits the request manager. `WithManager` takes precedence over `WithAuthType`, and an explicit auth type selects a manager through the explicitly configured ManagerResolver. Context facade operations, including renewal, use the request manager.

Token extraction reads the current request URL after `SetRequest` and reads form fields only from the body. Disabling `IsReadQuery` excludes query-only tokens even when body reading is enabled. In hooks, `req.Next()` invokes downstream at most once and preserves its returned error; `req.Exit()` or `Abort()` on the registered request adapter stops DToken processing. An explicitly nil annotation produces an invalid-parameter failure.

Client IP extraction follows Echo's `IPExtractor`. Configure `e.IPExtractor = echo.ExtractIPDirect()` for direct connections, or configure a proxy extractor with the appropriate trust rules. Echo's unset legacy policy trusts forwarding headers, so configure it explicitly when client IP is used for security decisions.

## Fiber Request Handling

Fiber group helpers use the annotation default of any match within each list. Ordinary role and permission middleware require all items by default. Static rules are captured at registration. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`.

The adapter returns headers, path, URL, and User-Agent independently of Fiber's pooled buffers. Do not retain the `*fiber.Ctx` or its adapter after the request ends.

Fiber authentication, annotations, hooks, and context facades use `c.UserContext()`. Set a standard context with `c.SetUserContext(ctx)` in upstream middleware to propagate request values, deadlines, and cancellation. Without one, Fiber supplies `context.Background()`; client disconnects do not automatically cancel it. The registration-time `ctx` parameter remains for API compatibility. `Locals` remains accessible through the request adapter and is not merged into `UserContext`.

Authentication inherits the registered request manager unless `WithManager` or `WithAuthType` explicitly selects another one through a configured resolver; `WithManager` has precedence. Renewal through the context facade uses that same request manager. Header, query, cookie, and form token values are copied so asynchronous maintenance does not retain Fiber's reusable request buffers. Body token extraction excludes query parameters, including for multipart forms. `GetBody` returns a copy of the raw body without automatic decompression or replacement with decoding error text.

Use `req.Next()` in a before-auth hook to continue once and preserve downstream errors, or `req.Exit()` to stop after custom handling. `Abort()` on the registered request adapter is honored by DToken entry points and hooks. Fiber has no native chain-wide abort primitive: failure callbacks must only write the response and must not call `c.Next()`. An explicitly nil annotation invokes the invalid-parameter failure path. Client IP and proxy scheme handling continue to follow Fiber's configured proxy trust policy.

## GoFrame Request Handling

GoFrame authentication middleware, annotation handlers, and hooks use the current `r.Context()`, preserving request values, deadlines, and cancellation. The registration-time `ctx` parameter remains for API compatibility. After `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))`, checks without an explicit manager or auth type inherit the request manager. Context facades, including renewal, use the request manager and reject nil or closed cached managers. Registry lookup requires an explicit ManagerResolver; unbound requests never select a global instance implicitly.

Authentication failures mark the entire GoFrame chain as exited with `ExitAll()` before invoking the failure callback. Calling `r.Middleware.Next()` from that callback cannot resume protected handlers. Default failures return JSON with the corresponding HTTP status. Hook `req.Next()` continues at most once; `req.Exit()` exits the chain. Calling `Abort()` on the registered adapter stops DToken processing, but does not itself interrupt the current Go function: return after writing your response and do not invoke the native `r.Middleware.Next()` afterward. An explicitly nil annotation is rejected as an invalid parameter.

GoFrame matches the handler before running middleware. `PermissionPathMiddleware` checks the path captured at middleware entry, even when the before-auth hook changes the URL. A missing or whitespace-only path returns `ErrInvalidParam`. Static middleware and `GetHandler` copy the rules at creation. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`.

Response headers are written to `r.Response`, and setting a status code does not append status text to the body. `GetBody()` returns an independent copy of GoFrame’s cached body on each read and reports framework body-read failures as errors. Body token lookup retains GoFrame `GetForm` semantics, including supported JSON/XML bodies, without falling back to query parameters. `GetClientIP()` uses the connection's `RemoteAddr` because GoFrame's `GetClientIp()` trusts forwarding headers without verifying proxy addresses. Behind a proxy, validate trusted proxy addresses and normalize `RemoteAddr` in upstream middleware before DToken runs.

## Hertz Request Handling

Hertz annotations and group helpers default to OR within each list. Ordinary role and permission middleware default to AND. Fixed rules are copied at registration. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`. The adapter returns independent bytes from `GetBody()`, so edits to the result leave downstream reads unchanged.

Hertz authentication checks, annotations, and hooks use the standard `context.Context` passed to the current handler, preserving its values, deadline, and cancellation. The registration-time `ctx` argument remains for API compatibility. DToken middleware and annotations also bind that standard context for downstream `...ByContext` facades and restore the outer binding when a nested call returns. Register DToken middleware after middleware that derives the standard context. If a later handler derives a new context without entering another DToken middleware or annotation, pass it explicitly to `dCtx.Auth()` or another context facade group. Without a DToken binding, `...ByContext` retains its `context.Background()` fallback. Hertz request keys are not automatically merged into the standard context, and this binding does not create client-disconnect cancellation.

After `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))`, authentication without an explicit selection inherits the request manager. Context facades reject nil or closed cached managers. Authentication failures call `Abort()` before invoking failure callbacks, so a callback's `Next()` cannot enter protected handlers. Hook `req.Next()` continues at most once, and native or adapter `Abort()` stops DToken checks. An explicitly nil annotation returns an invalid-parameter failure. Registry lookup requires an explicit ManagerResolver; unbound requests never select a global instance implicitly.

Cookie reads decode the escaping performed by Hertz's cookie writer, allowing custom tokens containing `+`, `/`, or `%` to round-trip. Body token lookup uses form fields only, including multipart fields, without falling back to Query. `IsTLS()` checks the actual connection's Hertz TLS interface; a URL scheme or forwarding header does not prove that the connection is encrypted.

Client IP extraction follows Hertz's configured `ClientIP` function. Its default configuration trusts all proxy addresses. For direct connections, use `h.SetClientIPFunc(app.ClientIPWithOption(app.ClientIPOptions{}))`; behind proxies, configure `TrustedCIDRs` and `RemoteIPHeaders` explicitly.

## Kratos Request Handling

Kratos HTTP and unary gRPC authentication middleware, annotations, hooks, and context facades use the current handler's `context.Context`, preserving values, deadlines, and cancellation. After `RegisterDTokenContextMiddleware(WithManager(mgr))`, checks without an explicit selection inherit the request manager. Context facades reject nil or closed cached managers; renewal stays within the selected manager. Changing the manager preserves the request adapter's values and abort state. Registry lookup requires an explicit ManagerResolver; unbound requests never select a global instance implicitly.

Hook `req.Next()` invokes the downstream handler at most once and preserves its result and error. `req.Exit()` stops after custom handling. DToken entries and hooks honor `Abort()` on the registered adapter. Failure dispatch marks that adapter aborted before calling `FailFunc`; the callback's returned error is returned to Kratos, while returning nil means the callback has handled the response. The protected handler is not invoked in either case. Default failures retain their original cause and map to Kratos HTTP/gRPC status errors. An explicitly nil annotation is rejected; an omitted annotation remains a pass-through. Annotations and ordinary middleware default to AND and capture fixed rules at registration. For per-request rules, use `AccessMiddleware` with `WithRouteAccessHandler`.

`PermissionPathMiddleware` adds the HTTP path or RPC operation to the permissions after the before-auth hook runs. A missing or blank path or operation returns `ErrInvalidParam` even when fixed permissions are present. Use `PermissionMiddleware` for fixed permissions alone.

HTTP request and cookie operations support the public Kratos transport interfaces, including transport wrappers. When middleware replaces the transport in a derived context, pass that context to subsequent checks and helpers. The native adapter uses the current credentials and response writer while preserving request values and abort state. `GetBody()` returns independent bytes and preserves downstream reads and the original HTTP body closer. Body token extraction supports URL-encoded and multipart form fields without falling back to Query. Cookie writes retain the standard `net/http` value and SameSite behavior. Cookies and raw HTTP response writing apply only to HTTP; gRPC uses request and reply metadata, and path permission checks use the RPC operation name.

HTTP client IP extraction uses `RemoteAddr`; gRPC uses the peer address. Forwarding headers are not trusted automatically. Behind HTTP proxies, validate trusted proxy addresses and normalize `RemoteAddr` upstream. TLS detection uses the HTTP request's TLS state or gRPC peer TLS credentials, rather than forwarding headers or URL schemes.

Streaming RPCs require a separate authentication setup: in Kratos v2.9.1, registering these handlers through `grpc.Middleware` does not authenticate stream establishment. `grpc.StreamMiddleware` runs around individual message sends and receives; use a stream interceptor when authentication must precede the streaming service handler.

## Beego Request Handling

Beego authentication filters and hooks use the current `c.Request.Context()`, preserving request values, deadlines, and cancellation. The registration-time `ctx` argument remains for API compatibility. After `RegisterDTokenContextMiddleware(ctx, WithManager(mgr))`, filters without an explicit manager or auth type inherit the request manager. Context facades reject nil or closed cached managers, and renewal uses the request manager. Registry lookup requires an explicit ManagerResolver; unbound requests never select a global instance implicitly.

Authentication failures mark `ResponseWriter.Started` before invoking `FailFunc`. This stops the native filter chain even when the callback writes no response, while still allowing the callback to write its own status and body. Adapter `Abort()` and hook `req.Exit()` use the same native state. DToken filters also stop when an upstream hook has already written a response. Beego filters have no nested `Next` call: `req.Next()` skips the current DToken check and lets Beego dispatch subsequent filters. `Next()` and `Exit()` honor the first decision only.

Register authentication filters before the protected handler and keep Beego's default `WithReturnOnOutput(true)`. The `RegisterAuthFilter`, `RegisterAccessFilter`, `RegisterPermissionFilter`, and `RegisterRoleFilter` helpers set this option explicitly at `BeforeRouter`. Setting it to false can allow Beego to continue into the controller after a rejected request. Static files can be served before `BeforeRouter`; protect them with an appropriate `BeforeStatic` filter when needed.

Static filters copy role and permission lists at creation. `RouteAccessHandlerFromAnnotations` captures the first annotation when you create the handler. `BeforeAuthHandler` receives a copy of the rules. For per-request rules, use one `AccessMiddleware` with `WithRouteAccessHandler` so login, permission, and role checks share the same identity lookup and session.

`PermissionPathMiddleware` adds the current `c.Request.URL.Path` to the permission list after the hook runs. A missing or whitespace-only path returns `ErrInvalidParam`. Complete path rewrites before authorization so later filters cannot change the target route after the check.

Query token lookup reads only the URL query; body lookup reads only URL-encoded or multipart form fields. Neither source falls back to the other or to route parameters. Client IP comes from `RemoteAddr`; deployments behind proxies should validate trusted proxy addresses and normalize `RemoteAddr` upstream. TLS detection uses the actual HTTP request TLS state. `SetStatusCode` followed by adapter `Write` commits the pending Beego status. `GetBody` returns a copy of a nonempty `Input.RequestBody`. Without cached data, it reads and restores the current body and preserves the original `Close` method. Editing the returned bytes leaves subsequent reads unchanged. Beego may already have transformed that body according to `CopyRequestBody` settings.

`RouteAccessHandlerFromAnnotations(nil)` produces an invalid-parameter failure through the configured `FailFunc`. Omitting annotations retains `AccessMiddleware`'s login check; an empty annotation or `Ignore: true` skips authentication, preserving the existing Beego annotation policy.

## Package Aliases

Recommended aliases:

| Framework | Import path | Alias |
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

## Framework-Independent Applications And Extensions

Use the root `dtoken` package for framework-agnostic applications and libraries. Extend it through public `Manager`, `ManagerOption`, and `Strategy` types, implement interfaces from `contract`, and import components from their own packages. `internal/builder` and `internal/engine` are private implementation packages. Import integrations where framework-specific request handling is needed.

## Related Documents

- [DToken API](../../api/dtoken.md)
- [Authentication](../core/authentication.md)
- [Annotation Guide](../integration/annotation.md)
- [Multi-Auth Systems](../core/multi-auth.md)
- [AccessProvider](../core/access-provider.md)

Default responses preserve business error codes and use canonical messages. Storage, serialization and unknown failures return `internal server error`; wrapped details are omitted from both `message` and `data`. Custom failure callbacks still receive the original error for server-side logging. Custom `DTokenError.Message` values are public messages unless the code is `CodeServerError` or `CodeStorageError`.
