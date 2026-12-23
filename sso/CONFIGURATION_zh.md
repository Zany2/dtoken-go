# SSO 配置与启动校验

[English](CONFIGURATION.md)

`ClientConfig.SharedStoreServer` 可显式启用 Ticket／Code 的共享存储兑换；`UseHTTPCheck=true` 强制 HTTP。未配置本地服务时保持历史 HTTP 行为。校验包含本地服务初始化状态、凭证模式及参数名一致性，不探测共享 Redis，详见[部署方式](DEPLOYMENT_MODES_zh.md)。

中心 HTTP 失败统一使用固定公开消息，并通过可选 `OnHTTPError` 观察钩子保留私有诊断。六个端点的状态兼容性及回调规则见 [HTTP 错误与诊断](HTTP_ERRORS_zh.md)。

应用组装时优先使用带校验的构造入口，让配置错误在 HTTP 监听前返回。这些检查只在本地进行，不访问认证中心、不探测存储可用性，也不验证两端密钥是否一致。

## 托管应用初始化

下面以模式三为例。三段代码可以合成一个 Go 文件，已标记供仓库文档编译工具检查。实际部署时，中心和应用分别调用自己的挂载函数，检查返回错误后再启动 Gin。两端从可信配置读取相同的应用登记信息和签名密钥，临时登录状态 Cookie 用独立密钥。中心和应用分别签发本域 UUID 会话 Cookie。

<!-- dtoken-compile: sso-managed -->
```go
package main

import (
	"github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

const centerURL = "https://login.example.com"

// orders defines the settings shared by the two sites. orders 定义两端一致的应用配置。
func orders(signingKey string) sso.Application {
	return sso.Application{
		Deployment:        sso.DeploymentHTTP,
		ClientID:          "orders",
		SecretKey:         signingKey,
		CallbackURL:       "https://orders.example.org/sso/callback",
		LogoutCallbackURL: "https://orders.example.org/sso/notify",
	}
}
```

**中心端**使用 `sso.NewServer(sso.WithStorage(protocolStore))` 创建协议核心，由宿主在请求排空后关闭。传入的 `centerStore` 保存中心会话和防重放记录。`Registration` 只构造配置，`NewHTTPServerChecked` 负责写入。此处声明 `BrowserLogout` 是因为下方应用会接收按中心登录关联的签名通知。

<!-- dtoken-compile: sso-managed -->
```go
// mountCenter registers the application and the center's Gin routes. mountCenter 登记应用并挂载中心 Gin 路由。
func mountCenter(router *gin.Engine, server *sso.Server, centerStore contract.Storage,
	signingKey string, loginPage gin.HandlerFunc, authenticate sso.CenterLoginFunc) error {
	opts, err := sso.NewIndependentCenterOptions(
		sso.SessionBackendOptions{Storage: centerStore, Namespace: "company"},
		sso.CookieOptions{Secure: true},
	)
	if err != nil {
		return err
	}
	opts.LoginPageURL, opts.LogoutOrigin = "/login", centerURL

	app := orders(signingKey)
	registration, err := app.Registration()
	if err != nil {
		return err
	}
	registration.BrowserLogout = true
	opts.Clients[app.ClientID] = registration

	center, err := sso.NewHTTPServerChecked(server, opts)
	if err != nil {
		return err
	}
	return center.RegisterWithLogin(router, centerURL, loginPage, authenticate)
}
```

`loginPage` 读取并通过 HTML 模板转义查询参数 `back`。同源表单以 `application/x-www-form-urlencoded` 提交至 `POST /login`，正文仅包含各一个 `name`、`pwd` 和隐藏字段 `back`。`authenticate` 在验证成功时返回中心账号 ID，凭据不符时返回空 ID 和 nil，服务故障时返回错误。

**应用端**使用自己的 `appStore` 保存会话、浏览器状态和防重放记录。登录回调与注销通知由 `RegisterRoutes` 自动挂载。退出操作由同源 POST 表单发起，登录和退出路由均放在 `RequireLogin` 之外。

