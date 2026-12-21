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
	"net/http"
	"os"

	dtoken "github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

const (
	centerHost = "login.center.test:9280"
	alphaHost  = "app.alpha.test:9281"
	betaHost   = "app.beta.test:9282"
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
<p><a href="/profile">查询中心资料</a></p>
<a href="http://app.alpha.test:9281/">Alpha</a> · <a href="http://app.beta.test:9282/">Beta</a>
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

// demoAuth creates three independent engines with separate stores. demoAuth 为三个站点分别创建独立存储和引擎。
func demoAuth() (map[string]*dtoken.Auth, error) {
	sites := make(map[string]*dtoken.Auth)
	for _, id := range []string{"center", "alpha", "beta"} {
		auth, err := dtoken.NewBuilder().AuthType(id).Storage(sso.NewMemoryStorage()).
			AutoRenew(false).IsConcurrent(true).MaxLoginCount(-1).IsPrintBanner(false).BuildInstance()
		if err != nil {
			closeDemoAuth(sites)
			return nil, err
		}
		sites[id] = auth
	}
	return sites, nil
}

// closeDemoAuth releases each site's own engine. closeDemoAuth 释放各站点持有的引擎。
func closeDemoAuth(sites map[string]*dtoken.Auth) {
	for _, auth := range sites {
		auth.Close()
	}
}

// demoRoutes connects isolated sites using HTTP only. demoRoutes 仅通过 HTTP 连接存储隔离的各站点。
func demoRoutes(server *sso.Server, auths map[string]*dtoken.Auth, transport *http.Client, password string) (map[string]*gin.Engine, error) {
	if password == "" {
		return nil, errors.New("set SSO_DEMO_PASSWORD for the demo account")
	}
	opts, err := sso.NewIndependentAuthOptions(auths["center"], sso.CookieOptions{})
	if err != nil {
		return nil, err
	}
	opts.LoginPageURL, opts.LogoutOrigin = "/login", centerURL
	opts.LogoutHTTPClient = transport
	opts.LoadUser = func(_ context.Context, clientID, centerID string) (map[string]any, error) {
		if centerID != "demo-1001" || (clientID != "alpha" && clientID != "beta") {
			return nil, sso.ErrAuthorizationDenied
		}
		return map[string]any{"displayName": "Demo"}, nil
	}

	sites := map[string]*gin.Engine{}
	for id, host := range map[string]string{"alpha": alphaHost, "beta": betaHost} {
		application := sso.Application{
			Deployment:        sso.DeploymentHTTP,
			ClientID:          id,
			SecretKey:         rand.Text(),
			CallbackURL:       "http://" + host + "/sso/callback",
			LogoutCallbackURL: "http://" + host + "/sso/notify",
		}
		registration, err := application.Registration()
		if err != nil {
			return nil, err
		}
		registration.BrowserLogout, registration.LogoutRedirectURI = true, "http://"+host+"/done"
		opts.Clients[application.ClientID] = registration

		sessions, err := sso.NewIndependentAuthBackend(auths[id], id)
		if err != nil {
			return nil, err
		}
		browser, err := application.NewBrowserClient(sso.ApplicationOptions{
			ServerURL:   centerURL,
			Storage:     auths[id].Storage(),
			Sessions:    sessions,
			Cookie:      sso.CookieOptions{Name: "local_" + id},
			StateCookie: sso.CookieOptions{SecretKey: rand.Text()},
			HTTPClient:  transport,
			MapLoginID: func(_ context.Context, subject string) (string, error) {
				if subject != "demo-1001" {
					return "", sso.ErrUserIDEmpty
				}
				return id + "-1001", nil
			},
		})
		if err != nil {
			return nil, err
		}
		app := localRouter(host)
		if err := browser.RegisterRoutes(app, sso.BrowserRoutes{
			ApplicationLogout: "/leave", ApplicationReturnTo: "/signed-out",
			BrowserLogout: "/browser-logout", AccountLogout: "/logout", LogoutReturnTo: "/done",
		}); err != nil {
			return nil, err
		}
		app.GET("/", browser.RequireLogin(), func(c *gin.Context) {
			c.HTML(200, "home", gin.H{"App": id, "User": sso.CurrentLoginID(c)})
		})
		app.GET("/profile", browser.RequireLogin(), func(c *gin.Context) {
			profile, err := browser.CurrentUser(c)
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
			c.JSON(http.StatusOK, gin.H{"localId": sso.CurrentLoginID(c), "profile": profile})
		})
		app.GET("/signed-out", func(c *gin.Context) { c.String(200, "已退出当前应用，中心和其他应用仍保持登录。") })
		app.GET("/done", func(c *gin.Context) { c.String(200, "已完成退出，重新访问应用可再次登录。") })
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
	server := sso.NewServer(sso.WithStorage(sso.NewMemoryStorage()))
	defer server.Close()
	auths, err := demoAuth()
	if err != nil {
		log.Fatal(err)
	}
	defer closeDemoAuth(auths)
	sites, err := demoRoutes(server, auths, nil, os.Getenv("SSO_DEMO_PASSWORD"))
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
