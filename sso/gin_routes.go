package sso

import (
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
)

// ginRoute uses an empty method for the center protocol handlers that check methods themselves. ginRoute 的空方法表示由中心协议处理器自行检查请求方法。
type ginRoute struct {
	method  string
	path    string
	handler gin.HandlerFunc
}

// methods shares Gin's nine Any methods between conflict checks and center registration. methods 让冲突检查与中心注册共用 Gin Any 的九种请求方法。
func (r ginRoute) methods() []string {
	if r.method != "" {
		return []string{r.method}
	}
	return []string{
		http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodHead, http.MethodOptions, http.MethodDelete, http.MethodConnect, http.MethodTrace,
	}
}

// centerRoutes shares protocol and optional message routes across registration APIs. centerRoutes 让注册入口共用协议路由和可选消息路由。
func (h *HTTPServer) centerRoutes() []ginRoute {
	e := h.options.Endpoints
	routes := []ginRoute{
		{"", e.Authorize, h.HandleAuthorize}, {"", e.Token, h.HandleToken},
		{"", e.Introspect, h.HandleIntrospect}, {"", e.UserInfo, h.HandleUserInfo},
		{"", e.Revoke, h.HandleRevoke}, {"", e.Logout, h.HandleLogout},
	}
	if h.options.receivesMessages() {
		routes = append(routes, ginRoute{http.MethodPost, e.Message, h.handleMessage})
	}
	return routes
}

// mountRoutes checks every path and method before modifying the caller's engine. mountRoutes 在修改调用方引擎前检查所有路径和方法。
func mountRoutes(router *gin.Engine, routes []ginRoute) error {
	if router == nil {
		return configError("Routes", "a Gin engine is required", nil)
	}
	existing := router.Routes()
	for i, route := range routes {
		path, ok := literalRoutePath(route.path)
		if !ok || (router.UseRawPath && path != route.path) {
			return configError("Routes", "requires a clean absolute literal path compatible with Gin routing", nil)
		}
		methods := route.methods()
		for _, other := range existing {
			if !slices.Contains(methods, other.Method) {
				continue
			}
			prefix, _, wildcard := strings.Cut(other.Path, "/*")
			if other.Path == path || wildcard && strings.HasPrefix(path, prefix+"/") {
				return configError("Routes", "conflicts with an existing Gin route", nil)
			}
		}
		for _, other := range routes[:i] {
			if other.path != path {
				continue
			}
			for _, method := range other.methods() {
				if slices.Contains(methods, method) {
					return configError("Routes", "duplicate SSO route", nil)
				}
			}
		}
		routes[i].path = path
	}
	for _, route := range routes {
		router.Match(route.methods(), route.path, route.handler)
	}
	return nil
}

// RegisterWithLogin mounts the public center endpoints and GET/POST login page on a Gin engine. RegisterWithLogin 在 Gin 引擎挂载中心公开端点及登录页 GET 和 POST 路由。
func (h *HTTPServer) RegisterWithLogin(router *gin.Engine, centerURL string, page gin.HandlerFunc, authenticate CenterLoginFunc) error {
	login, err := h.LoginHandler(centerURL, authenticate)
	if err != nil {
		return err
	}
	if page == nil {
		return configError("LoginPage", "a login page handler is required", nil)
	}

	// LoginHandler has validated both URLs. Only the protocol endpoints are relative to the center base. LoginHandler 已校验两个地址，仅协议端点相对中心基础地址拼接。
	base, _ := url.Parse(centerURL)
	if h.options.LogoutOrigin != "" && browserRequestOrigin(h.options.LogoutOrigin) != normalizedHTTPOrigin(base) {
		return configError("LogoutOrigin", "must match the public center origin", nil)
	}
	target, _ := url.Parse(h.options.LoginPageURL)
	if target.RawQuery != "" || target.ForceQuery || strings.Contains(h.options.LoginPageURL, "#") {
		return configError("LoginPageURL", "automatic login routes require a URL without query or fragment", nil)
	}

	prefix := strings.TrimRight(base.EscapedPath(), "/")
	routes := h.centerRoutes()
	for i := range routes {
		routes[i].path = prefix + routes[i].path
	}
	routes = append(routes, ginRoute{http.MethodGet, target.EscapedPath(), page}, ginRoute{http.MethodPost, target.EscapedPath(), login})
	return mountRoutes(router, routes)
}

