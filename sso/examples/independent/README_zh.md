# 模式三的三站点 Gin 示例

三个不同主域分别生成独立的 UUID v4，使用本域 HttpOnly Cookie。中心通过 `NewIndependentAuthOptions` 接入 Auth。两个应用分别通过 `NewIndependentAuthBackend` 绑定各自的 Auth，三个引擎都关闭自动续期。应用校验本地授权关联和引擎登录态，签名通知通过应用标识及中心登录关联定位本地终端。临时状态 Cookie 和协议请求仍分别签名。中心与两个应用分别保存会话，只有中心保存 Ticket。各应用通过 HTTP 兑换 Ticket 并接收签名注销通知，启用 PKCE、签名和防重放。示例在一个进程内启动三个仅监听回环地址的 Gin 服务，重启后内存数据失效。

登录后点击“查询中心资料”。两个应用的 `/profile` 都会返回中心账号 `demo-1001` 及显示名 `Demo`，同时展示各自的本地账号。只有访问该页面时才会[向中心查询资料](../../MESSAGES_zh.md)。

在本机 hosts 文件中配置以下解析。

```text
127.0.0.1 login.center.test app.alpha.test app.beta.test
```

在仓库根目录使用 Git Bash 输入临时演示密码。

```bash
read -rs -p "Demo password " SSO_DEMO_PASSWORD
SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/independent
```

1. 打开 [Alpha](http://app.alpha.test:9281/?tab=orders)，在中心使用账号 `demo` 和上面设置的密码登录。检查 `POST /login` 的 303 直接指向 Alpha 的 `/sso/callback`，仅携带 `ticket` 和 `back`。回到原页面后应保留查询参数。
2. 点击 [Beta](http://app.beta.test:9282/)。浏览器会经中心跳转一次，无需再输入密码。两个应用应将同一个中心账号映射为 `alpha-1001` 和 `beta-1001`，各自拥有独立的本域 Cookie。
3. 在 Alpha 选择仅退出当前应用。Beta 仍然可用，重新访问 Alpha 会复用中心登录并创建新终端。
4. 在另一个浏览器或独立浏览器配置中登录同一账号。回到第一个浏览器，点击退出当前浏览器的所有应用。中心显示确认页，此时两个应用仍可访问。确认后返回应用，只有第一个浏览器需要重新登录。
5. 在第一个浏览器重新登录，再选择退出该账号的所有会话并在中心确认。两个浏览器下次访问都应要求登录。

此示例仅供本地 HTTP 验证。生产部署请使用 HTTPS、Secure Cookie、真实身份验证、稳定的分应用密钥和各自的持久化存储。每个应用的多个副本应共享本应用的会话和撤销数据。

[示例代码](main.go) · [流程用例](main_test.go) · [部署说明](../../DEPLOYMENT_MODES_zh.md)
