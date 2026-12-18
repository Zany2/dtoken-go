# GoFrame V2 结构体路由鉴权

[English](goframe.md) · [完整示例](../../../examples/gf/meta/main.go) · [返回文档中心](../../README_zh.md)

使用 `group.Bind(user.NewV1())` 注册 Controller 的项目，可以在路由组上挂一次 `MetaAccessMiddleware`，再把每个接口的访问要求写在请求结构体的 `g.Meta` 上。GoFrame CLI 生成的接口和构造函数保持原样。

**没有鉴权标签的接口默认公开。** 新增受保护接口时，请在请求类型上声明要求。普通 `func(*ghttp.Request)` 路由没有请求结构体，标签中间件也会放行。路由组中已有的其他中间件仍然生效。

## 1. 安装并注册

使用包含 `MetaAccessMiddleware` 的根模块和 GF 适配器配套版本。适配器依赖 GoFrame V2，示例使用 v2.9.4。

```bash
go get github.com/Zany2/dtoken-go github.com/Zany2/dtoken-go/integrations/gf
```

在应用启动入口构建默认认证体系。下面的 `user` 指项目中生成的 `internal/controller/user` 包。将示例中的 `myapp` 换成自己的模块名。

```go
import (
    "context"

    "github.com/Zany2/dtoken-go"
    gfdt "github.com/Zany2/dtoken-go/integrations/gf"
    "github.com/gogf/gf/v2/frame/g"
    "github.com/gogf/gf/v2/net/ghttp"
    "myapp/internal/controller/user"
)

func run(ctx context.Context) error {
    auth, err := dtoken.NewBuilder().Build()
    if err != nil {
        return err
    }
    defer auth.Close()

    s := g.Server()
    s.Group("/api/user", func(group *ghttp.RouterGroup) {
        group.Middleware(
            gfdt.MetaAccessMiddleware(ctx, gfdt.WithManagerResolver(dtoken.GetManager)),
            ghttp.MiddlewareHandlerResponse,
        )
        group.Bind(user.NewV1())
    })
    s.Run()
    return nil
}
```

`Build()` 将实例注册到根包，`WithManagerResolver` 允许中间件按名称查找它。将关闭操作放在服务停止、请求排空之后。如果只抽取路由注册函数，请在函数外管理实例的生命周期。

这里唯一的鉴权中间件是 `MetaAccessMiddleware`。第二个中间件负责包装 Controller 的响应，项目已有统一返回中间件时可替换它。同一路由组再挂 `RequireLogin()` 会让公开接口也必须登录，并可能产生重复校验。

## 2. 在请求类型上声明规则

在 `api/user/v1/user.go` 中保留原有的 `path`、`method`、`tags`、`summary` 等字段，按需追加下面的标签。标签名区分大小写。

```go
type LoginReq struct {
    g.Meta `path:"/login" method:"post"`
}

type ProfileReq struct {
    g.Meta `path:"/me" method:"get" auth:"true"`
}

type GetUserListReq struct {
    g.Meta `path:"/list" method:"get" tags:"User" summary:"查询用户列表" role:"admin|manager" permission:"user:list&user:read" disable:"true"`
    Name string `json:"name" dc:"姓名"`
}
```

| 标签 | 省略时 | 配置后的行为 |
| --- | --- | --- |
| `auth` | 不单独要求登录 | `true` 要求有效 Token，`false` 显式允许匿名 |
| `authType` | 沿用当前体系，以上接入方式使用默认体系 | 选择指定体系。单独配置只绑定该体系，不检查 Token |
| `role` | 不检查角色 | 要求登录并匹配角色 |
| `permission` | 不检查权限 | 要求登录并匹配权限 |
| `disable` | 不额外检查账号和设备封禁 | `true` 要求登录并检查账号、设备类型和具体设备封禁 |
| `service` | 不检查服务封禁 | 要求登录，检查当前账号在指定服务上的封禁状态 |
| `level` | 阈值为 0 | 仅与 `service` 搭配使用。实际封禁等级大于或等于该值时拒绝访问 |

### 如何检查服务封禁

```go
type PostCommentReq struct {
    g.Meta `path:"/comment" method:"post" service:"comment"`
}

type ListCommentsReq struct {
    g.Meta `path:"/comments" method:"get" service:"comment" level:"2" disable:"true"`
}
```

