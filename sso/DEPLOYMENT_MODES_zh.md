# 三种 SSO 部署方式

[English](DEPLOYMENT_MODES.md)

SSO 独立管理应用注册、授权、凭证兑换和跨应用退出。中心与子应用自行选择身份源和会话实现，可以复用公共组件，无需初始化 DToken Auth 或注册根包实例。Java Sa-Token 仅供流程设计参考，不承诺接口或协议兼容。

| 部署模式 | 身份传递 | 会话与退出 | 当前接入 |
| --- | --- | --- | --- |
| 一、同主域名、同存储 | 子域共享 Cookie，直接校验同一会话，无需 Ticket | 共享会话撤销后，各应用再次校验时失效 | `HTTPOptions.Sessions` 和 `DeploymentConfig.NewBrowserClient` |
| 二、不同主域名、同存储 | 重定向携带一次性 Ticket，应用通过共享协议存储本地兑换 | 各域独立 Cookie，共享认证数据 | 使用 `DeploymentSharedStore` 自动建立关联终端，见[三站点示例](examples/sharedstore/README_zh.md) |
| 三、不同主域名、不同存储 | 重定向携带一次性 Ticket，应用向中心发起 HTTP 兑换 | 各应用独立建立会话，通过注销通知联动 | `DeploymentHTTP` 自动建立独立会话，见[三站点示例](examples/independent/README_zh.md) |

同存储指共享逻辑认证数据，包括兼容的命名空间、键前缀和编码。连接同一 Redis 实例或仅共享 Ticket 数据都不足以共享登录态。模式一还要求 Cookie 的 Domain、Path 等属性允许共享。若同主域名下的认证存储相互隔离，也可以采用模式三的 HTTP 兑换流程。

部署方式与凭证类型（`ModeTicket`、`ModeOAuth2`、`ModeSharedToken`、`ModeRemoteSession`）分别配置。`DeploymentConfig.Validate()` 仅检查配置，不会自动挂载处理器。

## 模式一的共享会话

[双子域 Gin 示例](examples/sharedcookie/README_zh.md)包含完整表单和业务路由。下面的 `loginPage` 和 `showOrders` 由应用提供，`authenticate` 的签名为 `func(context.Context, string, string) (string, error)`。验证通过返回可信登录 ID，凭据不符返回空 ID 和 nil，业务服务异常返回错误。

中心和应用使用相同的逻辑会话后端 `sessions`，共享 Cookie 的名称、域、路径、签名和轮换密钥。只在全部子域可信时使用本模式。选用自己控制且浏览器允许设置 Cookie 的父域，路径应覆盖中心、应用回调和受保护页面。下面的 `server` 是 SSO 协议服务，两个路由器均为 Gin。协议、共享 Cookie 和各应用的 state 使用独立密钥，生产环境请同时配置[防重放](REPLAY_PROTECTION_zh.md)。

