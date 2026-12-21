# 三种 SSO 部署方式

[English](DEPLOYMENT_MODES.md)

SSO 独立管理应用注册、授权、凭证兑换和跨应用退出。中心与子应用自行选择身份源和会话实现，可以复用公共组件，无需初始化 DToken Auth 或注册根包实例。Java Sa-Token 仅供流程设计参考，不承诺接口或协议兼容。

| 部署模式 | 身份传递 | 会话与退出 | 当前接入 |
| --- | --- | --- | --- |
| 一、同主域名、同存储 | 子域共享 Cookie，直接校验同一会话，无需 Ticket | 共享会话撤销后，各应用再次校验时失效 | `HTTPOptions.Sessions` 和 `DeploymentConfig.NewBrowserClient` |
| 二、不同主域名、同存储 | 应用通过共享协议存储本地兑换一次性 Ticket | 各域单独写 Cookie，轻量后端共用一个 Token | 使用 `DeploymentSharedStore`，见[三站点示例](examples/sharedstore/README_zh.md) |
| 三、不同主域名、不同存储 | 重定向携带一次性 Ticket，应用向中心发起 HTTP 兑换 | 各应用独立建立会话，通过注销通知联动 | `DeploymentHTTP` 自动建立独立会话，见[三站点示例](examples/independent/README_zh.md) |

同存储指共享逻辑认证数据，包括兼容的命名空间、键前缀和编码。连接同一 Redis 实例或仅共享 Ticket 数据都不足以共享登录态。模式一还要求 Cookie 的 Domain、Path 等属性允许共享。若同主域名下的认证存储相互隔离，也可以采用模式三的 HTTP 兑换流程。

部署方式与凭证类型（`ModeTicket`、`ModeOAuth2`、`ModeSharedToken`、`ModeRemoteSession`）分别配置。`DeploymentConfig.Validate()` 仅检查配置，不会自动挂载处理器。

## 模式一的共享会话

[双子域 Gin 示例](examples/sharedcookie/README_zh.md)包含完整表单和业务路由。下面的 `loginPage` 和 `showOrders` 由应用提供，`authenticate` 的签名为 `func(context.Context, string, string) (string, error)`。验证通过返回可信登录 ID，凭据不符返回空 ID 和 nil，业务服务异常返回错误。

中心和应用共享 Cookie 名称、父域和路径。仅在所有子域可信时使用，路径应覆盖授权、注销和业务页面。保留应用请求密钥 `requestKey` 和[防重放](REPLAY_PROTECTION_zh.md)，Cookie 签名密钥留空。

### 使用 DToken Auth 管理登录

下面的 `server` 负责 SSO 协议，`auth` 负责登录、校验和终端管理。单进程可共用一个实例。分进程部署时，各站点分别构建实例，使用同一逻辑存储、`AuthType`、`KeyPrefix`、编解码和活跃策略。每个应用使用本地构造结果的 `opts.Cookie` 和 `opts.Sessions`。构造时固定使用当时的 Manager，调用方在停止服务并排空请求后关闭 Auth。

- 使用专用的 `AuthType`。该体系内的有效 UUID v4 Token 都能用于共享登录。中心为每次新登录生成独立 UUID，即使开启 `IsShare` 也不会复用另一浏览器的 Token。并发限制、终端数上限和账号封禁由引擎处理。
- 内置登录表单先校验凭据和应用授权，再调用引擎登录。拒绝授权不会让其他浏览器下线。授权随机值一经消费，重试需从应用重新发起登录。
- 设置 `AutoRenew(false)`，也不要单独为共享 Token 手动续期。Cookie 默认两小时，若引擎设置了更短的有效期则按较短者签发。关闭不活跃检查时，普通鉴权通过 `GetLoginID` 读取一次主记录，无需解析完整 Token 信息。启用不活跃检查后还会读取并维护活跃时间。

