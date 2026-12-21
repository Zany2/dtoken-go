// Package main demonstrates one Gin center and two independent domains on loopback. main 包演示本地 Gin 登录中心和两个不同主域。
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"html/template"
	"log"
	"net"
	"os"

	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

const (
	centerHost = "login.center.test:9180"
	alphaHost  = "app.alpha.test:9181"
	betaHost   = "app.beta.test:9182"
	centerURL  = "http://" + centerHost
)

// Local demo templates escape all form and identity data. 本地示例模板对表单和身份数据自动转义。
var pages = template.Must(template.New("pages").Parse(`
{{define "login"}}<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>统一登录</title>
<h1>统一登录</h1><form method="post" action="/login">
<input type="hidden" name="back" value="{{.}}">
<label>账号 <input name="name" autocomplete="username" required></label>
<label>密码 <input type="password" name="pwd" autocomplete="current-password" required></label>
<button>登录</button></form></html>{{end}}
{{define "home"}}<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>{{.App}}</title>
<h1>{{.App}}</h1><p>当前用户 {{.User}}</p>
<a href="http://app.alpha.test:9181/">Alpha</a> · <a href="http://app.beta.test:9182/">Beta</a>
<form method="post" action="/leave"><button>仅退出当前应用</button></form>
<form method="post" action="/browser-logout"><button>退出当前浏览器的所有应用</button></form>
<form method="post" action="/logout"><button>退出该账号的所有会话</button></form></html>{{end}}`))

// localRouter serves only the configured demo host. localRouter 只接受配置的示例主机。
func localRouter(host string) *gin.Engine {
	router := gin.New()
	router.SetHTMLTemplate(pages)
	router.Use(func(c *gin.Context) {
		if c.Request.Host != host {
			c.AbortWithStatus(400)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "same-origin")
		c.Header("Content-Security-Policy", "default-src 'none'; form-action 'self' "+centerURL+" http://"+alphaHost+" http://"+betaHost+"; frame-ancestors 'none'")
	})
	return router
}

// demoRoutes shares authentication and protocol records while keeping each site's cookies private. demoRoutes 共享认证与协议数据，各站点独立保管 Cookie。
func demoRoutes(server, peer *sso.Server, password string) (map[string]*gin.Engine, error) {
	if password == "" {
		return nil, errors.New("set SSO_DEMO_PASSWORD for the demo account")
	}
	opts, err := sso.NewCenterOptions(
		sso.SessionBackendOptions{Storage: sso.NewMemoryStorage(), Namespace: "demo"},
		sso.CookieOptions{SecretKey: rand.Text()},
	)
	if err != nil {
		return nil, err
	}
	opts.LoginPageURL, opts.LogoutOrigin = "/login", centerURL

	// The application-side server only reads registrations and consumes Tickets. 应用侧协议服务仅读取登记并消费 Ticket。
	exchangeOptions := sso.DefaultExchangeOptions()
	exchangeOptions.ReplayProtection = opts.ReplayProtection
	exchange, err := sso.NewExchangeService(peer, exchangeOptions)
	if err != nil {
		return nil, err
	}
	sites := map[string]*gin.Engine{}
	for id, host := range map[string]string{"alpha": alphaHost, "beta": betaHost} {
		application := sso.Application{
			Deployment:  sso.DeploymentSharedStore,
			ClientID:    id,
			SecretKey:   rand.Text(),
			CallbackURL: "http://" + host + "/sso/callback",
		}
		registration, err := application.Registration()
		if err != nil {
			return nil, err
		}
		opts.Clients[application.ClientID] = registration

		browser, err := application.NewBrowserClient(sso.ApplicationOptions{
			ServerURL:       centerURL,
			Storage:         sso.NewMemoryStorage(),
			Cookie:          sso.CookieOptions{Name: "local_" + id, SecretKey: rand.Text()},
			StateCookie:     sso.CookieOptions{SecretKey: rand.Text()},
			Sessions:        opts.Sessions,
			ExchangeService: exchange,
		})
		if err != nil {
			return nil, err
		}
		app := localRouter(host)
		if err := browser.RegisterRoutes(app, sso.BrowserRoutes{
			ApplicationLogout: "/leave", ApplicationReturnTo: "/signed-out",
			BrowserLogout: "/browser-logout", AccountLogout: "/logout",
		}); err != nil {
			return nil, err
		}
		app.GET("/", browser.RequireLogin(), func(c *gin.Context) {
			c.HTML(200, "home", gin.H{"App": id, "User": sso.CurrentLoginID(c)})
		})
		app.GET("/signed-out", func(c *gin.Context) { c.String(200, "已退出当前应用，中心和其他应用仍保持登录。") })
		sites[host] = app
	}

	center, err := sso.NewHTTPServerChecked(server, opts)
	if err != nil {
		return nil, err
	}
	router := localRouter(centerHost)
	page := func(c *gin.Context) {
		c.HTML(200, "login", c.Query(opts.Params.Back))
	}
	// Replace this single demo account with the application's identity provider. 实际接入时由业务身份源替换单个演示账号。
	authenticate := func(_ context.Context, name, input string) (string, error) {
		if name != "demo" || subtle.ConstantTimeCompare([]byte(input), []byte(password)) != 1 {
			return "", nil
		}
		return "demo-1001", nil
	}
	if err := center.RegisterWithLogin(router, centerURL, page, authenticate); err != nil {
		return nil, err
	}
	sites[centerHost] = router
	return sites, nil
}

// main binds only to loopback for this HTTP demonstration. main 仅在本地回环地址监听 HTTP 演示请求。
func main() {
	protocol := sso.NewMemoryStorage()
	server := sso.NewServer(sso.WithStorage(protocol))
	defer server.Close()
	peer := sso.NewServer(sso.WithStorage(protocol))
	defer peer.Close()
	sites, err := demoRoutes(server, peer, os.Getenv("SSO_DEMO_PASSWORD"))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Open http://%s/ with account demo", alphaHost)
	for host, router := range sites {
		_, port, err := net.SplitHostPort(host)
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			if err := router.Run("127.0.0.1:" + port); err != nil {
				log.Fatal(err)
			}
		}()
	}
	select {}
}