假设账号已登录且账号、设备均未被封禁。调用 `dtoken.DisableServiceLevel(ctx, loginID, "comment", 1, time.Hour)` 后，该账号一小时内不能发表评论，但仍可查看评论。将封禁等级提高到 2，两个接口都会拒绝访问。调用 `dtoken.UntieService(ctx, loginID, "comment")` 解封后，下次请求即可恢复访问。业务代码需检查这些方法返回的错误。

`level` 只设置接口的拦截阈值。省略时，连 `DisableService` 写入的 0 级封禁也会拦截。`service` 和 `disable` 各自生效，可以同时使用。中间件仅缓存路由规则，每次请求都用当前账号查询服务封禁，命中后跳过权限和角色查询。

### 如何写 `|` 和 `&`

```go
// 以下每行是一种独立的标签写法。
// role:"admin|manager"                         任一角色
// role:"admin&auditor"                         同时拥有两个角色
// permission:"user:read|user:export"           任一权限
// permission:"user:read&user:export"           同时拥有两个权限
// role:"admin|manager" permission:"user:list&user:read"
```

最后一行要求登录，角色满足任一项，权限满足全部项。**角色组与权限组之间始终是 AND。** 以查询用户列表为例，假设 Token 有效且没有封禁：

| 已有角色 | 已有权限 | 结果 |
| --- | --- | --- |
| manager | user:list、user:read | 放行 |
| admin | user:list | 拒绝，缺少 user:read |
| auditor | user:list、user:read | 拒绝，角色不匹配 |

标签声明的是接口要求。用户拥有的角色和权限来自 [AccessProvider](../core/access-provider_zh.md) 或账号 Session。一次组合校验复用 Token 身份及按需加载的 Session。

每个中间件实例按 GoFrame 注册的处理器缓存规则。首次命中时解析一次标签，并发请求共享解析结果。后续命中跳过标签反射和表达式解析。同一条动态路由的不同路径参数共用一份规则，缓存随中间件实例释放。每次鉴权仍会检查当前凭证和授权数据，因此用户权限变更无需清理规则缓存。

### 容易写错的情况

- `role` 和 `permission` 每组只能使用一种单字符运算符。可写 `role:"admin | manager"`，会去除各项首尾空格并去重。不要写 `a|b&c`、`a||b`、`a&&b`、`a,` 或括号表达式。
- `service` 只接受一个非空服务名，不支持竖线、与号、逗号或括号。`level` 必须是非负整数，不能单独声明。
- 不需要某项校验时省略标签。显式空值如 `role:""`、`permission:""` 和 `authType:""` 无效。布尔值只接受小写 `true` 和 `false`。
- `auth:"false"` 与 `role`、`permission`、`service` 或 `disable:"true"` 冲突。省略 `auth` 可以让这些规则自动要求登录。
- 中间件会拒绝已识别标签的无效值。拼错标签名（如 `roles`）或 Go 结构体标签格式错误可能导致规则未被识别。每个标签只写一次，并为受保护路由保留未登录和授权不足两种请求测试。

## 3. 在 Controller 中登录和获取身份

公开登录接口先由业务验证凭据，再以验证结果中的账号 ID 签发 Token。无标签请求直接放行，不查找 Manager，也不创建 DToken 上下文。此处使用默认体系的根包方法。

```go
token, err := dtoken.LoginID(ctx, verifiedLoginID)
```

客户端后续请求携带 `Authorization: Bearer <token>`。当路由要求的所有检查都通过后，`MetaAccessMiddleware` 将 `LoginID` 和 `AuthType` 一起保存到当前请求的 `ctx`。Controller 和 Service 可以直接读取，不需要再注册中间件。

```go
func (c *ControllerV1) Profile(ctx context.Context, req *v1.ProfileReq) (*v1.ProfileRes, error) {
    id, authType, err := gfdt.GetCurrentIdentityByCtx(ctx)
    if err != nil {
        return nil, err
    }
    return &v1.ProfileRes{LoginID: id, AuthType: authType}, nil
}
```

同时需要两个字段时，用 `GetCurrentIdentityByCtx` 只需核对一次请求凭证。只需要账号 ID 时，直接调用 `GetCurrentLoginIDByCtx`。

