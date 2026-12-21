# 模式一的双子域 Gin 示例

一个进程在本地回环地址启动一个中心和两个应用。三个站点共用 `BuildInstance()` 构建的内存 Auth，通过 `NewSharedCookieAuthOptions` 接入。每个浏览器持有独立 UUID，登录与退出会同步更新核心引擎的终端列表。示例设置 `AutoRenew(false)`，保持固定有效期。登录后中心直接跳回原业务路径并保留查询参数。子域无需临时 Cookie、浏览器 state 或登录回调。示例只用于本地 HTTP 演示。重启会清空会话并更新密钥。

1. 在本机 hosts 文件中加入下面这行，或配置等效的本地域名解析。

   ```text
   127.0.0.1 center.example.test alpha.example.test beta.example.test
   ```

2. 在仓库根目录的 Git Bash 中运行以下命令。输入仅供示例使用的临时密码。

   ```bash
   read -rs -p "Demo password " SSO_DEMO_PASSWORD
   SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/sharedcookie
   ```

3. 打开 [Alpha 订单页](http://alpha.example.test:9081/?tab=orders)。中心使用端口 9080。账号为 `demo`，密码为上一步输入的值。登录后应回到原路径并保留查询参数。
4. 点击 [Beta](http://beta.example.test:9082/)，应直接显示同一用户 `demo-1001`。用另一浏览器登录同一账号。在第一个浏览器从 Beta 退出并在中心确认，Alpha 和 Beta 再次访问时都需登录。第二个浏览器仍可访问。

真实部署需使用 HTTPS、Secure Cookie、应用的业务认证函数和共享持久化存储。只在所有子域均可信时共享父域 Cookie。页面权限由业务判断。共享 Cookie 不支持仅退出一个子域。如需直接读取纯文本 LoginID，可另选轻量后端，详见[跨语言接入协议](../../CROSS_LANGUAGE_PROTOCOL_zh.md)。

[代码](main.go) · [无监听端口的流程测试](main_test.go) · [三种部署方式](../../DEPLOYMENT_MODES_zh.md)