```go
cookie := sso.DefaultCookieOptions()
cookie.Domain, cookie.Secure, cookie.SecretKey = "example.com", true, cookieKey
const callback = "https://alpha.example.com/sso/callback"

opts := sso.DefaultHTTPOptions()
opts.Cookie, opts.Sessions, opts.LoginPageURL = cookie, sessions, "/login"
opts.LogoutOrigin, opts.ReplayProtection = "https://center.example.com", replay
opts.Clients["alpha"] = sso.Client{
    SharedCookie: true, RedirectURIs: []string{callback}, SecretKey: requestKey,
}
center, err := sso.NewHTTPServerChecked(server, opts)
if err != nil {
    return err
}
centerRouter := gin.New()
center.Register(centerRouter)
submit, err := center.LoginHandler("https://center.example.com", authenticate)
if err != nil {
    return err
}
centerRouter.GET("/login", loginPage)
centerRouter.POST("/login", submit)

cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedCookie, Cookie: cookie, Sessions: sessions,
    Client: sso.ClientConfig{
        ClientID: "alpha", ServerURL: "https://center.example.com",
        CheckSign: true, SecretKey: requestKey, ReplayProtection: replay,
    },
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    Storage: stateStore, CallbackURL: callback,
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
appRouter := gin.New()
appRouter.GET("/orders", browser.SharedSessionHandler(showOrders))
appRouter.GET("/sso/callback", browser.CallbackHandler(nil))
appRouter.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
appRouter.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

1. `SharedSessionHandler` 在有共享会话时调用 `showOrders(c *gin.Context, loginID string)`。应用自行检查资源权限。未登录时保存原始路径和查询串并跳转中心，存储故障直接报错。自定义流程可使用 `ResolveSessionCookie` 和 `BeginLogin`。
2. 中心登录页将授权地址 `back` 通过转义后的隐藏字段原样传回。同源 POST 仅提交 `name`、`pwd`、`back` 三个表单字段，使用 `application/x-www-form-urlencoded`，字段名随 `ParamNames` 调整。登录和退出页面应允许浏览器发送同源 Origin，可设置 `Referrer-Policy: same-origin`。提交处理器校验来源、大小、授权地址、配置的签名和回调登记，再调用业务验证并创建会话。已有中心会话时直接恢复授权。使用自定义登录处理器时改由应用调用 `sessions.Create` 并签入 `session.Token`。启用 `Sessions` 时保持 `LoginIDResolver` 和 `CenterLogout` 为空。
3. 中心检查已登记的应用、固定回调和授权策略，回调只携带 `back` 和 `sign`。签名绑定应用、回调、state 和会话。应用复查会话和签名，再消费浏览器绑定的 state，恢复原路径。回调失败直接报错。整个过程不签发 Ticket、不兑换、不创建子会话，也不使用 PKCE。直接读取会话不会触发中心授权策略。
4. 应用同源 POST 退出时保留 Cookie，中心按账号调用 `RevokeSessionAccount` 并清除 Cookie。其他子域下次查询时也会失效。共享 Cookie 无法只退出一个子域。按浏览器退出见下方分范围注销。

## 模式二：共享存储兑换

### 自动管理本域终端

[三个主域的 Gin 示例](examples/sharedstore/README_zh.md)使用同一份认证数据和同一份协议数据。两类数据可以使用不同的存储实例。中心通过 `HTTPOptions.Sessions` 读取登录会话，在构造中心前将应用登记为 `SharedStore: true`。应用只读取登记，使用相同的认证命名空间、协议键前缀、编解码、签名规则、授权策略和防重放配置。

下例中的 `peer` 是共享中心协议存储的 `sso.Server`，`exchangeOptions` 使用与中心一致的本地兑换规则，`sessions` 可由 `sso.NewSessionBackend` 创建。把中心登记和应用装配分别放到对应进程。

```go
opts.LogoutOrigin, opts.ReplayProtection = "https://login.center.test", exchangeOptions.ReplayProtection
opts.Clients["alpha"] = sso.Client{
    SharedStore: true, RequirePKCE: true, SecretKey: requestKey,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
}

exchange, err := sso.NewExchangeService(peer, exchangeOptions)
if err != nil {
    return err
}
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedStore, Sessions: sessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", SecretKey: appCookieKey, Secure: true},
    Client: sso.ClientConfig{
        ClientID: "alpha", ServerURL: "https://login.center.test",
        CheckSign: true, SecretKey: requestKey, ExchangeService: exchange,
        ReplayProtection: exchangeOptions.ReplayProtection,
    },
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    PKCE: true, Storage: stateStore, CallbackURL: "https://app.alpha.test/sso/callback",
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
router.GET("/orders", browser.SharedSessionHandler(showOrders))
router.GET("/sso/callback", browser.CallbackHandler(nil))
router.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
router.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
router.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