```go
cookie := sso.DefaultCookieOptions()
cookie.Domain, cookie.Secure = "example.com", true
const appOrigin = "https://alpha.example.com"

auth, err := dtoken.NewBuilder().AuthType("company").Storage(store).AutoRenew(false).BuildInstance()
if err != nil {
    return err
}
defer auth.Close()

opts, err := sso.NewSharedCookieAuthOptions(auth, cookie)
if err != nil {
    return err
}
opts.LoginPageURL, opts.LogoutOrigin = "/login", "https://center.example.com"
sessions, replay := opts.Sessions, opts.ReplayProtection
opts.Clients["alpha"] = sso.Client{
    SharedCookie: true, AllowOrigins: []string{appOrigin}, SecretKey: requestKey,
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
    Deployment: sso.DeploymentSharedCookie, Cookie: opts.Cookie, Sessions: sessions,
    Client: sso.ClientConfig{
        ClientID: "alpha", ServerURL: "https://center.example.com",
        CheckSign: true, SecretKey: requestKey, ReplayProtection: replay,
    },
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{Origin: appOrigin})
if err != nil {
    return err
}
appRouter := gin.New()
appRouter.GET("/orders", browser.SharedSessionHandler(showOrders))
appRouter.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
```

1. `SharedSessionHandler` 在有共享会话时调用 `showOrders(c *gin.Context, loginID string)`，由应用检查资源权限。未登录时，`BeginLogin` 将配置的 `Origin` 与原路径、查询串拼接成 `redirect`，随签名授权请求发送给中心。请勿在 URL 中放置敏感数据。存储故障直接报错。自定义流程可使用 `ResolveSessionCookie` 和 `BeginLogin`。
2. 中心登录页将中心授权地址 `back` 通过转义后的隐藏字段原样传回。同源 POST 仅提交 `name`、`pwd`、`back` 三个表单字段，使用 `application/x-www-form-urlencoded`，字段名随 `ParamNames` 调整。登录和退出页面应允许浏览器发送同源 Origin，可设置 `Referrer-Policy: same-origin`。提交处理器校验来源、大小、授权地址、配置的签名及应用登记的返回来源，再调用业务验证并创建会话。已有中心会话时直接恢复授权。使用自定义登录处理器时改由应用调用 `sessions.Create` ，将原始 `session.Token` 写入共享 HttpOnly Cookie，期限不超过会话期限。`SetLoginIDCookie` 只用于签名格式。启用 `Sessions` 时保持 `LoginIDResolver` 和 `CenterLogout` 为空。
3. 中心校验返回地址是否属于当前应用的 `AllowOrigins`、共享 Cookie 能否覆盖该地址，并执行防重放检查和授权策略。内置登录处理器在提交密码的同一次 POST 中完成授权，成功后用一个 303 响应写入共享 Cookie 并直接返回原业务页面，保留路径和查询串。浏览器无需再次访问 `/sso/authorize`。若提交时已有有效会话，中心复用该会话且不重写 Cookie。应用收到请求后从共享存储校验登录态。整个流程无需临时 Cookie、浏览器 state、登录回调、Ticket、PKCE 或子会话。直接读取共享会话不会触发中心授权策略。
4. 应用同源 POST 发起退出，中心通过 `LogoutOrigin` 校验同源确认表单，按 `RevokeSessionToken` 撤销当前 Token并清除 Cookie。当前浏览器的全部子域下次查询时都会失效，其他浏览器不受影响。模式一不提供单应用或账号全端退出。

### 使用轻量跨语言存储

需要按 UUID 摘要直接读取纯文本 LoginID 时，省略 Auth 构建，将上面的构造调用换成 `sso.NewCenterOptions(sso.SessionBackendOptions{Storage: store, Namespace: "company"}, cookie)`。分进程的应用用相同存储和命名空间创建 `NewSharedCookieBackend`。每次验证只需一次 GET，存储 TTL 控制过期，无引擎终端数量限制。两种后端的存储格式不同，切换时统一更新中心和应用并重新登录。详见[跨语言接入协议](CROSS_LANGUAGE_PROTOCOL_zh.md)。

### 模式一的异常处理

