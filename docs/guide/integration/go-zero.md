# go-zero REST integration

[中文](go-zero_zh.md) · [Example](../../../examples/go-zero/)

Use `@doc` in the API definition for per-route checks. For group-level checks, use [native middleware](#native-middleware). Choose one approach per route to avoid checking the same token twice. Both work with standard goctl handlers and Logic types.

## 1. Declare access rules

```text
syntax = "v1"

type ProfileReq {
    ID string `path:"id"`
}

@server (
    prefix: /api
)
service user-api {
    @handler Health
    get /health

    @doc (
        authType: "user"
    )
    @handler Login
    post /login

    @doc (
        auth: "true"
        authType: "user"
    )
    @handler Me
    get /me

    @doc (
        authType: "user"
        role: "admin|editor"
        permission: "profile:read&profile:export"
        disable: "true"
        service: "export"
        level: "2"
    )
    @handler Export
    get /profiles/:id (ProfileReq)
}
```

| Field | Behavior |
| --- | --- |
| `auth` | Set to `true` to require login. Omitting all access fields makes the route public without binding a scope. |
| `authType` | Select a namespace. Used alone, it binds a scope for public operations such as login. |
| `role`, `permission` | Use `\|` for any or `&` for all within each group. Both groups must pass when present. |
| `disable` | Set to `true` to check account, device type and device ID restrictions. |
| `service` | Check a single service independently of `disable`. |
| `level` | Requires a service. Use a nonnegative integer. The default of zero matches any active restriction. |

Grants, service checks and `disable: "true"` imply login. Combining them with `auth: "false"` fails generation. Empty operands, parentheses and mixed operators within a group are invalid. Incorrect capitalization of an access key such as `Auth` fails generation. Other fields are treated as documentation. Review spelling and generated rules, especially public routes.

For the same HTTP method, `/users/:id` and `/users/:name` match the same requests. Both the plugin and the adapter reject this conflict. Registered parameter names must still match the generated table. GET and POST may use separate rules for the same path.

## 2. Generate rules

Run `go install ./tools/goctl-dtoken` from this repository and put both the plugin and goctl on PATH. Import `github.com/Zany2/dtoken-go/integrations/go-zero` in the application. For unreleased versions, include the root, integration and application modules in a local Go workspace.

Run the first two commands in the application directory. The last command checks the existing output without writing. In CI run that check before regenerating.

```sh
goctl api go -api user.api -dir .
goctl api plugin -plugin goctl-dtoken -api user.api -dir .
goctl api plugin -plugin "goctl-dtoken=-check" -api user.api -dir .
```

The plugin reads goctl's JSON and writes `internal/auth/dtoken_rules_gen.go`, including public routes. Regenerate whenever the API changes. Use one entry file that imports all API fragments to avoid overwriting the same output. The plugin leaves goctl, templates and application code untouched.

## 3. Register rules

Import `gozerodt "github.com/Zany2/dtoken-go/integrations/go-zero"` and your application's `internal/auth` package. Use the following in a startup function returning an error with the application's configuration `c`, `svc` and `handler` packages.

```go
user, err := dtoken.NewBuilder().AuthType("user").TokenName("user-token").Build()
if err != nil {
    return err
}
defer user.Close()

s, err := rest.NewServer(c.RestConf,
    gozerodt.WithAccessRules(auth.Rules, gozerodt.WithManagerResolver(dtoken.GetManager)),
)
if err != nil {
    return err
}
defer s.Stop()

svcCtx := svc.NewServiceContext(c)
handler.RegisterHandlers(s, svcCtx)
if err := gozerodt.ValidateRoutes(s.Routes(), auth.Rules); err != nil {
    return err
}
s.Start()
return nil
```

- Register each namespace with `Build()`. Protected routes without an explicit namespace use the configured `WithAuthType` fallback, an existing binding or the default registry instance. Build an unnamed instance when using the default registry. A fixed `WithAuth` binding must match any explicitly selected namespace.
- `WithAccessRules` wraps the native router. It binds HTTP methods and full path templates at registration. go-zero resolves parameters and runs its built-in middleware before access checks. Place this option before custom 404, CORS and file-serving options. Avoid replacing the router with `rest.WithRouter`. Responses outside REST routing, such as static files, are outside this policy.
- `ValidateRoutes` checks missing, extra and duplicate entries. Include manual REST routes as well. The plugin's `-check` catches stale metadata when paths stay the same.
- Login failures return 401. Denied grants and restrictions return 403. Override the response with `WithFailFunc`. Failed checks stop before the handler.

## 4. Read identity in Logic

```go
loginID, authType, err := gozerodt.GetCurrentIdentityByCtx(l.ctx)
```

Use `GetCurrentLoginIDByCtx` or `GetCurrentAuthTypeByCtx` for a single value. These helpers reuse the verified identity without reading storage. The normalized namespace includes a trailing colon, such as `user:`. Use `GetLoginIDByCtx` to revalidate or `GetTokenValueByCtx` to read the credential. During login, verify credentials in application code before calling `gozerodt.LoginByCtx(l.ctx, loginID)`.

## Native middleware

Declare middleware on the protected group as shown below and omit it on other groups. Generate the project normally and assign the corresponding ServiceContext field before registering handlers. This approach works without the plugin or `WithAccessRules`.

```text
@server (
    middleware: DTokenAuth
)
service user-api {
    @handler Me
    get /me
}
```

```go
opt, err := gozerodt.WithAuth(user)
if err != nil {
    return err
}
svcCtx := svc.NewServiceContext(c)
svcCtx.DTokenAuth = gozerodt.AuthMiddleware(opt)
handler.RegisterHandlers(s, svcCtx)
```

Use `s.Use(gozerodt.AuthMiddleware(opt))` for server-wide login checks. `RoleMiddleware` and `PermissionMiddleware` require all grants by default. Use `DynamicAccessMiddleware` for per-request rules. Combine static checks in one middleware as shown below.

```go
svcCtx.DTokenAuth = gozerodt.AccessMiddleware(gozerodt.RouteRule{
    Roles:           []string{"admin", "editor"},
    RoleLogic:       gozerodt.LogicOr,
    Permissions:     []string{"profile:read", "profile:export"},
    PermissionLogic: gozerodt.LogicAnd,
    Disable:         true,
    Service:         "export",
    Level:           2,
}, opt)
```

For nested checks, use the supplied `AccessSubject` to identify the account in the inner access provider. A failed check aborts the request and hides the outer identity from `GetCurrentLoginIDByCtx` in the failure callback.

## Local example

Start the example from the repository root and run the requests in another Bash terminal. Expect 204, 401, 200, 200 and 200. The loopback-only demo uses a fixed account and registers equivalent routes manually. Use just the plugin check command when verifying its generated file.

```sh
go run ./examples/go-zero
```

```sh
curl -i http://127.0.0.1:8888/api/health
curl -i http://127.0.0.1:8888/api/me
TOKEN=$(curl -fsS -X POST http://127.0.0.1:8888/api/login)
curl -i -H "user-token: $TOKEN" http://127.0.0.1:8888/api/me
curl -i -H "user-token: $TOKEN" http://127.0.0.1:8888/api/profiles/42
```