// BrowserRoutes selects optional application routes. Empty paths leave those routes unmounted. BrowserRoutes 选择应用端可选路由，路径为空时不挂载该路由。
type BrowserRoutes struct {
	// Messages enables a signed POST receiver for the configured client message path. Messages 在配置的应用消息路径启用签名 POST 接收。
	Messages *ClientMessages
	// Login starts a browser login via GET. Login 通过 GET 发起浏览器登录。
	Login string
	// LoginReturnTo is the fixed local landing page after explicit login, defaulting to /. LoginReturnTo 是主动登录后的固定本地落地页，默认值为 /。
	LoginReturnTo string
	// ApplicationLogout handles local logout via POST. Lightweight pattern two only clears the host cookie. ApplicationLogout 通过 POST 处理本地退出，轻量模式二仅清除本域 Cookie。
	ApplicationLogout string
	// ApplicationReturnTo is the local landing page after terminal logout, defaulting to /. ApplicationReturnTo 是终端退出后的本地落地页，默认值为 /。
	ApplicationReturnTo string
	// BrowserLogout starts confirmed browser logout via POST. BrowserLogout 通过 POST 发起当前浏览器退出确认。
	BrowserLogout string
	// AccountLogout starts confirmed account logout via POST for full sessions in patterns two and three. AccountLogout 在使用完整会话的模式二、三通过 POST 发起账号全端退出确认。
	AccountLogout string
	// LogoutReturnTo is the registered local landing path for confirmed logout. LogoutReturnTo 是中心确认退出后已登记的本地落地路径。
	LogoutReturnTo string
}

// validateLanding compares decoded paths without changing the original redirect or its query. validateLanding 比较解码路径，不改变原始跳转地址及查询参数。
func validateLanding(field, returnTo, callbackPath, loginPath string) error {
	if returnTo == "" {
		return nil
	}
	if !validBrowserReturnTo(returnTo) {
		return configError(field, "requires a local return path", ErrInvalidReturnTo)
	}
	target, _ := url.Parse(returnTo)
	landing := path.Clean(target.Path)
	if landing == callbackPath {
		return configError(field, "cannot return to the login callback", ErrInvalidReturnTo)
	}
	if landing == loginPath {
		return configError(field, "cannot return to the login entry", ErrInvalidReturnTo)
	}
	return nil
}