- 受保护页面缺少共享 Cookie、Cookie 无效或过期、会话不存在或已撤销时，`RequireLogin` 和 `SharedSessionHandler` 自动跳转到认证中心。中心也未登录时显示登录页，认证成功后返回原页面。存储故障直接报错。
- 应用未找到有效会话时，自动授权请求附带 `sharedCookieMiss=1`，不传递 Cookie 值。中心确认登录有效并授权后允许首次返回，若 5 秒内同一会话再次为同一应用和完整返回地址触发该流程，中心返回 409（`ErrSharedLoginLoop`）并保留共享 Cookie。同时打开多个相同页面也可能触发此限制，稍后重新访问即可。若持续出现，请核对各站点的 Cookie 配置、共享存储和会话命名空间。主动调用 `BeginLogin` 不触发此限制。
- 短期跳转记录使用中心的防重放存储，未启用防重放时使用 SSO Server 的协议存储。多实例部署时，各中心副本应共用相应存储和键前缀。
- 原业务地址会嵌入授权请求。中心的 `HTTPOptions.RequestLimits.MaxQueryBytes` 默认限制整个编码后的查询串为 8 KiB，包括签名及防重放参数。超限返回 413，不会截断业务参数。可缩短原链接，或按需调整中心及网关的[请求大小限制](REQUEST_LIMITS_zh.md)。
- 启用防重放时，默认请求有效窗口为 5 分钟，从发起授权时开始计算。登录表单过期后，中心返回 401，用户需从原应用重新发起登录，旧表单不会创建会话。

## 模式二：共享存储兑换

### 自动管理本域终端

[三个主域的 Gin 示例](examples/sharedstore/README_zh.md)使用同一份认证数据和同一份协议数据。两类数据可以使用不同的存储实例。中心通过 `HTTPOptions.Sessions` 读取登录会话，在构造中心前将应用登记为 `SharedStore: true`。应用只读取登记，使用相同的认证命名空间、协议键前缀、编解码、签名规则、授权策略和防重放配置。

**引擎接入**。示例使用 `opts, err := sso.NewSharedStoreAuthOptions(auth, sso.CookieOptions{Secure: true})`。构建专用 Auth 并设置 `AutoRenew(false)`，检查错误后将 `opts.Sessions` 交给互信应用。分进程部署须共享认证存储、`AuthType`、`KeyPrefix`、编解码和活跃策略。应用通过只读视图复用中心 Token，未开启不活跃检查时，日常身份校验只读一次主记录。兑换时还会核对中心登录，通过 `Manager.GetTokenTTLDuration` 按存储返回的时间精度限制本域 Cookie 期限。单应用退出只清本域 Cookie，浏览器退出由中心撤销该终端。切换后端需统一更新各站点并重新登录。

纯模式二可用 `NewSharedStoreCenterOptions` 启用轻量会话。以下示例复用中心的 `opts.Sessions`。分进程时，应用用相同认证存储和命名空间创建 `NewSharedStoreBackend`，并为本地兑换配置共享的防重放存储。`peer` 是连接共享协议存储的 `sso.Server`。仅在所有应用彼此信任时使用轻量模式。

```go
opts, err := sso.NewSharedStoreCenterOptions(
    sso.SessionBackendOptions{Storage: store, Namespace: "company"},
    sso.CookieOptions{Secure: true},
)
if err != nil {
    return err
}
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    SharedStore: true, RequirePKCE: true, SecretKey: requestKey,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
}

exchangeOptions := sso.DefaultExchangeOptions()
exchangeOptions.ReplayProtection = opts.ReplayProtection
exchange, err := sso.NewExchangeService(peer, exchangeOptions)
if err != nil {
    return err
}
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedStore, Sessions: opts.Sessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", Secure: true},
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
```

