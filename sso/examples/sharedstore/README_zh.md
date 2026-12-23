# 模式二的三站点 Gin 示例

三个互信站点在不同主域的 Cookie 中保存同一个 UUID。中心通过 `NewSharedStoreAuthOptions` 接入专用 Auth，应用复用 `opts.Sessions`。示例关闭自动续期和不活跃检查，普通鉴权通过一次 GET 获取登录 ID。浏览器退出时中心通过引擎撤销共享终端。中心和应用共享认证存储和协议存储。各应用本地兑换 Ticket，启用 PKCE、签名和防重放。示例在一个进程内启动三个仅监听回环地址的 Gin 服务，重启后内存数据失效。

在本机 hosts 文件中配置以下解析。

```text
127.0.0.1 login.center.test app.alpha.test app.beta.test
```

在仓库根目录使用 Git Bash 输入临时演示密码。

```bash
read -rs -p "Demo password " SSO_DEMO_PASSWORD
SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/sharedstore
```

1. 打开 [Alpha](http://app.alpha.test:9181/?tab=orders)，在中心使用账号 `demo` 和上面设置的密码登录。登录 POST 应直接跳转 Alpha 的回调，回到原页面后保留查询参数。
2. 点击 [Beta](http://app.beta.test:9182/)。浏览器会经中心跳转一次，无需再输入密码。两个应用应显示同一身份，各自的本域 Cookie 与中心会话 Cookie 值相同。
3. 在 Alpha 选择清除本域登录 Cookie。Beta 仍然可用，重新访问 Alpha 会自动恢复同一登录。
4. 选择退出当前浏览器并在中心确认。再次访问任一应用都需要重新登录。同一账号在其他浏览器中的登录不受影响。

此示例仅供本地 HTTP 验证。生产部署请使用 HTTPS、Secure Cookie、真实身份验证、稳定的分应用密钥和共享持久化存储。

[示例代码](main.go) · [流程用例](main_test.go) · [部署说明](../../DEPLOYMENT_MODES_zh.md)
