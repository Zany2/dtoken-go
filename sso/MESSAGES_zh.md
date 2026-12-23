# 双向消息与用户资料同步

三种[托管模式](DEPLOYMENT_MODES_zh.md)均可选用此功能。消息通过服务端之间的 HTTP 请求同步传输。即使模式二在本地兑换 Ticket，查询资料时仍需访问中心。默认登录、会话检查和注销流程不产生消息请求。

| 需求 | 调用方 | 接收方 |
| --- | --- | --- |
| 查询当前登录用户 | 应用 `browser.CurrentUser(c)` | 中心 `opts.LoadUser` |
| 主动同步一名用户 | 中心 `center.PushUser(ctx, clientID, centerID)` | 应用 `ClientMessages.SyncUser` |
| 应用发业务消息 | 应用 `browser.SendMessage(ctx, name, data, out)` | 中心 `opts.Messages[name]` |
| 中心发业务消息 | 中心 `center.SendMessage(ctx, clientID, name, data, out)` | 应用 `ClientMessages.Handlers[name]` |

## 查询当前用户

在[托管应用初始化](CONFIGURATION_zh.md)中，创建中心服务前配置 `LoadUser`。由业务方按应用和中心账号授权、选择字段。以下示例仅允许订单应用读取演示账号的显示名。

```go
opts.LoadUser = func(ctx context.Context, clientID, centerID string) (map[string]any, error) {
    if clientID != "orders" || centerID != "demo-1001" {
        return nil, sso.ErrAuthorizationDenied
    }
    return map[string]any{"displayName": "Demo"}, nil
}
```

中心可使用内置后端或实现 `CenterSessionResolver` 的自定义后端。三种模式的中心使用 Auth 时，中心从账号终端列表匹配 Token 摘要，再核对登录状态和账号。托管 Ticket 兑换也会核对关联，日常应用登录校验无需查询中心终端列表。`RegisterWithLogin`、`Register` 和 `Handler` 都会挂载消息接收端点。仅查询资料时，应用无需配置 `MessageURL` 或接收路由。

```go
router.GET("/profile", browser.RequireLogin(), func(c *gin.Context) {
    c.Header("Cache-Control", "no-store")
    user, err := browser.CurrentUser(c)
    if err != nil {
        switch {
        case errors.Is(err, sso.ErrStorageUnavailable), errors.Is(err, sso.ErrAuthorizationPolicyUnavailable):
            c.AbortWithStatus(http.StatusServiceUnavailable)
        case errors.Is(err, sso.ErrSessionRevoked):
            c.AbortWithStatus(http.StatusUnauthorized)
        case errors.Is(err, sso.ErrAuthorizationDenied):
            c.AbortWithStatus(http.StatusForbidden)
        default:
            c.AbortWithStatus(http.StatusBadGateway)
        }
        return
    }
    c.JSON(http.StatusOK, gin.H{"localId": sso.CurrentLoginID(c), "profile": user})
})
```

`CurrentUser` 解析当前会话。模式一使用共享会话，模式二和三使用本地会话记录的中心关联。请求只传中心账号和非登录凭据的关联标识，不传用户 Token。中心复核原登录是否有效，模式三还检查该登录与目标应用的绑定。`UserProfile.CenterID` 始终是中心账号，映射后的本地账号通过 `CurrentLoginID(c)` 取得。原 `ClientApp.UserInfo` 继续用于凭证查询。参见[模式三示例](examples/independent/README_zh.md)。

## 消息错误处理

消息请求收到失败响应时，可用 `var failure *sso.MessageError` 和 `errors.As(err, &failure)` 读取 HTTP 状态 `failure.StatusCode` 和业务码 `failure.Code`。缺失或无法解析的业务码记为零。两端通过 `extra.reason` 传递公开分类，仅当标识、HTTP 状态和业务码一致时才恢复对应的错误类型。请用 `errors.Is` 判断具体原因。

例如，中心会话失效和应用认证失败都可能返回 401。只有 `ErrSessionRevoked` 表示会话已失效。示例将应用认证失败归入上游故障。网络错误和上下文取消仍按原错误处理。

## 中心主动同步

在 `application.Registration()` 和 `application.NewBrowserClient(...)` 之前，双方设置相同的 `application.MessageURL = "https://orders.example.org/sso/messages"`。它必须来自登记的应用来源，不含查询串，并与注销通知地址分开。在已有的 `BrowserRoutes` 中配置接收器，再调用一次 `RegisterRoutes` 完成全部路由注册。

```go
routes.Messages = &sso.ClientMessages{
    SyncUser: func(ctx context.Context, user sso.UserProfile) error {
        return saveProfile(ctx, user.CenterID, user.Attributes)
    },
}
if err := browser.RegisterRoutes(router, routes); err != nil {
    return err
}
```

`saveProfile` 由业务方实现，负责账号关联和幂等写入。中心在用户变更提交后调用 `center.PushUser(ctx, "orders", "demo-1001")`，检查返回错误。推送允许用户离线，使用同一 `LoadUser` 生成快照。查询与推送都会执行已配置的 `AuthorizationPolicy`，阶段为 `AuthorizationInspect`，不附带凭证授权范围。

双向消息和资料同步的接收函数成功返回后，接收端会在确认前复查请求上下文。若请求已取消或超时，接收端不会确认成功。业务写入可能已经完成，已消费的 nonce 也不会恢复。调用方决定是否重试，重试时应重新调用发送接口生成新请求。需要处理乱序时可在资料中携带版本号，由业务存储拒绝旧版本。框架不自动排队、重试、修改会话或创建用户。

## 自定义业务消息

创建中心前配置 `opts.Messages`。以下示例响应订单应用的请求。

```go
opts.Messages = map[string]sso.MessageHandler{
    "catalog.version": func(ctx context.Context, clientID string, data json.RawMessage) (any, error) {
        if clientID != "orders" {
            return nil, sso.ErrAuthorizationDenied
        }
        return 42, nil
    },
}
```

应用调用 `var version int` 和 `err := browser.SendMessage(ctx, "catalog.version", nil, &version)`。只需要确认时传 `nil` 作为最后一个参数。反向发送时将处理器放入 `routes.Messages.Handlers` 并登记 `MessageURL`。底层客户端可直接使用 `ClientApp.SendMessage` 和 `ClientApp.MessageHandler`。

- 业务处理器收到已认证的应用 ID，负责按应用授权和校验数据。名称精确匹配，禁止覆盖 `ticket.exchange`、`session.signout`、`session.logout_callback`、`user.current`、`user.sync`。
- 两端启用签名、防重放和独立的应用密钥。中心同时校验已配置的 `ClientSecret`。生产使用 HTTPS。请求方向分别绑定 `sso.message.center` 和 `sso.message.client`。
- 默认接收路径均为 `POST /sso/messages`。中心路径由 `Endpoints.Message` 指定，应用路径由 `Endpoints.ClientMessage` 指定，快捷初始化从 `MessageURL` 取应用路径。仅配置发送目标不会挂载接收路由。
- 使用无查询串的 URL 编码表单，`Params.Name` 存消息名，`Params.Message` 存 JSON 数据。自定义参数须在两端一致。请求受[大小限制](REQUEST_LIMITS_zh.md)约束。应用和中心出站分别使用 `HTTPClient` 和 `MessageHTTPClient`，默认超时 10 秒，默认响应上限 1 MiB。
