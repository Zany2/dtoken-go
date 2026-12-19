// @Author daixk 2026/05/29
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// Example client settings define local endpoints, credentials, and cookie lifetime. Example client settings 定义本地端点、凭证和 Cookie 有效期。
const (
	addr           = "localhost:9001"
	callbackURL    = "http://localhost:9001/sso/callback"
	clientID       = "demo-client"
	clientSecret   = "demo-secret"
	localCookie    = "demo_client_login"
	localCookieTTL = 2 * time.Hour
)

// localSession stores an identity and its server-side deadline. localSession 保存身份及服务端截止时间。
type localSession struct {
	loginID   string    // loginID identifies the authenticated user. loginID 标识已认证用户。
	expiresAt time.Time // expiresAt bounds the lifetime even if a Cookie is replayed. expiresAt 限制 Cookie 重放时的会话寿命。
}

// localSessions stores local sessions with server-side expiry. localSessions 保存带服务端过期时间的本地会话。
var localSessions = struct {
	mu     sync.RWMutex
	values map[string]localSession
}{values: make(map[string]localSession)}

// loginStateCookie binds the authorization round trip to this browser for five minutes. loginStateCookie 将授权往返绑定到当前浏览器，有效期五分钟。
var loginStateCookie = sso.CookieOptions{
	Name: "demo_client_state", Path: "/", MaxAge: 5 * time.Minute,
	HTTPOnly: true, SameSite: http.SameSiteLaxMode, SecretKey: rand.Text(),
}

// clientApp configures the Ticket-based SSO client. clientApp 配置基于 Ticket 的 SSO 客户端。
var clientApp = sso.NewClientApp(sso.ClientConfig{
	Mode:              sso.ModeTicket,
	ClientID:          clientID,
	ClientSecret:      clientSecret,
	ServerURL:         "http://localhost:9000",
	RegisterCallback:  true,
	LogoutCallbackURL: "http://localhost:9001/sso/logout-callback",
	CheckSign:         false,
	Endpoints:         sso.DefaultEndpoints(),
	Params:            sso.DefaultParamNames(),
})

func main() {
	browserFlow := flag.Bool("browser-flow", false, "use the reusable SSO browser login flow")
	flag.Parse()
	if err := runClientDemo(*browserFlow); err != nil {
		log.Fatal(err)
	}
}

// runClientDemo releases borrowed flow storage before reporting server errors. runClientDemo 在报告服务错误前释放流程借用的存储。
func runClientDemo(browserFlow bool) error {
	if err := clientApp.Validate(); err != nil {
		return err
	}
	handler := newDemoHandler()
	if browserFlow {
		var closeStorage func()
		var err error
		handler, closeStorage, err = newBrowserDemoHandler()
		if err != nil {
			return err
		}
		defer closeStorage()
	}
	log.Printf("SSO client listening on http://%s", addr)
	return handler.Run(addr)
}

// newDemoHandler shares the actual routes with regression tests. newDemoHandler 与回归测试共用实际路由。
func newDemoHandler() *gin.Engine {
	mux := gin.New()
	mux.Any("/", home)
	mux.Any("/protected", protected)
	mux.Any("/sso/callback", callback)
	mux.Any("/sso/logout-callback", clientApp.LogoutCallbackHandler(logoutCallback))
	mux.Any("/logout", logout)

	return mux
}

// home renders the SSO client landing page. home 渲染 SSO 客户端首页。
func home(ctx *gin.Context) {
	w, r := ctx.Writer, ctx.Request
	if r.URL.Path != "/" {
		ctx.AbortWithStatus(http.StatusNotFound)
		return
	}
	_, _ = fmt.Fprint(w, "SSO Client\n\nopen: http://localhost:9001/protected\n")
}