- `BeginLogin` 设置 `deployment=shared-store`。中心通过一次性 Ticket 传递可信授权，URL 只返回 Ticket 和 state。该类 Ticket 仅由模式二装配的本地兑换路径消费。保留客户端认证、回调绑定、PKCE、策略及防重放校验。兑换失败不会改走 HTTP。
- `CompleteLogin` 复查中心会话并建立子会话，成功后写入本域 HttpOnly Cookie。保持 `Cookie.Domain` 为空。每个应用使用独立密钥，托管方式不配置 `RegisterCallback` 或登录和退出钩子。子会话受中心授权、应用上限、Cookie 和后端期限共同限制，Ticket 有效期只限制兑换。
- `SharedSessionHandler` 保护 GET 页面。其他请求使用 `browser.ResolveSession(r)` 核对应用、主体和中心会话，错误应终止请求。应用自行判断资源权限。直接调用底层 `ResolveSessionCookie` 只校验本地记录。
- 内置会话后端复用中心令牌的存储摘要作关联 ID，中心令牌不会进入 Ticket 或应用。自定义后端在中心会话上提供每次登录独立的 `CenterSessionID`，共享存储侧另实现 `CenterSessionResolver`，返回相同 ID、主体和期限，令牌字段留空。子会话创建和读取必须保留 `SessionGrant`。
- 本地退出只撤销本应用当前令牌。请提供公开的 `/signed-out` 页面，直接返回受保护页面会复用中心登录。全局退出跳转中心撤销整个账号。其他应用在下次查询时失效。可通过 `ScopedLogoutHandler` 选择浏览器范围。

### 手动管理会话的底层兑换入口

以下用法用于普通 Ticket 客户端，应用自行管理登录钩子，不设置 `Client.SharedStore`。

本模式没有增加第二个登录中心。中心仍提供登录页面、身份认证和 `/sso/authorize`；应用只在自己的进程中组装一个连接中心存储的协议服务，负责兑换。`HTTPServer` 同时承载已有协议规则，此处无需调用 `Register`、无需监听端口。

在应用进程中，`sharedStore` 是已初始化的共享 `contract.Storage`，`centerExchangeOptions` 是与中心一致的兑换规则，`clientConfig` 是已有应用配置：

```go
peer := sso.NewServer(
    sso.WithStorage(sharedStore),
    sso.WithKeyPrefix("company:sso:"), // 与中心一致
    sso.WithAuthType("sso"),           // 与中心一致
)

// 客户端注册由中心管理；应用读取共享记录，不覆盖注册。
centerExchangeOptions.Clients = nil
centerExchangeOptions.AllowAnonymousClient = false
localExchange, err := sso.NewHTTPServerChecked(peer, centerExchangeOptions)
if err != nil {
    _ = peer.Close()
    return err
}
clientConfig.SharedStoreServer = localExchange
clientConfig.UseHTTPCheck = false
clientApp, err := sso.NewClientAppChecked(clientConfig)
if err != nil {
    _ = peer.Close()
    return err
}
// 将 clientApp 传给现有 NewBrowserClient；登录与退出路由保持同一套接法。
// 应用停止并排空请求后关闭 peer；借用的 sharedStore 由其所有者关闭。
```

存储前缀和 AuthType 的值应取自中心实际配置，代码中的值仅为示意。完整公开 API 示例见 [example_shared_store_test.go](example_shared_store_test.go)，浏览器路由见[浏览器接入](BROWSER_CLIENT_zh.md)。

路由选择是显式的：

| SharedStoreServer | UseHTTPCheck | Ticket／Code 兑换路径 |
| --- | --- | --- |
| nil | false 或 true | HTTP，保持历史配置行为 |
| 非 nil | false | 本地共享存储 |
| 非 nil | true | 强制 HTTP，本地服务不参与 |