- 子系统通过 `BeginLogin` 跳转中心。首次登录时，中心校验密码后在同一次 POST 中完成授权，直接以 303 跳回应用。已有中心会话时，授权接口直接签发 Ticket。回调 URL 只携带一次性 Ticket 和 state。
- 登录直跳时，`AuthorizationExtra` 接收授权 GET 的请求视图。中心保留登录请求中的语言、租户等业务请求头，移除表单、原始 Cookie 和 HTTP 认证头，仅附上已验证的中心会话 Cookie。
- 中心为本次浏览器登录生成一个 UUID v4。各站点将同一个 UUID 写入各自的本域 HttpOnly Cookie。会话 Cookie 的 `Domain` 和签名密钥留空，保留应用签名密钥和独立的 `StateCookie.SecretKey`。轻量票据使用 `st2.` 前缀，协议存储只保存票据摘要和包含加密 UUID 的短期记录。
- `CompleteLogin` 校验 state，在本地通过共享存储消费 Ticket，核对客户端、回调、PKCE、授权策略、防重放和中心会话。兑换失败不会转用 HTTP。应用只写本域 Cookie，不创建子会话。后续调用 `RequireLogin()`、`SharedSessionHandler`、`ResolveLoginID` 或 `ResolveSession` 均只需一次 GET。业务权限由应用判断。
- 查询托管 Ticket 时，`Introspect` 和 `UserInfo` 会复查原中心会话。即使 Ticket 本身尚未到期，中心登录过期后也会分别返回 `active=false` 和 HTTP 401。存储故障按服务端错误处理。底层 `Server.ValidateTicket` 只检查协议记录、有效期及撤销标记，不能单独确认中心仍处于登录状态。
- 单应用退出仅清除本域 Cookie，建议返回公开页面 `/signed-out`。再次访问受保护页面时会自动登录。浏览器退出经中心确认后删除共享映射并作废待兑换的 Ticket。其他域残留的 Cookie 随即失去认证能力，同账号其他浏览器保持在线。

#### 轻量模式二的跨语言会话查询

`H(x)` 表示对 UTF-8 原文计算 SHA-256 并转为小写十六进制。Token 为带连字符的小写 UUID v4。中心与各应用按同一规则查询下面的键。

```text
dtoken:sso:store:v3:{Namespace}:token:{H(Token)} -> LoginID
```

值为非空 UTF-8 登录 ID，保留前导零。缺失或过期视为未登录，存储错误或数据损坏时停止请求。日常鉴权无需 SDK、JSON 反序列化、额外 TTL 查询或中心 HTTP 请求。

每次浏览器登录只有一条长期会话映射，默认有效期两小时。应用 Cookie 期限受中心剩余 TTL 和应用配置共同限制。查询不续期，`SessionInfo.ExpiresAt` 返回零值。Ticket 有效期只限制兑换。

**仅适用于彼此信任的应用。** 持有任一站点的 Token 即可使用同一登录身份。应用 Cookie 到期或被清除后，共享 Token 在中心撤销或过期前仍然有效。需要按应用独立撤销、隔离令牌或强制缩短单个应用的服务端有效期时，请使用完整会话后端。

从轻量模式二 v1 或 v2 升级时，中心和所有应用一起切换到 v3，重新发起登录。旧会话和未兑换票据按原 TTL 过期。不要混用不同版本。

需要账号全端退出或混合部署时，继续使用 `NewSessionBackend` 与签名 Cookie。切换到轻量后端时同步更新中心和全部应用，移除账号退出路由，重新发起未完成的登录并让用户重新登录。自定义后端须实现 `CenterSessionResolver`，按每次登录独立的 `CenterSessionID` 返回相同 ID、主体及期限，令牌字段留空。子会话创建和读取须保留 `SessionGrant`。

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

### 模式三接入 DToken Auth

中心和每个应用分别使用独立存储和专用 Auth，均设置 `AutoRenew(false)`。中心调用 `sso.NewIndependentAuthOptions(centerAuth, cookie)`。应用调用 `sso.NewIndependentAuthBackend(localAuth, app.ClientID)`，检查错误后将后端赋给 `ApplicationOptions.Sessions`。会话 Cookie 仅限本域，不设置签名密钥，保留应用签名、state Cookie 密钥和 PKCE。调用方在排空请求后关闭各自的 Auth。见[完整示例](examples/independent/main.go)。

