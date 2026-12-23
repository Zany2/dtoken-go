# SSO 第一阶段：公共兑换核心与会话契约

已有公共兑换服务、[内置会话后端](README_zh.md#内置会话后端)和[模式一共享会话流程](DEPLOYMENT_MODES_zh.md)。[模式二](examples/sharedstore/README_zh.md)已支持本地兑换和终端关联。[模式三](examples/independent/README_zh.md)支持独立会话关联、账号映射和签名注销，[分范围注销](DEPLOYMENT_MODES_zh.md#分范围注销和混合部署)已提供混合部署用例，见[架构方案](ARCHITECTURE_zh.md)。

## 已可使用的公共兑换服务

`ExchangeService` 借用已有 `Server`，复用其客户端登记和协议存储，不注册客户端、不监听端口，也不关闭外部资源。它执行签名、防重放、客户端凭据、回调、PKCE、授权策略、一次性消费、结果补充和退出回调登记。

HTTP `/sso/token` 与本地兑换复用这套核心规则。HTTP 方法、查询串、请求体解析和响应编码仍留在 HTTP 层。本地入口接受 `url.Values` 形式的规范化协议参数，以保留自定义 `ParamNames`、签名和扩展字段；不会接受免校验标志或客户端自报的可信身份。一般应用通过已有的 `ClientApp.ExchangeTicket` 或 `ExchangeCredential` 调用，不需要自行构造签名参数。

以下为应用侧装配片段。`sharedStore` 是与中心共享协议数据的 `contract.Storage`；前缀、AuthType、密钥、防重放配置和授权策略均须与中心一致。

```go
peer := sso.NewServer(
    sso.WithStorage(sharedStore),
    sso.WithKeyPrefix("company:sso:"),
    sso.WithAuthType("sso"),
)

exchangeOptions := sso.DefaultExchangeOptions()
exchangeOptions.SecretKey = signingKey
exchangeOptions.ReplayProtection = replayProtection
exchangeOptions.AuthorizationPolicy = authorizationPolicy
// EnrichExchangeResult 使用 Context，不依赖 HTTP 请求。
exchangeOptions.EnrichExchangeResult = enrichSessionMetadata
exchange, err := sso.NewExchangeService(peer, exchangeOptions)
if err != nil {
    return err
}

clientConfig := sso.DefaultClientConfig()
clientConfig.ClientID = clientID
clientConfig.ClientSecret = clientSecret
clientConfig.SecretKey = signingKey
clientConfig.ServerURL = centerURL
clientConfig.ReplayProtection = replayProtection
clientConfig.ExchangeService = exchange
// 统一退出仍需登记回调并挂载实际撤销本地会话的通知处理器。
clientConfig.RegisterCallback = true
clientConfig.LogoutCallbackURL = logoutCallbackURL
clientApp, err := sso.NewClientAppChecked(clientConfig)
if err != nil {
    return err
}
// 将 clientApp 传入现有 BrowserClient，仍使用原有业务登录和退出钩子。
```

中心的客户端登记由中心管理，本地兑换构造器只读取现有记录。`ServerURL` 仍用于浏览器授权和退出；`Introspect`、`UserInfo`、`Revoke` 仍通过 HTTP。共享协议存储本身不等于共享 Auth 账号会话，模式二仍需要应用接入共享认证会话。

应用结束时按既有所有权规则释放 `peer` 及存储；`ExchangeService` 没有需要单独关闭的资源。构造后不要并发修改配置所引用的依赖。

## 兼容与冲突规则

| 配置 | 行为 |
| --- | --- |
| 没有本地服务 | 保持原有 HTTP 兑换 |
| `SharedStoreServer` 且 `UseHTTPCheck=false` | 旧本地兼容入口，保留合成 HTTP 请求及旧钩子的请求信息 |
| `SharedStoreServer` 且 `UseHTTPCheck=true` | 保持原有强制 HTTP 语义 |
| `ExchangeService` | 直接调用公共核心，不创建 HTTP 请求 |
| `ExchangeService` 同时配置旧本地入口或 `UseHTTPCheck=true` | 配置错误，不静默切换路径 |

新旧本地入口均继续支持 Ticket 和 OAuth2 Code；它们是凭证类型。默认 HTTP 行为及旧钩子签名不变。

新 `HTTPOptions.ExchangeEnricher` 与 `ExchangeOptions.EnrichExchangeResult` 都接受 `ExchangeEnricher`：`func(context.Context, string, *TicketExchangeResult) error`。旧 `HTTPOptions.EnrichExchangeResult` 继续收到原请求及其表单；同一个 HTTPServer 不能同时配置新旧两个补充钩子。

补充钩子执行在凭证消费之后、回调登记之前，不得改变身份或扩大授权范围。失败不恢复凭证。签名和 nonce 的原有消费次序不变：已认证的请求即使随后证明错误，nonce 也可能已消费；重试必须重新签名，不能重发旧 nonce。

## 为统一登录准备的配置与契约

`DeploymentConfig.Validate()` 是显式的静态装配校验，不会自动改变现有 `BrowserClient` 行为，也不会发起网络或调用会话后端。

| 部署值 | 当前检查 |
| --- | --- |
| `DeploymentSharedCookie` | 要求共享会话后端、签名 Cookie 和具名客户端，不使用兑换服务或退出回调登记 |
| `DeploymentSharedStore` | 要求支持中心查询的会话后端、本域签名 Cookie 和本地兑换服务，禁止强制 HTTP 或登记退出回调 |
| `DeploymentHTTP` | 要求签名、注销回调、本域 Cookie 和支持 `GrantRevoker` 的独立后端，禁止配置本地兑换服务 |

标准部署保留客户端默认的 `ModeTicket` 配置。模式一授权只发送 `deployment=shared-cookie`，省略凭证模式，不签发或兑换 Ticket。必须显式指定部署方式。

静态校验无法证明不同进程是否共享同一 Redis 数据范围、Auth 命名空间或 Cookie，也无法判断远端中心是否支持新流程。`DeploymentConfig.NewBrowserClient` 为模式一装配共享会话，轻量模式二复用中心令牌，完整模式二建立关联终端，模式三在 HTTP 兑换后自动建立独立会话并可映射账号。

`SessionBackend` 只负责 `Resolve`、`Create`、`Revoke`，与 Cookie 和业务用户名密码验证分离。无有效会话时 `Resolve` 返回 `nil, nil`，存储故障必须返回错误。`SessionInfo` 的 Token 和 `SessionRevoke` 的 Token 不参与 JSON 序列化。

`SessionGrant` 提供中心主体、登录生命周期、应用和期限契约。完整会话后端在子会话记录中保存授权快照。模式二的 Ticket 记录携带该关联，本地兑换时复查中心登录。轻量模式二只在成功消费后解出共享 UUID，补充钩子和浏览器回调结果均不包含该令牌。模式三通过 HTTP 返回应用、中心登录关联与授权截止时间，应用按关联处理中心签名通知。普通兑换响应不增加这些字段。

## 验证范围

新增用例覆盖直接兑换的 Ticket／Code、普通／原子存储、签名与证明拒绝、策略拒绝、上下文传递、回调登记、一次性消费、防重放、请求大小、取消、HTTP 与本地消费互通、钩子失败、配置冲突和私有 Token 序列化。原有旧钩子及浏览器回归用例保留。

本轮只进行了代码静态审查、格式化和文档检查，未执行构建、测试、竞态检查、服务或真实 Redis 验证。运行验证由用户进行。