<!-- dtoken-compile: sso-managed -->
```go
// mountOrders attaches the independent application to its own Gin engine. mountOrders 在独立应用自己的 Gin 引擎上挂载路由。
func mountOrders(router *gin.Engine, appStore contract.Storage, signingKey, stateKey string) error {
	browser, err := orders(signingKey).NewBrowserClient(sso.ApplicationOptions{
		ServerURL:   centerURL,
		Storage:     appStore,
		Cookie:      sso.CookieOptions{Secure: true},
		StateCookie: sso.CookieOptions{SecretKey: stateKey, Secure: true},
	})
	if err != nil {
		return err
	}
	if err := browser.RegisterRoutes(router, sso.BrowserRoutes{
		ApplicationLogout: "/leave", ApplicationReturnTo: "/signed-out",
		BrowserLogout: "/browser-logout", AccountLogout: "/logout",
	}); err != nil {
		return err
	}

	router.GET("/signed-out", func(c *gin.Context) { c.String(200, "Signed out") })
	router.GET("/", browser.RequireLogin(), func(c *gin.Context) {
		c.JSON(200, gin.H{"loginId": sso.CurrentLoginID(c)})
	})
	return nil
}

// main leaves storage, keys, authentication and listeners to the host. main 由宿主提供存储、密钥、身份验证和监听服务。
func main() {}
```

需要直接运行时，使用[模式三完整示例](examples/independent/README_zh.md)，其中包含登录页、身份映射和两个应用。

| 部署选择 | 需要提供的配置 | 完整示例 |
| --- | --- | --- |
| `DeploymentSharedCookie` | 共享中心的 `Sessions` 和父域 Cookie，配置 `Origin`，无需 `CallbackURL`、`StateCookie` 或注销通知地址 | [模式一](examples/sharedcookie/main.go) |
| `DeploymentSharedStore` | 共享中心会话，提供连接共享协议存储的 `ExchangeService` 和本域 Cookie，省略注销通知地址。兑换端单独配置防重放 | [模式二](examples/sharedstore/main.go) |
| `DeploymentHTTP` | 提供同应用来源的注销通知地址和本域 Cookie。默认以 `ClientID` 为命名空间创建独立会话，也可传入支持 `GrantRevoker` 的 `Sessions` | [模式三](examples/independent/main.go) |

纯模式一设置 `Cookie.Domain`，留空 `Cookie.SecretKey` 和 `Cookie.VerificationKey`。使用 `NewSharedCookieAuthOptions` 时传入专用、关闭自动续期的 Auth，应用使用 `opts.Sessions` 和 `opts.Cookie`。轻量跨语言方案使用 `NewCenterOptions` 和 `NewSharedCookieBackend`。保留 `Application.SecretKey` 用于协议签名。中心设置 `LogoutOrigin`，应用只挂载 `BrowserLogout`。混合部署需配置 Cookie 签名密钥并使用 `NewSessionBackend`。