共享存储兑换失败会返回错误，不自动改走 HTTP；HTTP 失败也不会自动访问共享存储。`ServerURL` 仍用于浏览器授权及退出跳转。`Introspect`、`UserInfo`、`Revoke` 继续走 HTTP，本地兑换仅支持 Ticket 和授权码。活跃的共享存储配置配合 Shared Token 或 Remote Session 模式会在校验构造时拒绝。

### 手动接入的登录与退出流程

1. `BrowserClient.BeginLogin` 保存 state 与 PKCE 证明，浏览器跳转到中心。
2. 中心解析自己的登录会话；未登录则进入业务登录页，已登录则复用该会话签发 Ticket。
3. 浏览器回到应用，`CompleteLogin` 校验并消费 state。
4. `ClientApp.ExchangeCredential` 在本地执行与 `/sso/token` 相同的请求解析、签名、防重放、客户端认证、PKCE、授权策略、一次性消费、结果补充及退出登记流程。
5. 应用登录钩子建立本地会话。第二个应用重复上述流程，复用同一中心登录状态。
6. 全局退出仍通过中心执行：通知已登记应用撤销本地会话，撤销中心会话及旧 SSO 凭证，并清理退出绑定。

共享协议存储不会自动撤销应用独立的 Auth 会话。需要 `EnableSLO`、`RegisterCallback`、有效的 `LogoutCallbackURL` 和实际撤销本地会话的回调钩子；`CenterLogout` 负责业务持有的中心会话。只删除 Cookie 不等于撤销存储中的会话。直接存储兑换也会登记回调，因此中心可以读取并通知这些应用。

## 模式三的独立会话

[三站点 Gin 示例](examples/independent/README_zh.md)使用一个登录中心和两个存储隔离的应用。应用只持有自己的密钥、会话、浏览器状态和防重放数据。生产环境应通过可信 HTTPS 访问中心和回调端点，校验证书并保持各站时钟同步。

1. 中心在 `HTTPOptions.Sessions` 配置支持 `CenterSessionResolver` 的会话后端，开启 `CheckSign` 和 `EnableSLO`。在应用登记中设置 `IndependentCallbackURL`，精确指定注销地址。登录回调仍由 `RedirectURIs` 指定。应用的登录和注销回调使用不同路径。
2. 应用通过 `DeploymentConfig.NewBrowserClient` 选择 `DeploymentHTTP`，提供本域签名 Cookie 和独立会话后端。`NewSessionBackend` 已支持 `GrantRevoker`。自定义实现须持久保存撤销标记，使 `Create` 和 `Resolve` 都拒绝已撤销的关联，且本应用各副本共享该状态。不要配置本地兑换服务。
3. `MapLoginID` 可将校验后的中心账号映射为本地账号，留空时沿用中心 ID。返回空 ID 或错误会中断登录，原本地会话保持不变。成功后 `Identity.LoginID` 为本地 ID，`Identity.CenterID` 为中心 ID。
4. 应用通过签名 POST 兑换一次性 Ticket。中心复查原登录并登记关联，响应附带 `clientId`、`centerSessionId`、`grantExpiresAt`，不传中心 Token。零时间表示中心未设固定期限，缺少期限字段则拒绝托管登录。应用按授权、应用上限、后端及 Cookie 中最短的期限建立终端。Ticket 的期限仅控制兑换窗口。

以下配置分别放在中心和应用。`opts` 使用 `DefaultHTTPOptions()` 并已配置中心会话与 Cookie。`localSessions`、`stateStore`、`replay` 均由应用持有。中心和应用分别启用防重放，应用接入自己的 `mapAccount` 和 `showOrders`。