- 兑换后先执行可选的 `MapLoginID`，再用本地账号和新的 UUID 在本地引擎登录。有效期受中心授权、本域 Cookie 和本地引擎期限共同限制。中心复查剩余期限时保留存储的时间精度，查询耗时计入有效期。
- 日常校验读取本地授权关联和引擎登录主记录。关闭不活跃检查且存储支持 `CompareAndSwapBytes` 时共两次 GET，普通存储还需读取撤销标记。整个过程不访问中心。各应用副本须共享本应用的存储和命名空间，保证索引及撤销标记保留到期。
- 签名注销通知先记录撤销标记，再按应用、中心账号和中心登录关联定位本地账号及终端，调用 `LogoutByDeviceAndDeviceID`。单应用退出只注销当前 Token。为覆盖同一次中心登录产生的多个终端，账号索引保留至授权注销或到期，残留关联记录随 TTL 清理。
- 跨站退出需走 SSO 注销流程。直接在中心引擎退出、踢下线、顶替、封禁或超时均不会向独立应用发送通知。已有本地登录按本地策略和授权期限失效。切换后端需重新登录。

### 纯模式三的 UUID 接入

中心用 `NewIndependentCenterOptions`，应用用 `Application{Deployment: DeploymentHTTP}` 和 `Application.NewBrowserClient`。中心和应用的会话 Cookie 均留空 `Domain`、`SecretKey` 和 `VerificationKey`。应用省略 `Sessions` 时自动使用 `NewIndependentBackend`，默认命名空间为应用 ID。保留协议签名、临时状态 Cookie 密钥、PKCE 和防重放。参见[初始化代码](CONFIGURATION_zh.md)和[跨语言接入](CROSS_LANGUAGE_PROTOCOL_zh.md)。

内置登录 POST 在验证密码后完成授权，用同一个 303 响应写入中心 Cookie 并跳到应用回调。已有有效中心会话时直接复用。应用向中心发送签名 POST 兑换 Ticket，再生成自己的 UUID。各域令牌不同，均不自动续期。新中心保留账号版本以支持账号全端注销，应用仅保存本地身份、中心主体、登录关联和期限。

| 应用存储 | 有效会话的日常鉴权 | 收到签名注销通知 |
| --- | --- | --- |
| 支持 `CompareAndSwapBytes` 的 Redis 或内存实现 | 一次 GET 读取精简会话 | 先写撤销标记，再按关联索引删除本次登录的全部本地令牌。条件写冲突时重读索引 |
| 普通存储 | 两次 GET，第二次检查撤销标记 | 持久化撤销标记，旧会话到期清理 |

同一应用各副本须共享存储、命名空间、后端版本和条件写能力。索引与撤销标记不能提前淘汰。单应用退出或替换本地 UUID 时先删除旧令牌，再从关联索引移除对应摘要。条件写冲突时重读索引，保留其他有效终端，最后一个终端移除后删除索引。

模式三的 `LogoutHandler(nil, true, returnTo)` 默认退出当前浏览器，签名 Cookie 与 UUID 的行为一致。使用 `Application.Registration()` 时，接入通知处理器后将返回的登记项设为 `registration.BrowserLogout = true`。账号全端退出请使用 `ScopedLogoutHandler(sso.LogoutScopeAccount, returnTo)`。

切换 Cookie 格式或存储能力时，先在旧部署完成注销或等待旧会话过期，排空在途兑换，再统一切换同一站点的副本并重新登录。混合中心继续用 `NewCenterOptions` 和签名 Cookie。应用显式设置 `Cookie.SecretKey` 时沿用完整会话后端，也可注入自定义后端。

### 独立会话的底层配置

[三站点 Gin 示例](examples/independent/README_zh.md)使用一个登录中心和两个存储隔离的应用。应用只持有自己的密钥、会话、浏览器状态和防重放数据。生产环境应通过可信 HTTPS 访问中心和回调端点，校验证书并保持各站时钟同步。