模式二复用引擎时用 `NewSharedStoreAuthOptions(auth, cookie)`，应用传入 `opts.Sessions`。轻量模式二用 `NewSharedStoreCenterOptions` 创建中心。应用可复用 `opts.Sessions` 或用相同的认证存储与 `Namespace` 创建 `NewSharedStoreBackend`。中心及应用的会话 Cookie 均留空 `Domain`、`SecretKey` 和 `VerificationKey`，生产环境启用 `Secure`。保留 `Application.SecretKey` 和 `StateCookie.SecretKey`，本地兑换必须启用签名和防重放。只配置 `ApplicationLogout` 和 `BrowserLogout`。见[模式二的一次 GET 与迁移说明](DEPLOYMENT_MODES_zh.md#轻量模式二的跨语言会话查询)。

模式三中心用 `NewIndependentAuthOptions(centerAuth, cookie)`，应用用 `NewIndependentAuthBackend(localAuth, app.ClientID)` 创建 `ApplicationOptions.Sessions`。中心和每个应用各自使用专用的 `AuthType` 和独立存储。所有 Auth 接入均设置 `AutoRenew(false)`，不要手动续期或复用旧 UUID。调用方负责在排空请求后关闭实例。

模式一沿用中心的共享 Cookie 名称。模式二、三省略 `Cookie.Name` 时，默认名称为 `dtoken_sso_app_` 加上 `ClientID` 的 SHA-256 十六进制摘要。同一应用的多个实例使用相同名称。升级后，原来使用默认名称 `dtoken_sso` 的本域终端需重新走一次登录流程。显式名称保持不变，混合部署时请确保本域和父域 Cookie 不重名。

中心默认用会话存储保存防重放记录。模式一的 `ApplicationOptions.Storage` 仅用于防重放，可以复用共享存储。模式二、三的 `Storage` 还保存浏览器状态，模式三默认也用于本地会话。存储由调用方管理。模式二、三自动启用 S256 PKCE。需要多个登录回调、自定义参数、密钥轮换或独立防重放存储时，可直接使用 `HTTPOptions`、`Client` 和 `DeploymentConfig`。

## Gin 路由快捷接入

在启动监听前调用一次快捷入口，传入 `*gin.Engine`。入口会先检查静态路径、解码后重复的路由和已注册的同方法路径冲突，失败时返回配置错误。需要使用路由组、自定义处理器或反向代理改写路径时，可沿用 `center.Register(group)`、`center.LoginHandler` 和应用的单个处理器。同一路由只挂载一次。

- `center.RegisterWithLogin` 挂载六个协议端点和同源登录页的 GET、POST。协议端点相对中心地址拼接，登录页使用 `LoginPageURL` 的完整路径。例如，中心地址为 `https://login.example.com/gateway` 时，默认授权路径为 `/gateway/sso/authorize`。登录页若在同一前缀下，需设置 `LoginPageURL = "/gateway/login"`。表单提交到该路径，业务验证函数使用 `CenterLoginFunc` 签名。 配置 `LoadUser` 或非空 `Messages` 后，还会挂载中心消息 POST 端点。
- `browser.RegisterRoutes(router, sso.BrowserRoutes{})` 仅在模式二、三自动挂载登录回调 GET。模式三还会挂载同源注销通知 POST。其他路由按下表显式启用。自动挂载使用绝对静态路径，不能使用根路径、尾斜杠、查询串或通配符。
- `browser.RequireLogin()` 用于受保护的 GET 页面或 GET 路由组。尚未登录时保留原路径和查询参数并跳转中心，登录后通过 `sso.CurrentLoginID(c)` 获取应用身份，未设置时返回空字符串。应用自行检查业务权限。回调、通知、登录和退出路由应放在该中间件之外。

| `BrowserRoutes` 字段 | 方法和用途 | 返回位置 |
| --- | --- | --- |
| `Login` | GET 主动发起登录 | 固定 `LoginReturnTo`，默认 `/` |
| `ApplicationLogout` | POST 仅退出本地终端，限模式二、三 | `ApplicationReturnTo`，默认 `/` |
| `BrowserLogout` | POST 发起当前浏览器退出确认 | `LogoutReturnTo` |
| `AccountLogout` | 使用完整会话后端的模式二、三通过 POST 发起账号全端退出确认 | `LogoutReturnTo` |
| `Messages` | POST 接收[资料推送或自定义消息](MESSAGES_zh.md)，需与登记的 `MessageURL` 对应 | 返回消息处理结果 |

登录和退出落地页都不能指向登录回调，`LoginReturnTo` 也不能指向主动登录入口。注册时按解码后的路径比较，忽略查询串、片段、点路径段和尾斜杠。合法落地页仍保留原始参数。中心协议端点只占用 Gin `Any` 的九种请求方法，同路径已有的 `PROPFIND` 等自定义方法可继续使用。

单应用退出会保留中心登录。若首页 `/` 使用了 `RequireLogin()`，默认跳回首页会立即触发单点登录。建议将 `ApplicationReturnTo` 设为允许匿名访问的页面，如上例中的 `/signed-out`，并将该页面放在登录中间件之外。

退出请求须同源且路径在会话 Cookie 范围内。浏览器或账号退出要求双方启用签名和防重放，中心配置 `LogoutOrigin`。模式三支持浏览器退出时还需声明 `BrowserLogout: true`。非空 `LogoutReturnTo` 与应用来源拼接后须精确匹配中心登记的 `LogoutRedirectURI`，留空由中心返回 JSON。

## 接入入口

配置后的协议参数名同时定义请求中的单值字段。重复值（含 Query／Body 重复）在 nonce 消费前拒绝，凭证操作仅接受所选模式对应的凭证字段。自定义参数名及兼容要求见[请求参数一致性](REQUEST_VALIDATION_zh.md)。

HTTP(S) URL 校验拒绝显式空端口、零端口及超出范围的端口。同源比较统一主机大小写、IP 写法和有效默认端口。模式一匹配登记的应用来源并检查 Cookie 范围，凭证登录回调地址按字符串精确匹配。浏览器状态 Cookie 还会拒绝未知 `SameSite` 值。Origin 请求头约束见[浏览器接入](BROWSER_CLIENT_zh.md)。

| API | 行为 |
| --- | --- |
| `Endpoints.Validate()` / `ParamNames.Validate()` | 补齐省略字段的默认值后检查，不修改传入值 |
| `(*Client).Validate()` | 检查客户端注册元数据，不写入存储 |
| `(*Server).RegisterClientChecked(client)` | 校验元数据后执行已有注册流程 |
| `HTTPOptions.Validate()` | 检查路由、参数、Cookie、签名／防重放及内联客户端，不访问存储 |
| `NewHTTPServerChecked(server, options)` | 先校验全部本地配置，再注册内联客户端，并返回初始化错误 |
| `httpserver.NewChecked(server, options)` | 通过可选门面调用同一构造入口 |
| `ClientConfig.Validate()` / `(*ClientApp).Validate()` | 检查规范化的客户端配置，不发起 HTTP 请求 |
| `NewClientAppChecked(config)` | 校验后创建客户端辅助对象 |
| `DeploymentConfig.Validate()` | 检查部署模式、会话后端能力、Cookie 和客户端配置，不连接远端中心 |
| `DeploymentConfig.NewBrowserClient(options)` | 包含部署校验。模式一检查应用来源，模式二、三检查回调地址、状态 Cookie 和 PKCE。可直接调用，无需提前创建 ClientApp |
| `(*HTTPServer).InitializationError()` | 获取保留的初始化错误，不是健康检查 |

`NewBrowserClient` 和 `NewRemoteAuth` 也会检查完整的 `ClientApp` 配置，包括当前流程尚未使用的端点。组件自身的模式、状态 Cookie、超时和授权范围约束继续有效。

`HTTPOptions.RequestLimits` 和 `ClientConfig.RequestLimits` 的查询串／表单体默认分别为 8 KiB／64 KiB；每个非正字段独立使用默认值，不会禁用限制。入站限制与出站响应的 `MaxResponseBytes` 独立。413 错误、提前解析的表单和代理配置见[HTTP 请求大小限制](REQUEST_LIMITS_zh.md)。

## 启动示例

<!-- dtoken-compile: sso-configuration -->
```go
package main

import (
	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// assembleSSO checks configuration and transfers the server lifetime to the caller on success. assembleSSO 检查配置，成功后由调用方管理 Server 生命周期。
func assembleSSO(resolve sso.LoginIDResolver, exchangeKey, signingKey string) (*sso.Server, *gin.Engine, *sso.ClientApp, error) {
	server := sso.NewServer()
	options := sso.DefaultHTTPOptions()
	options.RequestLimits = sso.RequestLimits{MaxQueryBytes: 8 << 10, MaxBodyBytes: 64 << 10}
	options.LoginIDResolver = resolve
	options.Clients = map[string]sso.Client{
		"orders": {
			ClientSecret: exchangeKey,
			SecretKey:    signingKey,
			RedirectURIs: []string{"https://orders.example.com/sso/callback"},
			Modes:        []sso.Mode{sso.ModeTicket},
			Scopes:       []string{"profile"},
		},
	}
	handler, err := sso.NewHTTPServerChecked(server, options)
	if err != nil {
		_ = server.Close()
		return nil, nil, nil, err
	}

	config := sso.DefaultClientConfig()
	config.RequestLimits = options.RequestLimits
	config.ClientID = "orders"
	config.ClientSecret = exchangeKey
	config.SecretKey = signingKey
	config.ServerURL = "https://login.example.com"
	app, err := sso.NewClientAppChecked(config)
	if err != nil {
		_ = server.Close()
		return nil, nil, nil, err
	}
	return server, handler.Handler(), app, nil
}

// main leaves authentication, secret injection and HTTP listening to the application. main 将身份核验、密钥注入及 HTTP 监听交给应用。
func main() {}
```

部署时使用持久化共享存储；上例使用默认内存存储只是展示组装方式。`ClientSecret` 用于凭证兑换认证，`SecretKey` 用于协议请求签名。客户端独立签名密钥优先于中心默认密钥；相关客户端均使用独立密钥时，不要求中心配置全局默认签名密钥。

应用传入可信身份解析器和托管密钥，构造成功后再挂载返回的 Handler，并在请求排空后关闭返回的 Server。此示例已纳入仓库文档编译检查；该检查不执行 `main`，也不代表身份认证及部署已验证。

## 校验规则

接入[三种托管模式](DEPLOYMENT_MODES_zh.md)时，应用直接调用 `cfg.NewBrowserClient(options)`。用 `SharedSessionHandler` 或 `BeginLogin` 发起登录，仅模式二、三在 Gin 中挂载 `CallbackHandler(nil)`。中心登录页由 `HTTPOptions.LoginPageURL` 指定。模式三在中心开启 `EnableSLO`，在应用配置 `RegisterCallback` 和 `LogoutCallbackURL` 并挂载通知处理器。客户端的 `LoginURL` 和 `EnableSLO` 目前均为预留字段。

- 迁移模式一时，请同步更新认证中心和应用。将 `Application.CallbackURL` 换为 `Application.Origin`，例如 `https://alpha.example.com`。手动装配时，中心用 `Client.AllowOrigins` 代替 `RedirectURIs`，应用配置 `BrowserClientOptions.Origin`。移除 `StateCookie` 和登录回调路由。原路径和查询串会经过中心，避免在 URL 中传递敏感信息。
- 切换到 [UUID v4 格式](CROSS_LANGUAGE_PROTOCOL_zh.md)时，同步更新中心和所有子域的后端、Cookie 配置及 Token 校验规则，移除账号退出路由。旧签名 Cookie 和旧版 64 字符随机 Token 均需重新登录。原有会话键按 TTL 自然过期。
- 模式二、三的登录回调地址须与 `BrowserClientOptions.CallbackURL` 一致，不能包含查询参数或末尾的 `?`。需要恢复的业务路径和参数由 `BeginLogin` 的 `returnTo` 保存。状态 Cookie 设置 `Secure` 后，回调地址必须使用 HTTPS。
- `LoginHandler` 和 `RegisterWithLogin` 均检查中心 Cookie 路径是否覆盖登录页、授权和注销地址。登录处理器还会检查实际 POST 请求的路径，超出范围时返回 HTTP 500，且不执行身份验证或写入 Cookie。登录页为 `/gateway/login`、协议端点位于 `/gateway/sso/` 下时，可设置 `Cookie.Path = "/gateway"`。手动挂载或使用网关时，确保处理器收到的提交路径也在范围内。
- 模式二、三的应用会话 Cookie 路径须覆盖登录回调、受保护页面和退出路由。例如，路径为 `/app` 时可使用 `/app/logout`。`RegisterRoutes` 会拒绝挂载路径范围外的退出路由。手动挂载到 `/logout` 时，终端退出处理器会返回 HTTP 500，保留 Cookie 且不跳转。
- 本地兑换使用 `ExchangeService` 或 `SharedStoreServer` 时，客户端和兑换端的协议参数名必须一致。消息专用字段 `Params.Message` 仅需在 HTTP 消息收发两端匹配。兑换端要求验签时，客户端须开启 `CheckSign` 并配置签名密钥。兑换端启用防重放时，客户端还须配置 `ReplayProtection`。设置 `UseHTTPCheck` 后会跳过未使用的 `SharedStoreServer`，远端配置需通过联调确认。

- 可选 `VerificationKey` 要求同一配置中存在 `SecretKey`。带校验的 HTTP／ClientApp 构造器还要求配置额外密钥时开启签名。客户端独立组不能与中心默认组混用，详见[密钥轮换](SIGNING_ROTATION_zh.md)。额外验签字段不影响 Cookie 签名。

- 六个中心端点（`Authorize`、`Token`、`Introspect`、`UserInfo`、`Revoke`、`Logout`）必须是互异且规范的绝对字面路径。拒绝根路径、尾斜杠、通配符、方法或主机模式、查询串、片段、控制字符、反斜杠、编码后的分隔符及解码后重复路径，允许 `/sso/%61uth` 这类普通转义。配置 `HTTPOptions.Messages` 或 `LoadUser` 后，中心对 `Endpoints.Message` 执行同样的检查并挂载[可选 POST 接收端点](MESSAGES_zh.md)。客户端路由由应用挂载。
- 参数名在补齐默认字段后必须互异、非空且不含空白或控制字符。客户端与中心的自定义路由、参数必须一致；`ServerURL` 中的网关前缀会保留。
- 客户端 ID 非空且不含空白／控制字符；模式必须已实现；每个 scope 是不含空白、逗号的独立非空名称。回调地址必须是无用户信息、无片段的 HTTP(S) 绝对 URL；允许来源只能没有路径或为 `/`，且不能有查询串。`RequirePKCE` 至少需要 Ticket／Code 模式之一；省略模式时仍采用 Ticket。直接使用核心 API 时允许空回调列表，但这不代表允许任意 HTTP 回调。
- 除内置 UUID Cookie 后端外，中心必须提供 `LoginIDResolver` 或已签名中心 Cookie 的密钥（`Cookie.SecretKey`，可回退到 `ServerOptions.SecretKey`）。检查 Cookie 名称、域、路径、安全前缀及 `SameSite=None` 与 `Secure` 的组合。自定义身份解析器不会跳过已有 Cookie 属性的检查。
- 启用签名时，每个内联客户端必须有独立密钥或全局默认密钥。同时启用匿名访问及签名时，需要全局默认密钥，或者显式配置携带独立密钥的内联匿名客户端。匿名白名单在启用匿名访问时检查。静态校验无法枚举外部存储中的既有客户端，请求期间仍执行客户端／密钥检查；只有存储中的匿名密钥不能满足上述静态规则。
- 客户端 `ServerURL` 必须是 HTTP(S) 绝对地址，不含用户信息、查询串、片段、路径空白或反斜杠。防重放必须配合签名及有效的防重放组件。
- 注销通知只对 POST 表单签名。中心登记的 `IndependentCallbackURL` 和启用 `RegisterCallback` 时的 `LogoutCallbackURL` 必须是无查询串的 HTTP(S) 绝对地址，末尾也不能带 `?`。浏览器退出落地页 `LogoutRedirectURI` 仍可包含查询参数。

保留已有默认值规则：路由与参数逐项补齐；客户端响应大小、回调时效、中心通知超时／并发数／重试配置、Cookie 时长继续按已有非正值规则回退。零值配置结构体不会自动启用布尔默认值；需要默认行为时从 `DefaultHTTPOptions()`／`DefaultClientConfig()` 开始配置。Browser 与 RemoteAuth 继续遵循各自文档中的负值规则。

## 错误、兼容与资源所有权

用 `errors.Is(err, sso.ErrSSOConfig)` 识别静态配置错误，用 `errors.As` 读取 `*sso.ConfigurationError` 的 `Field` 和固定 `Reason`。诊断不回显 URL、密钥或注册配置值；适用时保留 `ErrInvalidRedirectURI`、`ErrSignSecretRequired`、`ErrModeUnsupported` 等原有领域分类。每次返回首个错误，内联客户端按键排序检查，保证报告稳定。空核心对象与存储失败仍使用各自错误分类。自定义存储错误可能包含后端详情，公开 HTTP 响应不应直接输出原始初始化错误。

全部内联配置通过检查后才开始写注册记录，校验不会向调用方 map 回填客户端 ID。实际注册仍是非事务性的顺序操作：存储故障可能留下部分注册结果，包含对既有记录的覆盖，不执行回滚。构造失败不会关闭传入的 Server、HTTP 客户端或借用存储，应用继续负责资源清理。

`Handler()` 在初始化失败时返回固定响应为 500 的 Gin 引擎。缺少核心对象或端点配置错误时 `Register(router)` 不注册路由。端点只能使用互异的静态路径，解码后也不能包含 Gin 参数标记 `:` 或 `*`。挂载到已有路由前应排除路径冲突，重复注册会触发 Gin 的 panic。

四个 HTTP／Gin 示例均在监听前检查配置。`config_validation_test.go` 补充了写入前拒绝、资源所有权、旧路由入口、注册检查、诊断、组件接入和签名授权／换票流程的回归源码。执行方式见[测试说明](TESTING_zh.md)。