```go
const callback = "https://app.alpha.test/sso/callback"
const notify = "https://app.alpha.test/sso/notify"
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    IndependentCallbackURL: notify, BrowserLogout: true, RedirectURIs: []string{callback},
    SecretKey: requestKey, RequirePKCE: true,
}

client := sso.DefaultClientConfig()
client.ClientID, client.ServerURL, client.SecretKey = "alpha", "https://login.center.test", requestKey
client.RegisterCallback, client.LogoutCallbackURL, client.ReplayProtection = true, notify, replay
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentHTTP, Client: client, Sessions: localSessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", SecretKey: cookieKey},
    MapLoginID: mapAccount,
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    PKCE: true, Storage: stateStore, CallbackURL: callback,
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
app.GET("/orders", browser.SharedSessionHandler(showOrders))
app.GET("/sso/callback", browser.CallbackHandler(nil))
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

`/leave` 仅撤销当前本域终端。`/logout` 继续跳转中心执行账号级注销。中心按应用和中心登录分别发送签名通知，同一应用可能收到多条。应用核对签名、应用、时间、操作和已配置的 nonce，按中心主体及登录关联撤销，后续请求只需查询本地存储。通知先于登录响应到达也会阻止该次登录。无固定期限的关联会保留持久撤销标记。

中心无法直接删除其他域的 Cookie。通知失败时，独立应用可能继续认可原会话，直至有效通知到达或本地授权过期。请检查注销结果及重试策略。仅撤销某个中心 Token 不会自动向独立应用发通知。浏览器范围退出需按下节启用。

## 分范围注销和混合部署

同一中心可同时登记共享 Cookie、共享存储和独立存储应用。三种模式均可发起浏览器或账号退出。登录中心用自己的 Cookie 确认用户，客户端不传账号或 Token 作为退出目标。

| 应用传给 `ScopedLogoutHandler` 的范围 | 影响 |
| --- | --- |
| `LogoutScopeApplication` | 模式二、三只撤销当前应用终端。模式一共享同一 Token，返回 409 |
| `LogoutScopeBrowser` | 撤销这次中心登录、关联 Ticket 和各应用对应终端，保留同账号其他登录 |
| `LogoutScopeAccount` | 撤销中心账号会话、账号 SSO 凭证和所有登记的关联终端 |

这里的浏览器指一次中心登录生命周期。清空 Cookie 后重新登录会建立新的关联。权限判断仍由应用完成。模式二必须通过 `browser.ResolveSession` 或 `SharedSessionHandler` 复查中心关联。单独读取本地终端记录不足以确认其有效性。

中心使用 `DefaultHTTPOptions()`，配置 `Sessions`、签名 Cookie、`CheckSign`、`EnableSLO` 及 `ReplayProtection`。将 `LogoutOrigin` 设为中心公开来源，包含协议和非默认端口，不带路径或尾斜线。应用也要启用签名和防重放。中心会话后端须为每次登录提供独立且稳定的 `CenterSessionID`，并支持按 Token 和账号撤销。

```go
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    SecretKey: requestKey, RequirePKCE: true,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
    IndependentCallbackURL: "https://app.alpha.test/sso/notify",
    BrowserLogout: true,
    LogoutRedirectURI: "https://app.alpha.test/done",
}
```

仅在独立应用已接入按关联撤销的通知处理器后声明 `BrowserLogout: true`。模式一、二沿用各自的登录登记。非空的全局退出返回路径会与应用回调来源拼接，中心按 `LogoutRedirectURI` 精确匹配。留空则由中心返回 JSON。落地页应公开，避免退出后立即触发登录。

```go
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, "/done"))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, "/done"))
```

应用同源 POST 生成绑定发起登录的签名链接。中心 GET 只显示确认页，在同源 POST 时重新验证签名、登录关联和一次性随机值。取消确认不会退出任何应用。设置 `LogoutOrigin` 后，中心拒绝无范围的旧注销请求，所有发起端应一起切换。未设置时，原 `LogoutHandler` 和账号级注销顺序保持不变。管理员入口 `LogoutAccount` 仍按原顺序执行。

浏览器退出前，中心核实目标绑定的登记快照与当前能力。无法归属的旧绑定、未声明能力的目标均阻止退出，不自动升级为账号全端。模式三通知将 `logoutScope`、应用、主体、中心登录关联和授权期限一起签名。中心仅清理匹配的绑定，其他浏览器的关联仍可接收通知。不同域的 Cookie 可能继续存在，应用下次校验时拒绝已撤销的终端。

显式范围使用严格投递。失败时查看 `OnLogoutResult` 中的 `Scope`、`Stage`、`CenterRevoked` 和 `Notifications`。若通知失败或投递期间新增了目标，未撤销的中心登录可在原签名链接有效期内重新打开确认页并再次提交。已确认的应用可能再次收到通知，撤销必须幂等。已执行的撤销不回滚。后台不会自动无限重试，多中心实例之间也没有分布式事务保证。

[三站点示例](examples/independent/README_zh.md)演示三个按钮和返回页。[混合部署用例](scoped_logout_test.go)覆盖同账号双浏览器、三类应用、通知重试和旧 Ticket。以上为源码场景，尚未运行。

## 配置与运行边界

- 中心与本地兑换服务的参数名、签名密钥信任规则、防重放存储命名空间、客户端容量限制、授权策略、结果补充逻辑应保持一致。参数名不一致或本地服务未初始化会在客户端配置校验时拒绝；框架不能自动复制另一进程的 Go 函数或验证远端配置一致性。
- 共享认证存储意味着应用处于同一信任范围。应用不应在启动时重写中心注册记录；需要严格隔离应用存储权限时使用 HTTP 模式。
- 本地策略及 `EnrichExchangeResult` 在应用进程执行。直接使用 `ExchangeService` 的钩子接收 Context 和类型化结果。仅旧入口 `SharedStoreServer` 的 HTTP 钩子接收一个合成 POST 请求，包含表单、中心目标 URL 和调用方 Context，不包含原始浏览器 Cookie、网络来源或 HTTP 中间件注入的数据。依赖中心专有资源的钩子须改为访问共同资源，或保持 HTTP 兑换。
- `RequestLimits`、签名和 nonce 校验仍适用；`HTTPClient.Timeout` 与 `MaxResponseBytes` 不作用于本地调用。通过 Context 设置本地调用期限；存储和钩子须遵守 Context。浏览器路径保留请求 Context。
- 本地调用返回原始 Go 错误，供内部诊断；不经过 JSON 编码或 `OnHTTPError`。`BrowserClient` 的错误响应仍使用既有固定消息，不应自行把原始错误写到页面。
- 策略、证明或回调归属检查失败不会消费凭证；nonce 可能已被占用。凭证消费后补充钩子失败不会恢复凭证，浏览器 state 也不会恢复，应重新发起登录。
- 原子存储可跨实例一次性消费；普通存储保持既有 Get/Delete 回退，锁只覆盖当前实例。跨进程并发消费优先使用提供原子能力的 Redis 适配器。

## 验证状态

[独立会话用例](independent_test.go)覆盖账号映射失败、同账号多次登录、错误注销地址、中心撤销与登录响应交错及普通存储副本。另有[三站点 Gin 流程用例](examples/independent/main_test.go)覆盖登录表单、PKCE、单应用退出和账号注销。

新增共享存储回归及浏览器闭环测试源码覆盖独立签发／消费实例、Ticket 与 Code、普通／原子存储、PKCE、授权缩减、请求拒绝、nonce、容量、取消、失败后生命周期、两个域名复用中心登录以及统一退出。测试使用内存和受控传输，不监听端口或连接真实 Redis。

本轮只做静态检查，未运行构建、测试、示例或服务。用户可运行：

```powershell
go test ./sso/... -run 'TestScopedLogout|TestIndependent|TestSharedStore|TestManagedStore|ExampleClientApp_sharedStore' -count=1
go test ./sso/... -count=1
```

共享内存用例不能证明真实 Redis、跨进程部署或网络退出通知已验收；这些仍需在实际环境验证。
