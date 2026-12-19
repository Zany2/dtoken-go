// Package main demonstrates one Gin center and two trusted subdomains on loopback. main 包演示本地 Gin 登录中心和两个可信子域。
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
	centerHost = "center.example.test:9080"
	alphaHost  = "alpha.example.test:9081"
	betaHost   = "beta.example.test:9082"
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
<a href="http://alpha.example.test:9081/">Alpha</a> · <a href="http://beta.example.test:9082/">Beta</a>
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

// demoRoutes uses one in-process store for the three sites. demoRoutes 让三个站点使用同一进程内的存储。
func demoRoutes(server *sso.Server, password string) (map[string]*gin.Engine, error) {
	if password == "" {
		return nil, errors.New("set SSO_DEMO_PASSWORD for the demo account")
	}
	sessions, err := sso.NewSessionBackend(sso.SessionBackendOptions{Storage: sso.NewMemoryStorage(), Namespace: "demo"})
	if err != nil {
		return nil, err
	}
	opts := sso.DefaultHTTPOptions()
	opts.Cookie.Domain, opts.Cookie.SecretKey = "example.test", rand.Text()
	opts.Sessions, opts.LoginPageURL, opts.LogoutOrigin = sessions, "/login", centerURL
	opts.ReplayProtection, err = sso.NewReplayProtection(sso.ReplayProtectionOptions{Storage: sso.NewMemoryStorage()})
	if err != nil {
		return nil, err
	}

	sites := map[string]*gin.Engine{}
	for id, host := range map[string]string{"alpha": alphaHost, "beta": betaHost} {
		callback := "http://" + host + "/sso/callback"
		key := rand.Text()
		opts.Clients[id] = sso.Client{SharedCookie: true, RedirectURIs: []string{callback}, SecretKey: key}
		cfg := sso.DeploymentConfig{
			Deployment: sso.DeploymentSharedCookie, Cookie: opts.Cookie, Sessions: sessions,
			Client: sso.ClientConfig{ClientID: id, ServerURL: centerURL, CheckSign: true, SecretKey: key, ReplayProtection: opts.ReplayProtection},
		}
		browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
			Storage: sso.NewMemoryStorage(), CallbackURL: callback, StateCookie: sso.CookieOptions{SecretKey: rand.Text()},
		})
		if err != nil {
			return nil, err
		}
		app := localRouter(host)
		app.GET("/", browser.SharedSessionHandler(func(c *gin.Context, loginID string) {
			c.HTML(200, "home", gin.H{"App": id, "User": loginID})
		}))
		app.GET("/sso/callback", browser.CallbackHandler(nil))
		app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
		app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
		sites[host] = app
	}

	center, err := sso.NewHTTPServerChecked(server, opts)
	if err != nil {
		return nil, err
	}
	// Replace this single demo account with the application's identity provider. 实际接入时由业务身份源替换单个演示账号。
	login, err := center.LoginHandler(centerURL, func(_ context.Context, name, input string) (string, error) {
		if name != "demo" || subtle.ConstantTimeCompare([]byte(input), []byte(password)) != 1 {
			return "", nil
		}
		return "demo-1001", nil
	})
	if err != nil {
		return nil, err
	}
	router := localRouter(centerHost)
	center.Register(router)
	router.GET("/login", func(c *gin.Context) {
		c.HTML(200, "login", c.Query("back"))
	})
	router.POST("/login", login)
	sites[centerHost] = router
	return sites, nil
}

// main binds only to loopback for this HTTP demonstration. main 仅在本地回环地址监听 HTTP 演示请求。
func main() {
	server := sso.NewServer()
	defer server.Close()
	sites, err := demoRoutes(server, os.Getenv("SSO_DEMO_PASSWORD"))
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
