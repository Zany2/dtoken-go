# SSO 跨语言接入协议

[English](CROSS_LANGUAGE_PROTOCOL.md) · [Gin 示例](examples/sharedcookie/main.go) · [部署配置](DEPLOYMENT_MODES_zh.md)

## 模式三的独立应用

应用只需要对接中心的 HTTPS 协议，无需访问中心存储。应用的本地会话格式自行决定。下列字段使用默认名称，签名、时间戳与 nonce 规则见下方“未登录时跳转”部分。每次签名使用新的 nonce，密钥只保存在服务端。

1. 登记应用 `client`、登录回调 `redirect` 和注销通知 `callback` 的精确地址。在应用生成 26 到 128 位随机字母数字 state，绑定当前浏览器的临时 Cookie，在服务端保存原页面和 PKCE verifier。
2. 浏览器跳至中心 `GET /sso/authorize`。签名参数包括 `client`、`deployment=http`、`mode=ticket`、`redirect`、`callback`、`back=state`、`code_challenge`、`code_challenge_method=S256`、`action=sso.authorize`、`timestamp`、`nonce`。加上 `sign` 后发送。挑战值为 verifier 的 SHA-256 摘要经无填充 Base64URL 编码的结果。
3. 登录 POST 成功后以 303 直接回到应用，已有登录的授权 GET 使用 302。登录回调只接收 `ticket` 和 `back`。校验浏览器绑定并一次性消费 state，清除临时 Cookie。
4. 应用后端向中心 `POST /sso/token`，表单使用 `application/x-www-form-urlencoded`。提交 `client`、`mode=ticket`、`ticket`、`redirect`、`callback`、`code_verifier`、`action=sso.token`、`timestamp`、`nonce`、`sign`。配置了 `clientSecret` 时将其加入表单并参与签名。兑换失败应重新发起登录。
5. 检查成功状态及 `code=0`。在 `data` 中核对 `clientId`、非空且相同的 `loginId` 和 `centerId`、非空 `centerSessionId`、明确的 `grantExpiresAt`。拒绝含非空 `tokenValue` 的结果。零时间表示中心未指定固定期限。生成独立本地令牌，保存原中心身份及关联，按授权和本地上限中最短的期限设置会话与本域 HttpOnly Cookie。日常鉴权只读本地存储。
6. 注销通知为签名表单 POST，包含 `client`、`loginId`、`sessionId`（即 `centerSessionId`）、`grantExpiresAt`、`logoutScope`（`browser` 或 `account`）、`action=sso.logout_callback`、`timestamp`、`nonce`、`sign`。核对来源协议字段并防重放。按应用、中心用户和本次登录关联幂等撤销，阻止迟到的兑换结果建立会话。完成后才返回 HTTP 200 和 `{"code":0}`。账号注销可能向同一应用投递多条通知。

应用发起退出时使用下方的退出签名规则，`subject` 使用中心 ID，`link` 使用中心返回的 `centerSessionId`，两层签名使用同一注销范围。仅退出当前应用时直接撤销本地会话。见[独立应用示例](examples/independent/README_zh.md)。

## 模式一的共享 Cookie

适用于使用 `NewSharedCookieBackend` 的可信子域。其他语言的应用可自行实现以下协议，无需 Go SDK。中心和应用约定父域、Cookie 名称和路径、Redis 数据库及命名空间。为每个应用登记独立的 `client`、后端签名密钥和精确的 `Origin`。混合部署的签名 Cookie 和完整会话记录使用另一种格式。

### 业务请求

