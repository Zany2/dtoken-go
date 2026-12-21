package sso

import (
	"context"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// CenterLoginFunc returns a verified login ID, an empty ID for rejected credentials, or an error for service failures. CenterLoginFunc 返回已验证的登录 ID，凭据不符返回空 ID，服务故障返回错误。
type CenterLoginFunc func(ctx context.Context, name, password string) (string, error)

// LoginHandler builds the optional Gin POST handler for the center's own login form. LoginHandler 构造可选的中心同源登录表单 Gin POST 处理器。
func (h *HTTPServer) LoginHandler(centerURL string, authenticate CenterLoginFunc) (gin.HandlerFunc, error) {
	if err := h.initializationError(); err != nil {
		return nil, err
	}
	if h.options.Sessions == nil || authenticate == nil {
		return nil, configError("LoginHandler", "requires Sessions and a business authenticator", nil)
	}
	authorize, err := joinURL(centerURL, h.options.Endpoints.Authorize)
	if err != nil || !validConfigURL(centerURL) || !validBrowserReturnTo(authorize.EscapedPath()) {
		return nil, configError("LoginHandler.CenterURL", "requires a valid public center base URL", nil)
	}
	origin := normalizedHTTPOrigin(authorize)
	page, err := url.Parse(h.options.LoginPageURL)
	if err != nil || h.options.LoginPageURL == "" || (page.IsAbs() && normalizedHTTPOrigin(page) != origin) || (!page.IsAbs() && !validBrowserReturnTo(h.options.LoginPageURL)) {
		return nil, configError("LoginPageURL", "requires a same-origin login page", nil)
	}
	cookie := h.options.Cookie
	logout, err := joinURL(centerURL, h.options.Endpoints.Logout)
	if err != nil || (cookie.Secure && authorize.Scheme != "https") ||
		!browserCookiePathMatches(authorize.EscapedPath(), cookie.Path) || !browserCookiePathMatches(logout.EscapedPath(), cookie.Path) ||
		(cookie.Domain != "" && !sharedCookieCovers(cookie, authorize.String())) {
		return nil, configError("LoginHandler.Cookie", "must cover the center authorization and logout endpoints", nil)
	}

	return func(c *gin.Context) {
		r := c.Request
		browserHeaders(c.Writer)
		if r.Method != http.MethodPost {
			c.Header("Allow", http.MethodPost)
			browserWriteError(c, ErrMethodNotAllowed)
			return
		}
		if !sameBrowserOrigin(r, origin) {
			writeTextError(c, http.StatusForbidden, "invalid login origin")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
			browserWriteError(c, ErrInvalidRequest)
			return
		}
		if err := parseRequestForm(r, h.options.RequestLimits); err != nil {
			browserWriteError(c, err)
			return
		}
		p, form := h.options.Params, r.PostForm
		if len(form) != 3 || len(form[p.Name]) != 1 || len(form[p.Password]) != 1 || len(form[p.Back]) != 1 ||
			form.Get(p.Name) == "" || form.Get(p.Password) == "" {
			browserWriteError(c, ErrInvalidRequest)
			return
		}

		// Recheck the original authorization without consuming its nonce before the redirect. 恢复原授权请求前先校验，随机值留给授权端点消费。
		back := form.Get(p.Back)
		if err := h.validateLoginReturn(r.Context(), back, authorize.EscapedPath()); err != nil {
			writeTextError(c, statusFromError(err), "invalid login request")
			return
		}
		current, err := h.centerSession(r)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		if current != nil {
			c.Redirect(http.StatusSeeOther, back)
			return
		}

		id, err := authenticate(r.Context(), form.Get(p.Name), form.Get(p.Password))
		if err != nil || r.Context().Err() != nil {
			writeTextError(c, http.StatusServiceUnavailable, "login service unavailable")
			return
		}
		if id == "" {
			writeTextError(c, http.StatusUnauthorized, "invalid credentials")
			return
		}

		// Only the verified subject can become a center session. 仅为业务验证通过的主体创建中心会话。
		deadline := time.Now().Add(cookie.MaxAge)
		session, err := h.options.Sessions.Create(r.Context(), SessionCreate{LoginID: id, ExpiresAt: deadline})
		if err != nil || r.Context().Err() != nil || session == nil || session.LoginID != id || session.Grant != nil || session.Token == "" || !utf8.ValidString(session.Token) {
			writeTextError(c, http.StatusServiceUnavailable, "cannot create center session")
			return
		}
		if limit := session.deadline(); !limit.IsZero() && limit.Before(deadline) {
			deadline = limit
		}
		options := cookie
		options.HTTPOnly = true
		options.MaxAge = time.Until(deadline)
		if options.MaxAge <= 0 {
			writeTextError(c, http.StatusServiceUnavailable, "center session expired")
			return
		}
		setLoginCookieUntil(c.Writer, options, session.Token, deadline)
		c.Redirect(http.StatusSeeOther, back)
	}, nil
}

// validateLoginReturn restricts form navigation to the configured authorization route and a registered application. validateLoginReturn 将表单回跳限制在配置的授权路径和已登记应用。
func (h *HTTPServer) validateLoginReturn(ctx context.Context, back, authorizePath string) error {
	path, query, ok := strings.Cut(back, "?")
	if !ok || path != authorizePath || strings.Contains(back, "#") || !validBrowserReturnTo(back) {
		return ErrInvalidRequest
	}
	if int64(len(query)) > h.options.RequestLimits.MaxQueryBytes {
		return ErrRequestTooLarge
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return ErrInvalidRequest
	}
	if err := h.verifyRequest(ctx, values, ActionAuthorize, false); err != nil {
		return err
	}
	p := h.options.Params
	id := values.Get(p.Client)
	if id == "" && h.options.AllowAnonymousClient {
		id = ClientAnonymous
	}
	if id == "" {
		return ErrInvalidRequest
	}
	client, err := h.server.getClient(ctx, id)
	if err != nil {
		return err
	}
	if !h.server.isValidRedirectURI(client, values.Get(p.Redirect)) {
		return ErrInvalidRequest
	}
	if client.SharedStore || client.IndependentCallbackURL != "" {
		return h.validateTerminalAuthorization(client, values)
	}
	if client.SharedCookie || values.Has(p.Deployment) {
		return h.validateSharedAuthorization(client, values)
	}
	return nil
}

// sameBrowserOrigin compares the browser's Origin with the configured public origin. sameBrowserOrigin 将浏览器来源与配置的公开来源比较。
func sameBrowserOrigin(r *http.Request, origin string) bool {
	return origin != "" && len(r.Header.Values("Origin")) == 1 && browserRequestOrigin(r.Header.Get("Origin")) == origin && r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

// SharedSessionHandler protects GET pages in managed deployments and leaves permissions to the app. SharedSessionHandler 保护三种托管模式的 GET 页面，资源权限由应用判断。
func (b *BrowserClient) SharedSessionHandler(next func(*gin.Context, string)) gin.HandlerFunc {
	return func(c *gin.Context) {
		browserHeaders(c.Writer)
		if b == nil || b.shared == nil || next == nil {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		r := c.Request
		if r.Method != http.MethodGet {
			c.Header("Allow", http.MethodGet)
			browserWriteError(c, ErrMethodNotAllowed)
			return
		}
		if !browserCookiePathMatches(r.URL.EscapedPath(), b.shared.Cookie.Path) {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		info, err := b.ResolveSession(r)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		if info != nil {
			// Keep Origin available to same-origin logout forms. 允许同源注销表单携带 Origin。
			c.Header("Referrer-Policy", "same-origin")
			next(c, info.LoginID)
			return
		}

		// Preserve the application path and query only in browser-bound state. 仅在浏览器绑定状态中保留应用路径和查询串。
		c.Abort()
		if err := b.BeginLogin(c, r.URL.RequestURI(), nil); err != nil {
			browserWriteError(c, err)
		}
	}
}
