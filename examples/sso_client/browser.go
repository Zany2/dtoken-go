package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// newBrowserDemoHandler composes reusable login handlers with this application's existing sessions. newBrowserDemoHandler 将可复用登录处理器与应用已有会话组合。
func newBrowserDemoHandler() (*gin.Engine, func(), error) {
	storage := sso.NewMemoryStorage()
	browser, err := sso.NewBrowserClient(clientApp, sso.BrowserClientOptions{
		PKCE:    true,
		Storage: storage, CallbackURL: callbackURL,
		StateCookie: loginStateCookie, SessionMaxAge: localCookieTTL,
	})
	// In-memory storage owns no background resources; retain the cleanup hook for other adapters. 内存存储没有后台资源，保留清理钩子供其他适配器使用。
	closeStorage := func() {}
	if err != nil {
		closeStorage()
		return nil, nil, err
	}
	mux := gin.New()
	mux.Any("/", func(ctx *gin.Context) {
		w, r := ctx.Writer, ctx.Request
		if r.URL.Path != "/" {
			ctx.AbortWithStatus(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, "Browser SSO example: open /protected\n")
	})
	mux.Any("/login", func(ctx *gin.Context) {
		w, r := ctx.Writer, ctx.Request
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			ctx.String(http.StatusMethodNotAllowed, "method not allowed\n")
			return
		}
		if err := browser.BeginLogin(ctx, "/protected", nil); err != nil {
			ctx.String(http.StatusInternalServerError, "cannot start login\n")
		}
	})
	mux.Any("/protected", func(ctx *gin.Context) {
		w, r := ctx.Writer, ctx.Request
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			ctx.String(http.StatusMethodNotAllowed, "method not allowed\n")
			return
		}
		if _, ok := localLoginID(r); !ok {
			if err := browser.BeginLogin(ctx, "/protected", nil); err != nil {
				ctx.String(http.StatusInternalServerError, "cannot start login\n")
			}
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<p>Signed in</p><form method="post" action="/logout"><button>Local logout</button></form><form method="post" action="/logout-all"><button>Global logout</button></form>`)
	})
	mux.Any("/sso/callback", browser.CallbackHandler(establishBrowserSession))
	mux.Any("/logout", browser.LogoutHandler(clearBrowserSession, false, "/"))
	mux.Any("/logout-all", browser.LogoutHandler(clearBrowserSession, true, "/"))
	mux.Any("/sso/logout-callback", clientApp.LogoutCallbackHandler(logoutCallback))
	return mux, closeStorage, nil
}

// establishBrowserSession creates the replacement before retiring the previous browser session. establishBrowserSession 创建替代会话后才撤销浏览器旧会话。
func establishBrowserSession(c *gin.Context, result *sso.BrowserLoginResult) error {
	w, r := c.Writer, c.Request
	sessionID, err := newLocalSessionUntil(result.Identity.LoginID, result.ExpiresAt)
	if err != nil {
		return err
	}
	if previous, err := r.Cookie(localCookie); err == nil {
		deleteLocalSession(previous.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: localCookie, Value: sessionID, Path: "/",
		Expires: result.ExpiresAt, MaxAge: max(1, int(time.Until(result.ExpiresAt)/time.Second)),
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// clearBrowserSession revokes server state before clearing the local browser cookie. clearBrowserSession 先撤销服务端状态再清除本地浏览器 Cookie。
func clearBrowserSession(c *gin.Context) error {
	w, r := c.Writer, c.Request
	if cookie, err := r.Cookie(localCookie); err == nil {
		deleteLocalSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: localCookie, Path: "/", MaxAge: -1, Expires: time.Unix(1, 0),
		HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	return nil
}
