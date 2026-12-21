package sso

import (
	"context"
	"errors"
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
		!browserCookiePathMatches(page.EscapedPath(), cookie.Path) ||
		!browserCookiePathMatches(authorize.EscapedPath(), cookie.Path) || !browserCookiePathMatches(logout.EscapedPath(), cookie.Path) ||
		(cookie.Domain != "" && !sharedCookieCovers(cookie, authorize.String())) {
		return nil, configError("LoginHandler.Cookie", "must cover the login page, authorization and logout endpoints", nil)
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
		// A manually mounted POST can differ from the login page. 手动挂载的表单提交路径可能与登录页不同。
		if !browserCookiePathMatches(r.URL.EscapedPath(), cookie.Path) {
			browserWriteError(c, ErrBrowserConfig)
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

		// Check the original authorization before authentication and reserve its nonce for issuance. 认证前校验原授权请求，授权时再消费随机值。
		back := form.Get(p.Back)
		values, err := h.validateLoginReturn(r.Context(), back, authorize.EscapedPath())
		if err != nil {
			if errors.Is(err, ErrRequestExpired) {
				writeTextError(c, http.StatusUnauthorized, "login request expired, return to the application and restart login")
				return
			}
			writeTextError(c, statusFromError(err), "invalid login request")
			return
		}
		current, err := h.centerSession(r)
		if err != nil {
			browserWriteError(c, err)
			return
		}

		deployment := Deployment(values.Get(p.Deployment))
		direct := deployment == DeploymentSharedCookie || deployment == DeploymentHTTP || usesSharedTokens(h.options.Sessions)
		authorization := r
		if direct && deployment != DeploymentSharedCookie && h.options.AuthorizationExtra != nil {
			// Give the hook the authorization URL without the password form. 仅向授权钩子提供授权地址，隔离登录密码表单。
			authorization, err = http.NewRequestWithContext(r.Context(), http.MethodGet, authorize.Scheme+"://"+authorize.Host+back, nil)
			if err != nil {
				browserWriteError(c, ErrInvalidRequest)
				return
			}
			authorization.RequestURI, authorization.RemoteAddr, authorization.TLS = back, r.RemoteAddr, r.TLS

			// Preserve business headers, excluding form metadata and login credentials. 保留业务请求头，排除表单元数据与登录凭据。
			authorization.Header = r.Header.Clone()
			for _, name := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Content-Type", "Content-Length", "Content-Encoding", "Transfer-Encoding", "Expect"} {
				authorization.Header.Del(name)
			}
		}
		if current != nil {
			if direct {
				if authorization != r {
					// Reuse only the verified center cookie, including its original deadline. 仅复用已验证的中心 Cookie，并保留原截止时间。
					verified, err := r.Cookie(cookie.Name)
					if err != nil {
						browserWriteError(c, ErrSharedSession)
						return
					}
					authorization.AddCookie(verified)
				}
				h.finishAuthorization(c, authorization, values, current, nil)
				return
			}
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

		// Engine login can replace other terminals. Claim the authorization nonce and check policy before changing them. 引擎登录可能顶替其他终端，先占用授权随机值并通过策略校验。
		if backend, ok := h.options.Sessions.(*authBackend); ok {
			session, err := newSharedBrowserSession(SessionCreate{LoginID: id}, backend.namespace, min(cookie.MaxAge, backend.maxAge))
			if err != nil {
				writeTextError(c, http.StatusServiceUnavailable, "cannot prepare center session")
				return
			}
			h.finishAuthorization(c, authorization, values, session, func() bool {
				return h.writeCenterCookie(c, session.Token, session.ExpiresAt)
			})
			return
		}

		// A rejected password leaves the form available for retry. 密码错误时保留表单的重试机会。
		replay := h.options.ReplayProtection
		loginKey, err := replay.claimLogin(r.Context(), values, p)
		if err != nil {
			writeTextError(c, statusFromError(err), "cannot resume login, return to the application and restart login")
			return
		}

		// Only the verified subject can become a center session. 仅为业务验证通过的主体创建中心会话。
		deadline := time.Now().Add(cookie.MaxAge)
		session, err := h.options.Sessions.Create(r.Context(), SessionCreate{LoginID: id, ExpiresAt: deadline})

		// Only this Create call owns an unpublished token. Reused logins never enter this block. 仅清理本次创建且尚未下发的令牌，复用会话不会进入此处。
		published := false
		if session != nil && session.Token != "" {
			defer func(token string) {
				if !published {
					discardUnpublishedSession(r.Context(), h.options.Sessions, token)
				}
			}(session.Token)
		}

		if err != nil && session == nil && replay != nil {
			// Permit retry after a failed write without releasing the authorization nonce. 会话写入失败时允许重试，保留原授权随机值的占用状态。
			cleanup, cancel := loginCleanupContext(r.Context())
			_ = replay.storage.Delete(cleanup, loginKey)
			cancel()
		}

		if err != nil || r.Context().Err() != nil || session == nil || session.LoginID != id || session.Grant != nil || session.Token == "" || !utf8.ValidString(session.Token) {
			writeTextError(c, http.StatusServiceUnavailable, "cannot create center session")
			return
		}

		if limit := session.deadline(); !limit.IsZero() && limit.Before(deadline) {
			deadline = limit
		}

		// Prepare one value for the authorization hook and the eventual browser response. 授权钩子和最终浏览器响应使用相同的 Cookie 值。
		value := session.Token
		if !usesUUIDCookie(h.options.Sessions) {
			value = encodeLoginIDCookie(value, cookie.SecretKey, deadline)
			if value == "" {
				browserWriteError(c, ErrSSOConfig)
				return
			}
		}
		if authorization != r {
			authorization.AddCookie(&http.Cookie{Name: cookie.Name, Value: value})
		}
		publish := func() bool {
			published = h.writeCenterCookie(c, value, deadline)
			return published
		}
		if direct {
			h.finishAuthorization(c, authorization, values, session, publish)
			return
		}
		if publish() {
			c.Redirect(http.StatusSeeOther, back)
		}
	}, nil
}

// writeCenterCookie publishes a verified login within its original session deadline. writeCenterCookie 在原会话期限内下发已验证的中心登录。
func (h *HTTPServer) writeCenterCookie(c *gin.Context, value string, deadline time.Time) bool {
	if err := c.Request.Context().Err(); err != nil {
		browserWriteError(c, err)
		return false
	}
	cookie := h.options.Cookie
	cookie.HTTPOnly = true
	cookie.MaxAge = time.Until(deadline)
	if cookie.MaxAge <= 0 {
		writeTextError(c, http.StatusServiceUnavailable, "center session expired")
		return false
	}
	writeSessionCookie(c.Writer, cookie, value, deadline)
	return true
}

// validateLoginReturn restricts form navigation to the configured authorization route and a registered application. validateLoginReturn 将表单回跳限制在配置的授权路径和已登记应用。
func (h *HTTPServer) validateLoginReturn(ctx context.Context, back, authorizePath string) (url.Values, error) {
	path, query, ok := strings.Cut(back, "?")
	if !ok || path != authorizePath || strings.Contains(back, "#") || !validBrowserReturnTo(back) {
		return nil, ErrInvalidRequest
	}
	if int64(len(query)) > h.options.RequestLimits.MaxQueryBytes {
		return nil, ErrRequestTooLarge
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, ErrInvalidRequest
	}
	if err := h.verifyRequest(ctx, values, ActionAuthorize, false); err != nil {
		return nil, err
	}

	p := h.options.Params
	if replay := h.options.ReplayProtection; replay != nil {
		if err := replay.checkUnused(ctx, replay.nonceKey(values, p, ActionAuthorize)); err != nil {
			return nil, err
		}
	}

	id := values.Get(p.Client)
	if id == "" && h.options.AllowAnonymousClient {
		id = ClientAnonymous
	}
	if id == "" {
		return nil, ErrInvalidRequest
	}
	client, err := h.server.getClient(ctx, id)
	if err != nil {
		return nil, err
	}
	if !acceptsSessionClient(h.options.Sessions, client) {
		return nil, ErrModeUnsupported
	}
	if client.SharedCookie {
		return values, h.validateSharedAuthorization(client, values)
	}
	if !h.server.isValidRedirectURI(client, values.Get(p.Redirect)) {
		return nil, ErrInvalidRequest
	}
	if client.SharedStore || client.IndependentCallbackURL != "" {
		if err := h.validateTerminalAuthorization(client, values); err != nil {
			return nil, err
		}
		return values, validatePKCEChallenge(values.Get(p.CodeChallenge), values.Get(p.CodeChallengeMethod), client.RequirePKCE)
	}
	if values.Has(p.Deployment) {
		return nil, ErrInvalidRequest
	}
	return values, nil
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
		loginID, err := b.ResolveLoginID(r)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		if loginID != "" {
			// Keep Origin available to same-origin logout forms. 允许同源注销表单携带 Origin。
			c.Header("Referrer-Policy", "same-origin")
			next(c, loginID)
			return
		}

		// BeginLogin preserves the page and query according to the deployment. BeginLogin 按部署方式保留业务路径和查询串。
		c.Abort()
		if err := b.beginLogin(c, r.URL.RequestURI(), nil, true); err != nil {
			browserWriteError(c, err)
		}
	}
}