// protected redirects unauthenticated users to SSO and serves protected content. protected 将未登录用户重定向到 SSO 并返回受保护内容。
func protected(ctx *gin.Context) {
	w, r := ctx.Writer, ctx.Request
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		ctx.String(http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	loginID, ok := localLoginID(r)
	if !ok {
		state := rand.Text()
		authURL, err := clientApp.AuthURL(callbackURL, url.Values{clientApp.Config().Params.Back: {state}})
		if err != nil {
			ctx.String(http.StatusInternalServerError, "%s\n", err.Error())
			return
		}
		sso.SetLoginIDCookie(w, loginStateCookie, state)
		ctx.Redirect(http.StatusFound, authURL)
		return
	}
	_, _ = fmt.Fprintf(w, "Protected resource\n\nloginId: %s\n\nlogout: http://localhost:9001/logout\n", loginID)
}

// callback exchanges the SSO Ticket and creates a local session. callback 交换 SSO Ticket 并创建本地会话。
func callback(ctx *gin.Context) {
	w, r := ctx.Writer, ctx.Request
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		ctx.String(http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		ctx.String(http.StatusBadRequest, "missing ticket\n")
		return
	}

	// Verify browser binding before consuming the Ticket or changing local identity. 消费 Ticket 或变更本地身份前，校验浏览器绑定。
	state, ok := sso.LoginIDFromCookie(loginStateCookie)(r)
	returnedState := r.URL.Query().Get(clientApp.Config().Params.Back)
	if !ok || returnedState == "" || subtle.ConstantTimeCompare([]byte(state), []byte(returnedState)) != 1 {
		ctx.String(http.StatusBadRequest, "invalid login state; restart from /protected\n")
		return
	}
	sso.ClearLoginIDCookie(w, loginStateCookie)
	exchangeStarted := time.Now()
	result, err := clientApp.ExchangeTicket(r.Context(), ticket, callbackURL)
	if err != nil {
		ctx.String(http.StatusBadGateway, "%s\n", err.Error())
		return
	}
	if result == nil || result.LoginID == "" {
		ctx.String(http.StatusBadGateway, "sso response missing loginId\n")
		return
	}
	expiresAt, err := localSessionExpiry(result, exchangeStarted)
	if err != nil {
		ctx.String(http.StatusBadGateway, "%s\n", err.Error())
		return
	}
	sessionID, err := newLocalSessionUntil(result.LoginID, expiresAt)
	if err != nil {
		ctx.String(http.StatusInternalServerError, "%s\n", err.Error())
		return
	}

	// Retire the previous browser session only after the new identity is established. 新身份建立后再删除浏览器原有会话。
	if previous, err := r.Cookie(localCookie); err == nil {
		deleteLocalSession(previous.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     localCookie,
		Value:    sessionID,
		Path:     "/",
		MaxAge:   max(1, int(time.Until(expiresAt)/time.Second)),
		Expires:  expiresAt,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	ctx.Redirect(http.StatusFound, "/protected")
}

// logout clears the local session and login cookie. logout 清理本地会话和登录 Cookie。
func logout(ctx *gin.Context) {
	w, r := ctx.Writer, ctx.Request
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		ctx.String(http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	if cookie, err := r.Cookie(localCookie); err == nil {
		deleteLocalSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     localCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	ctx.Redirect(http.StatusFound, "/")
}

// logoutCallback removes local sessions after single logout. logoutCallback 在单点登出后删除本地会话。
func logoutCallback(_ *http.Request, callback sso.LogoutCallback) error {
	deleteLocalSessionsByLoginID(callback.LoginID)
	return nil
}

// localLoginID resolves the SSO login ID from a local session cookie. localLoginID 根据本地会话 Cookie 解析 SSO 登录 ID。
func localLoginID(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	cookie, err := r.Cookie(localCookie)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	localSessions.mu.Lock()
	defer localSessions.mu.Unlock()
	session, ok := localSessions.values[cookie.Value]
	if !ok || !time.Now().Before(session.expiresAt) {
		delete(localSessions.values, cookie.Value)
		return "", false
	}
	return session.loginID, session.loginID != ""
}

// newLocalSession creates a local session for an SSO login ID. newLocalSession 为 SSO 登录 ID 创建本地会话。
func newLocalSession(loginID string) (string, error) {
	return newLocalSessionUntil(loginID, time.Now().Add(localCookieTTL))
}

// localSessionExpiry bounds local login by center lifetimes and includes exchange latency. localSessionExpiry 根据中心有效期限制本地登录期限，并计入换票耗时。
func localSessionExpiry(result *sso.TicketExchangeResult, exchangeStarted time.Time) (time.Time, error) {
	ttl := localCookieTTL
	for _, seconds := range []int64{result.RemainTokenTimeout, result.RemainSessionTimeout} {
		if seconds < -1 {
			return time.Time{}, fmt.Errorf("invalid center session timeout")
		}
		// Compare seconds before conversion to avoid overflowing a Duration on large remote values. 先比较秒数再转换，避免远端大值导致 Duration 溢出。
		if seconds > 0 && seconds < int64(ttl/time.Second) {
			ttl = time.Duration(seconds) * time.Second
		}
	}
	expiresAt := exchangeStarted.Add(ttl)
	if !time.Now().Before(expiresAt) {
		return time.Time{}, fmt.Errorf("center session lifetime exhausted during exchange")
	}
	return expiresAt, nil
}

// newLocalSessionUntil creates a local session with an explicit server-side deadline. newLocalSessionUntil 使用明确的服务端截止时间创建本地会话。
func newLocalSessionUntil(loginID string, expiresAt time.Time) (string, error) {
	if loginID == "" {
		return "", fmt.Errorf("login id is empty")
	}
	var randomBytes [32]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", err
	}
	sessionID := hex.EncodeToString(randomBytes[:])
	localSessions.mu.Lock()
	defer localSessions.mu.Unlock()

	// Reclaim expired records during login without a background goroutine. 登录时回收过期记录，无需后台协程。
	now := time.Now()
	if !now.Before(expiresAt) {
		return "", fmt.Errorf("session deadline has expired")
	}
	for id, session := range localSessions.values {
		if !now.Before(session.expiresAt) {
			delete(localSessions.values, id)
		}
	}
	localSessions.values[sessionID] = localSession{loginID: loginID, expiresAt: expiresAt}
	return sessionID, nil
}

// deleteLocalSession removes one local session. deleteLocalSession 删除一个本地会话。
func deleteLocalSession(sessionID string) {
	localSessions.mu.Lock()
	defer localSessions.mu.Unlock()
	delete(localSessions.values, sessionID)
}

// deleteLocalSessionsByLoginID removes all local sessions for a login ID. deleteLocalSessionsByLoginID 删除指定登录 ID 的全部本地会话。
func deleteLocalSessionsByLoginID(loginID string) {
	localSessions.mu.Lock()
	defer localSessions.mu.Unlock()
	for sessionID, session := range localSessions.values {
		if session.loginID == loginID {
			delete(localSessions.values, sessionID)
		}
	}
}
