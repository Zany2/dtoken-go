# 模式一的双子域 Gin 示例

一个进程在本地回环地址启动一个中心和两个应用。三个站点共享内存会话，两个子域各自保存浏览器 state。示例只用于本地 HTTP 演示。重启会清空会话并更新密钥。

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
4. 点击 [Beta](http://beta.example.test:9082/)，应直接显示同一用户 `demo-1001`。在 Beta 选择退出当前浏览器或账号全部会话，在中心确认后查看注销结果。重新访问任一应用时应回到登录页。

真实部署需使用 HTTPS、Secure Cookie、应用的业务认证函数和共享持久化存储。只在所有子域均可信时共享父域 Cookie。页面权限由业务判断。共享 Cookie 不支持仅退出一个子域。

[代码](main.go) · [无监听端口的流程测试](main_test.go) · [三种部署方式](../../DEPLOYMENT_MODES_zh.md)