// RegisterRoutes mounts managed callbacks and selected login, logout and message routes on a Gin engine. RegisterRoutes 在 Gin 引擎挂载托管回调及选定的登录、退出和消息路由。
func (b *BrowserClient) RegisterRoutes(router *gin.Engine, options BrowserRoutes) error {
	if b == nil || b.shared == nil {
		return configError("BrowserRoutes", "a managed browser client is required", ErrBrowserConfig)
	}
	cfg := b.app.config
	var routes []ginRoute
	var callbackPath string
	if b.shared.Deployment != DeploymentSharedCookie {
		callback, _ := url.Parse(b.options.CallbackURL)
		callbackPath = callback.Path
		routes = append(routes, ginRoute{http.MethodGet, callback.EscapedPath(), b.CallbackHandler(nil)})
	}
	if options.Messages != nil {
		handler, err := b.app.MessageHandler(*options.Messages)
		if err != nil {
			return err
		}
		routes = append(routes, ginRoute{http.MethodPost, cfg.Endpoints.ClientMessage, handler})
	}
	if b.shared.Deployment == DeploymentHTTP {
		notify, _ := url.Parse(cfg.LogoutCallbackURL)
		if browserRequestOrigin(b.origin) != normalizedHTTPOrigin(notify) {
			return configError("LogoutCallbackURL", "automatic notification routes require the application origin", ErrInvalidCallbackURL)
		}
		routes = append(routes, ginRoute{http.MethodPost, notify.EscapedPath(), b.LogoutCallbackHandler()})
	}

	if options.Login != "" {
		loginPath, _ := literalRoutePath(options.Login)
		if err := validateLanding("BrowserRoutes.LoginReturnTo", options.LoginReturnTo, callbackPath, loginPath); err != nil {
			return err
		}
		if b.shared.Deployment == DeploymentSharedCookie && sharedCookieDestination(b.shared.Cookie, b.origin+options.LoginReturnTo) == nil {
			return configError("BrowserRoutes.LoginReturnTo", "must be covered by the shared cookie", ErrInvalidReturnTo)
		}
		routes = append(routes, ginRoute{http.MethodGet, options.Login, func(c *gin.Context) {
			if err := b.BeginLogin(c, options.LoginReturnTo, nil); err != nil {
				browserWriteError(c, err)
			}
		}})
	}

	for _, logout := range []struct {
		path, returnTo string
		scope          LogoutScope
	}{
		{options.ApplicationLogout, options.ApplicationReturnTo, LogoutScopeApplication},
		{options.BrowserLogout, options.LogoutReturnTo, LogoutScopeBrowser},
		{options.AccountLogout, options.LogoutReturnTo, LogoutScopeAccount},
	} {
		if logout.path == "" {
			continue
		}
		if b.shared.Deployment == DeploymentSharedCookie && logout.scope != LogoutScopeBrowser {
			return configError("BrowserRoutes", "shared cookies only support browser logout", ErrLogoutScopeUnsupported)
		}
		if logout.scope == LogoutScopeAccount && usesSharedTokens(b.shared.Sessions) {
			return configError("BrowserRoutes.AccountLogout", "UUID sessions do not support account logout", ErrLogoutScopeUnsupported)
		}
		if logout.scope != LogoutScopeApplication && (!cfg.CheckSign || cfg.ReplayProtection == nil) {
			return configError("BrowserRoutes", "confirmed logout requires signing and replay protection", ErrLogoutScopeUnsupported)
		}
		if logout.returnTo != "" {
			field := "BrowserRoutes.LogoutReturnTo"
			if logout.scope == LogoutScopeApplication {
				field = "BrowserRoutes.ApplicationReturnTo"
			}
			if err := validateLanding(field, logout.returnTo, callbackPath, ""); err != nil {
				return err
			}

			// Confirmed logout returns only to a URL that can be registered at the center. 确认退出只允许返回中心可登记的地址。
			if logout.scope != LogoutScopeApplication && !validConfigURL(b.origin+logout.returnTo) {
				return configError("BrowserRoutes.LogoutReturnTo", "requires a registrable logout redirect", ErrInvalidReturnTo)
			}
		}
		if !browserCookiePathMatches(logout.path, b.shared.Cookie.Path) {
			return configError("BrowserRoutes", "session cookie must cover logout routes", ErrBrowserConfig)
		}
		routes = append(routes, ginRoute{http.MethodPost, logout.path, b.ScopedLogoutHandler(logout.scope, logout.returnTo)})
	}
	return mountRoutes(router, routes)
}

const ginLoginIDKey = "dtoken.sso.loginID" // Request-local identity. 请求内登录身份。

// RequireLogin protects Gin GET pages and makes the verified application identity available via CurrentLoginID. RequireLogin 保护 Gin 的 GET 页面，通过 CurrentLoginID 提供已验证的应用身份。
func (b *BrowserClient) RequireLogin() gin.HandlerFunc {
	return b.SharedSessionHandler(func(c *gin.Context, id string) {
		c.Set(ginLoginIDKey, id)
		c.Next()
	})
}

// CurrentLoginID returns the application identity set by RequireLogin or an empty string. CurrentLoginID 返回 RequireLogin 设置的应用登录身份，未设置时返回空字符串。
func CurrentLoginID(c *gin.Context) string {
	return c.GetString(ginLoginIDKey)
}