1. 中心在 `HTTPOptions.Sessions` 配置内置中心后端或实现 `CenterSessionResolver` 的自定义后端，开启 `CheckSign` 和 `EnableSLO`。在应用登记中设置 `IndependentCallbackURL`，精确指定注销地址。登录回调仍由 `RedirectURIs` 指定。应用的登录和注销回调使用不同路径。
2. 应用通过 `DeploymentConfig.NewBrowserClient` 选择 `DeploymentHTTP`，提供本域 Cookie 和独立会话后端。下方代码展示签名 Cookie 配置。`NewSessionBackend` 已支持 `GrantRevoker`。自定义实现须持久保存撤销标记，使 `Create` 和 `Resolve` 都拒绝已撤销的关联，且本应用各副本共享该状态。不要配置本地兑换服务。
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

混合部署使用 `NewSessionBackend` 和签名 Cookie 维护跨模式关联。三种模式均可发起浏览器退出，中心通过自己的 Cookie 确认用户。

| 应用传给 `ScopedLogoutHandler` 的范围 | 影响 |
| --- | --- |
| `LogoutScopeApplication` | 轻量模式二仅清除本域 Cookie。完整模式二和模式三撤销本应用终端。模式一返回 409 |
| `LogoutScopeBrowser` | 撤销这次中心登录、关联 Ticket 和各应用对应终端，保留同账号其他登录 |
| `LogoutScopeAccount` | 完整模式二和模式三可发起，撤销中心账号会话、账号 SSO 凭证和所有登记的关联终端 |

这里的浏览器指一次中心登录生命周期。清空 Cookie 后重新登录会建立新的关联。轻量模式二撤销共享令牌，模式三按签名通知撤销本地会话，完整模式二通过 `browser.ResolveSession` 或 `SharedSessionHandler` 复查中心会话。

混合部署的中心使用 `DefaultHTTPOptions()`，配置 `Sessions`、签名 Cookie、`CheckSign`、`EnableSLO` 及 `ReplayProtection`。将 `LogoutOrigin` 设为中心公开来源，包含协议和非默认端口，不带路径或尾斜线。应用也要启用签名和防重放。中心会话后端须为每次登录提供独立且稳定的 `CenterSessionID`，并支持按 Token 和账号撤销。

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

仅在独立应用已接入按关联撤销的通知处理器后声明 `BrowserLogout: true`。模式一、二沿用各自的登录登记。非空的全局退出返回路径会与应用来源拼接，中心按 `LogoutRedirectURI` 精确匹配。留空则由中心返回 JSON。落地页应公开，避免退出后立即触发登录。

```go
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, "/done"))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, "/done"))
```

应用同源 POST 生成绑定发起登录的签名链接。中心 GET 只显示确认页，在同源 POST 时重新验证签名、登录关联和一次性随机值。取消确认不会退出任何应用。设置 `LogoutOrigin` 后，中心拒绝无范围的旧注销请求，所有发起端应一起切换。模式一退出必须配置 `LogoutOrigin`，不接受旧账号退出请求。管理员入口 `LogoutAccount` 仅适用于支持账号撤销的后端。

浏览器退出前，中心核实目标绑定的登记快照与当前能力。无法归属的旧绑定、未声明能力的目标均阻止退出，不自动升级为账号全端。模式三通知将 `logoutScope`、应用、主体、中心登录关联和授权期限一起签名。中心仅清理匹配的绑定，其他浏览器的关联仍可接收通知。不同域的 Cookie 可能继续存在，应用下次校验时拒绝已撤销的终端。

显式范围使用严格投递。失败时查看 `OnLogoutResult` 中的 `Scope`、`Stage`、`CenterRevoked` 和 `Notifications`。中心登录仍有效时，可以重新打开有效的原签名链接。链接过期后，也可从收到过投递尝试的模式三应用重新发起登录。中心读取到重试标记后会显示原范围的新确认页，用户提交同源 POST 后才会再次通知。退出完成后重新登录即可。已执行的撤销不回滚，回调须幂等。[重试机制](LOGOUT_RELIABILITY_zh.md)说明了存储和并发边界。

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