1. 读取唯一的 `dtoken_sso` Cookie（默认名称）。Token 是中心生成的标准小写 UUID v4，必须完整匹配 `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`。缺失、重复或格式错误时按未登录处理。
2. 计算 `digest = hex_lower(SHA256(UTF8(token)))`。直接对包含 4 个连字符的 36 个 UUID 文本字符计算摘要，保留连字符，不转换为 UUID 二进制。输出为 64 个小写十六进制字符。
3. 对 `dtoken:sso:shared:v1:{namespace}:token:{digest}` 执行一次 Redis GET。大括号表示替换项，默认命名空间为 `default`。如存储适配器另加前缀，双方也要统一。
4. 未命中表示未登录。命中后直接读取非空 UTF-8 字符串 LoginID，保留前导零，不做 JSON 解析。存储异常或值损坏时拒绝访问并报告故障，避免反复跳转。应用自行判断业务权限。

以下 UUID 仅用于核对跨语言查询结果，实际登录时由中心为每次登录随机生成新值。

```text
Namespace = company
Token     = 550e8400-e29b-41d4-a716-446655440000
Key       = dtoken:sso:shared:v1:company:token:a3a9e1ed9732cab28868127be00f1ce921acaefdd5c3b23a6e9e0072bd9c1a34
Value     = 001:张三
```

中心按 Cookie 和会话后端的较短期限设置有效期，默认两小时。存储必须使过期记录不可读。读取不查 TTL、不续期，解析结果的 `ExpiresAt` 为零。每次登录独立，不维护账号设备列表。应用只需对会话键有读权限，防重放记录可使用独立的可写存储。生产环境使用 HTTPS、Secure、HttpOnly 和覆盖中心及业务页面的 Cookie 路径。任何能收到父域 Cookie 的站点都必须可信。

### 未登录时跳转

应用后端将配置的 `Origin` 与原业务路径、查询串拼为 `redirect`，通过浏览器 GET 中心的 `/sso/authorize`。使用默认参数名时，自动跳转携带以下参数。

`client`, `deployment=shared-cookie`, `redirect`, `sharedCookieMiss=1`, `action=sso.authorize`, `timestamp`, `nonce`, `sign`

- 仅在自动跳转时发送 `sharedCookieMiss=1`。同一有效会话在 5 秒内重复自动跳回同一应用同一地址会收到 409，请检查 Cookie 和存储配置。
- 使用 UTC RFC3339Nano 时间戳和每次新生成的安全随机 `nonce`，字符范围为 `[A-Za-z0-9_-]`，长度 16 到 128。中心默认允许 5 分钟时差。
- 签名时去掉 `sign`，按原始参数名的 UTF-8 字节升序排序，保留同名值的顺序。分别按 Go `url.QueryEscape` 编码名称和值，字母数字和 `-_.~` 保留，空格写为 `+`，其他字节使用大写十六进制百分号编码。用 `&` 连接 `name=value`，对结果用应用密钥计算 HMAC-SHA256，取小写十六进制作为 `sign`。签名密钥仅保留在后端。
- 中心验证请求，按需展示自定义登录页。登录 POST 同时完成身份验证和授权检查。通过后，中心用 303 响应写入共享 Cookie 并直接返回原页面。应用通过一次 Redis GET 校验会话。无需临时 Cookie、Ticket 或应用回调。原地址会经过中心，请勿将凭据或敏感数据放进 URL。

### 退出当前浏览器

1. 应用通过同源 POST 发起并校验来源，按上述 GET 取得当前 LoginID 和摘要。用同一签名规则计算以下参数的签名，将签名结果作为 `back`。仅在后端构造这些字段，URL 中不传 LoginID、Token 或摘要。

   `purpose=sso.logout.link.v1`, `client`, `scope=browser`, `subject=LoginID`, `link=digest`
2. 应用以 303 跳转到中心 `GET /sso/logout`，参数为 `client`, `logoutScope=browser`, `back`, `action=sso.logout.start`, `timestamp`, `nonce`, `sign`。如需返回页，在外层签名前加入与登记的 `LogoutRedirectURI` 完全一致的 `redirect`。
3. 中心通过自己的 Cookie 核对登录，展示确认页。确认表单同源 POST 成功后删除当前 Token 映射并清除 Cookie。所有共享该 Cookie 的应用在下次读取时失效，其他浏览器不受影响。模式一仅支持此范围。