| 方法 | 返回内容 | 额外读取认证存储 |
| --- | --- | --- |
| `GetCurrentIdentityByCtx(ctx)` | 同一次鉴权确认的账号 ID 和认证体系 | 否 |
| `GetCurrentLoginIDByCtx(ctx)` | 鉴权通过时的账号 ID | 否 |
| `GetCurrentAuthTypeByCtx(ctx)` | Manager 规范化后的体系名，如 `auth:` 或 `admin:` | 否 |
| `GetLoginIDByCtx(ctx)` | 重新校验当前 Token 后得到的账号 ID | 是，有凭证时 |
| `GetTokenValueByCtx(ctx)` | 请求中的原始 Token，不校验有效性 | 否 |

普通登录、角色、权限、组合鉴权中间件和注解鉴权通过后，同样可以读取身份。适配器使用 GoFrame 的 `r.SetCtxVar` 和私有键保存快照。业务层传递 Controller 收到的 `ctx` 或其派生上下文即可，无需再写入账号 ID。

公开路由、仅绑定 `authType` 或仅注册上下文中间件都不会自动生成身份。请求终止、切换 Manager、请求凭证发生变化时，读取原身份会返回 `ErrNotLogin`。重新鉴权成功后，请使用最新的请求上下文。当前 Manager 已关闭时返回 `ErrManagerNotFound`。

快照记录的是鉴权通过时的身份。同一请求内，即使存储中的 Token 随后过期或被注销，快照也不会自动更新。需要确认此刻的登录态时，调用 `GetLoginIDByCtx(ctx)`。

仅配置 `auth:"true"` 且关闭不活跃检查时，登录校验从一次 Token 主记录读取中取得账号 ID，无需反序列化完整的 TokenInfo 或 Session。读取快照不增加存储访问。活跃检查、续期、封禁或角色权限校验可能产生额外读写。

## 4. 多认证体系与失败处理

如需管理员体系，在应用启动时额外执行 `dtoken.NewBuilder().AuthType("admin").Build()`，检查错误并在服务退出时关闭实例。沿用同一个路由组中间件。

```go
type AdminLoginReq struct {
    g.Meta `path:"/admin/login" method:"post" authType:"admin"`
}

type DeleteReq struct {
    g.Meta `path:"/delete" method:"post" authType:"admin" permission:"user:delete"`
}
```

管理员登录接口已经绑定 `admin`，验证身份后可用 `gfdt.LoginByCtx(ctx, verifiedLoginID)` 签发该体系的 Token。删除接口只接受该体系的有效凭证，并要求 `user:delete`。

路由的 `authType` 优先于中间件的 `WithAuthType`。指定体系后，固定注入的 Manager 或解析器返回的 Manager 必须与最终选中的体系一致，否则默认返回 404。没有鉴权标签的公开接口仍直接放行，单独配置 `WithAuthType` 不会为这类接口绑定上下文。

默认失败响应为 JSON。凭证无效返回 HTTP 401，角色或权限不足、命中封禁规则返回 403，标签值无效返回 400，找不到认证体系返回 404。需要项目自己的响应格式时，在同一个 `MetaAccessMiddleware` 调用中追加 `gfdt.WithFailFunc(handleAuthFail)`。回调签名为 `func(r *ghttp.Request, err error)`，只需写入失败响应，框架已终止请求链。

## 5. 在本地验证

在仓库根目录运行 `go run ./examples/gf/meta`。示例监听 `127.0.0.1:8080`，使用内存存储和固定演示账号。另开 PowerShell 窗口执行以下请求。示例路由前缀是 `/api`。

```powershell
$base = 'http://127.0.0.1:8080/api'
$login = Invoke-RestMethod -Method Post -Uri "$base/login"
$headers = @{ Authorization = "Bearer $($login.data.token)" }
Invoke-RestMethod -Uri "$base/me" -Headers $headers
Invoke-RestMethod -Uri "$base/export" -Headers $headers
curl.exe -i "$base/export"
```

预期 `/me` 返回账号 `demo` 和体系名 `auth:`，`/export` 返回一条数据，最后一个不带 Token 的请求返回 401。将示例中 `PermissionFunc` 的返回值改为仅含 `user:read` 后重启并重新登录，带 Token 的导出请求应返回 403。
