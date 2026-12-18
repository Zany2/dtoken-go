# go-zero REST 接入

[English](go-zero.md) · [完整示例](../../../examples/go-zero/)

按接口配置权限时，推荐在 `.api` 的 `@doc` 中声明规则。只有少量路由组时，也可以直接使用 [原生中间件](#原生中间件)。同一接口选一种方式，避免重复校验。两种方式都保留 goctl 的 Handler 和 Logic 结构。

## 1. 声明接口规则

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

| 字段 | 规则 |
| --- | --- |
| `auth` | `true` 要求登录。省略全部鉴权字段时接口公开，且不绑定请求作用域。 |
| `authType` | 选择已构建的认证体系。单独使用只绑定作用域，适合登录接口。 |
| `role`、`permission` | 各自用 `\|` 表示任一满足、`&` 表示全部满足。两组同时存在时两组都必须通过。 |
| `disable` | `true` 检查账号、设备类型及具体设备封禁。 |
| `service` | 检查单个服务的封禁状态，可独立于 `disable` 使用。 |
| `level` | 需要同时指定 `service`。非负整数，默认 0 表示任意有效等级。 |

角色、权限、`disable: "true"` 或服务检查都会隐式要求登录，与 `auth: "false"` 冲突时生成失败。同一字段内禁止混用两种运算符、空项和括号。鉴权字段大小写错误（如 `Auth`）会导致生成失败。其他字段按普通文档处理，因此仍要核对拼写与生成结果，特别是公开路由。

同一 HTTP 方法下，`/users/:id` 和 `/users/:name` 会匹配相同的请求。插件和适配器都会拒绝这组冲突规则。注册时参数名仍须与规则表一致。相同路径可以为 GET 和 POST 分别配置规则。

## 2. 生成规则

在本仓库根目录执行 `go install ./tools/goctl-dtoken`，确保插件和 `goctl` 位于 PATH。业务项目需要引入 `github.com/Zany2/dtoken-go/integrations/go-zero`。未发布版本可在本地 Go 工作区同时使用根模块、适配模块和业务模块。

在业务项目目录中运行前两条命令。第三条用于 CI，只检查现有文件。CI 应在重新生成前检查。

```sh
goctl api go -api user.api -dir .
goctl api plugin -plugin goctl-dtoken -api user.api -dir .
goctl api plugin -plugin "goctl-dtoken=-check" -api user.api -dir .
```

插件读取 goctl 传入的 JSON，生成独立的 `internal/auth/dtoken_rules_gen.go`，包括公开路由。每次变更 `.api` 后重新生成。多个 API 文件通过统一入口导入，避免多次生成相互覆盖。插件不会修改 goctl、模板或已有的业务代码。

## 3. 注册规则

在返回 `error` 的启动函数中引入 `gozerodt "github.com/Zany2/dtoken-go/integrations/go-zero"` 和业务模块的 `internal/auth`。以下片段沿用项目中的配置 `c`、`svc` 和 `handler`。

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

- 通过 `Build()` 注册各体系。未指定 `authType` 的受保护路由沿用绑定体系或 `WithAuthType` 设置的默认值，直接使用注册表时需构建无名称的默认实例。仅绑定固定实例可使用 `WithAuth`，显式体系必须匹配。
- `WithAccessRules` 包装 go-zero 原生路由，在注册阶段按 HTTP 方法与完整模板绑定规则。请求由 go-zero 解析路径参数，DToken 在内建中间件之后执行检查。将此选项放在自定义 404、CORS 和静态文件选项之前，不能再用 `rest.WithRouter` 覆盖。静态文件等绕过 REST 路由的响应不受规则保护。
- `ValidateRoutes` 检查缺失、多余或重复的路由，手写 REST 路由也要加入规则表。仅修改角色等元数据时路径不会改变，需要插件的 `-check` 检出过期规则。
- 默认未登录返回 401，授权或封禁检查失败返回 403。可用 `WithFailFunc` 自定义失败响应。失败后不会进入业务 Handler。

## 4. 在 Logic 中获取身份

```go
loginID, authType, err := gozerodt.GetCurrentIdentityByCtx(l.ctx)
```

也可以单独调用 `GetCurrentLoginIDByCtx` 或 `GetCurrentAuthTypeByCtx`。它们复用本次请求已验证的身份，不再读存储。认证体系为规范化名称，如 `user:`。需要实时校验时用 `GetLoginIDByCtx`，读取请求凭证用 `GetTokenValueByCtx`。登录接口先由业务校验账号密码，再调用 `gozerodt.LoginByCtx(l.ctx, loginID)`。

## 原生中间件

在受保护的路由组上按以下格式声明中间件，其他组省略 `middleware` 即可。按常规生成代码，在注册 Handler 前为 ServiceContext 的对应字段赋值。使用原生中间件时无需安装生成插件，也无需配置 `WithAccessRules`。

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

所有 REST 接口都要校验时，可以改用 `s.Use(gozerodt.AuthMiddleware(opt))`。角色或权限可用 `RoleMiddleware`、`PermissionMiddleware`，默认要求全部满足。组合条件可一次声明，动态条件用 `DynamicAccessMiddleware`。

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

如需嵌套校验，内层权限提供器应使用传入的 `AccessSubject` 识别账号。校验失败会中止当前请求，失败回调无法通过 `GetCurrentLoginIDByCtx` 读取外层身份。

## 本地体验

在仓库根目录运行示例，在另一个 Bash 终端依次发请求。预期状态码为 204、401、200、200、200。示例仅监听本地回环地址，固定账号仅用于演示。示例手工注册等价路由，验证生成文件时只运行插件的检查命令。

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
