package sso

import (
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	actionScopedLogout  = "sso.logout.start"   // Signed navigation to the confirmation page. 前往确认页的签名请求。
	actionConfirmLogout = "sso.logout.confirm" // Separate nonce for the same-origin form. 同源确认表单使用独立随机值。
)

// logoutLink binds the signed request to the initiating login without transmitting its identifier. logoutLink 将签名请求绑定到发起登录，不传输关联标识。
func logoutLink(clientID string, scope LogoutScope, subject, link string) url.Values {
	return url.Values{"purpose": {"sso.logout.link.v1"}, "client": {clientID}, "scope": {string(scope)}, "subject": {subject}, "link": {link}}
}

// logoutStart binds navigation to one center login without exposing its identity. logoutStart 将确认页导航绑定至一次中心登录，不暴露身份。
func logoutStart(p ParamNames, secret, clientID string, scope LogoutScope, subject, link string) url.Values {
	return url.Values{
		p.Client: {clientID}, p.LogoutScope: {string(scope)},
		p.Back: {NewSigner(secret).Sign(logoutLink(clientID, scope, subject, link))},
	}
}

// retryLogoutURL offers a fresh confirmation instead of issuing a Ticket for an already revoked grant. retryLogoutURL 为已撤销的授权重新提供退出确认，避免签发无法使用的 Ticket。
func (h *HTTPServer) retryLogoutURL(r *http.Request, client *Client, grant *SessionGrant) (string, error) {
	key := h.server.logoutRetryKey(grant.CenterID, grant.CenterSessionID, grant.ClientID)
	raw, err := readBindingBytes(r.Context(), h.server.storage, key)
	if err != nil || raw == nil {
		return "", err
	}
	scope := LogoutScope(raw)
	if scope != LogoutScopeBrowser && scope != LogoutScopeAccount {
		return "", ErrSerializeFailed
	}
	secret, err := h.signingSecret(client)
	if err != nil {
		return "", err
	}
	p := h.options.Params
	values := logoutStart(p, secret, grant.ClientID, scope, grant.CenterID, grant.CenterSessionID)
	if client.LogoutRedirectURI != "" {
		values.Set(p.Redirect, client.LogoutRedirectURI)
	}
	values = h.options.ReplayProtection.stamp(values, p, actionScopedLogout)
	values = NewSignerWithParams(secret, p).AttachSign(values)

	// Preserve the center mount prefix, including a validated login form return. 保留中心挂载前缀，登录表单使用已经校验的回跳路径。
	path := r.URL.EscapedPath()
	if r.Method == http.MethodPost {
		path, _, _ = strings.Cut(r.PostForm.Get(p.Back), "?")
	}
	prefix, ok := strings.CutSuffix(path, h.options.Endpoints.Authorize)
	if !ok || !validBrowserReturnTo(prefix+h.options.Endpoints.Logout) {
		return "", ErrInvalidRequest
	}
	return h.options.LogoutOrigin + prefix + h.options.Endpoints.Logout + "?" + values.Encode(), nil
}

// ScopedLogoutHandler handles same-origin application POSTs with an explicit scope and optional registered return path. ScopedLogoutHandler 处理指定退出范围及可选登记返回路径的应用同源 POST。
func (b *BrowserClient) ScopedLogoutHandler(scope LogoutScope, returnTo string) gin.HandlerFunc {
	if b != nil && b.shared != nil && scope == LogoutScopeApplication && b.shared.Deployment != DeploymentSharedCookie {
		return b.LogoutHandler(nil, false, returnTo)
	}
	return func(c *gin.Context) {
		r := c.Request
		browserHeaders(c.Writer)
		if b == nil || b.shared == nil {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		if !b.validLogoutPost(c) {
			return
		}
		if scope != LogoutScopeBrowser && (scope != LogoutScopeAccount || b.shared.Deployment == DeploymentSharedCookie || usesSharedTokens(b.shared.Sessions)) {
			writeTextError(c, http.StatusConflict, ErrLogoutScopeUnsupported.Error())
			return
		}
		cfg := b.app.config
		if !cfg.CheckSign || cfg.ReplayProtection == nil {
			browserWriteError(c, ErrBrowserConfig)
			return
		}
		if returnTo != "" && !validBrowserReturnTo(returnTo) {
			browserWriteError(c, ErrInvalidReturnTo)
			return
		}

		// Defer every revocation until the center has matched this login and confirmed intent. 中心核对本次登录并确认用户意图后再撤销。
		info, err := b.ResolveSession(r)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		if info == nil {
			browserWriteError(c, ErrSharedSession)
			return
		}
		subject, link := info.LoginID, info.CenterSessionID
		if g := info.Grant; g != nil {
			subject, link = g.CenterID, g.CenterSessionID
		}
		if link == "" {
			writeTextError(c, http.StatusConflict, ErrLogoutScopeUnsupported.Error())
			return
		}
		p := cfg.Params
		values := logoutStart(p, cfg.SecretKey, cfg.ClientID, scope, subject, link)
		if returnTo != "" {
			values.Set(p.Redirect, b.origin+returnTo)
		}
		target, err := b.app.buildServerURL(cfg.Endpoints.Logout, actionScopedLogout, values)
		if err != nil {
			browserWriteError(c, err)
			return
		}
		c.Redirect(http.StatusSeeOther, target)
	}
}

// validLogoutPost rejects cross-site application requests before any local or global action. validLogoutPost 在本地或全局退出前拒绝跨站请求。
func (b *BrowserClient) validLogoutPost(c *gin.Context) bool {
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", http.MethodPost)
		browserWriteError(c, ErrMethodNotAllowed)
		return false
	}
	if !sameBrowserOrigin(c.Request, browserRequestOrigin(b.origin)) {
		writeTextError(c, http.StatusForbidden, "invalid logout origin")
		return false
	}
	return true
}

// handleScopedLogout verifies both navigation and confirmation against the current center cookie. handleScopedLogout 用当前中心 Cookie 校验导航和确认请求。
func (h *HTTPServer) handleScopedLogout(c *gin.Context) {
	r := c.Request
	browserHeaders(c.Writer)
	p, values := h.options.Params, r.Form
	reject := func(err error) { h.writeHTTPError(c, statusFromError(err), err) }
	scope := LogoutScope(values.Get(p.LogoutScope))
	if h.options.LogoutOrigin == "" || (scope != LogoutScopeBrowser && scope != LogoutScopeAccount) {
		reject(ErrLogoutScopeUnsupported)
		return
	}
	action := actionScopedLogout
	if r.Method == http.MethodPost {
		if !sameBrowserOrigin(r, browserRequestOrigin(h.options.LogoutOrigin)) {
			h.writeHTTPError(c, http.StatusForbidden, ErrInvalidRequest)
			return
		}
		action = actionConfirmLogout
	}
	if len(r.PostForm) != 0 {
		reject(ErrInvalidRequest)
		return
	}
	for key := range values {
		switch key {
		case p.Client, p.LogoutScope, p.Back, p.Redirect, p.Action, p.Nonce, p.Timestamp, p.Sign:
		default:
			reject(ErrInvalidRequest)
			return
		}
	}
	if err := h.verifyRequest(r.Context(), values, action, false); err != nil {
		reject(err)
		return
	}

	client, err := h.server.getClient(r.Context(), values.Get(p.Client))
	if err != nil {
		reject(err)
		return
	}
	if client.ClientID == ClientAnonymous || !acceptsSessionClient(h.options.Sessions, client) || !client.SharedCookie && !client.SharedStore && client.IndependentCallbackURL == "" {
		reject(ErrLogoutScopeUnsupported)
		return
	}
	if (client.SharedCookie || usesSharedTokens(h.options.Sessions)) && scope != LogoutScopeBrowser {
		reject(ErrLogoutScopeUnsupported)
		return
	}
	redirect := values.Get(p.Redirect)
	if redirect != "" && (redirect != client.LogoutRedirectURI || !trustedLogoutTarget(client, redirect)) {
		reject(ErrInvalidRedirectURI)
		return
	}

	session, err := h.centerSession(r)
	if err != nil {
		reject(err)
		return
	}
	if session == nil || session.Token == "" || session.CenterSessionID == "" {
		h.writeHTTPError(c, http.StatusUnauthorized, ErrSharedSession)
		return
	}
	secret, verification, err := h.signingKeys(client)
	if err != nil {
		reject(err)
		return
	}
	proof := logoutLink(client.ClientID, scope, session.LoginID, session.CenterSessionID)
	proof.Set(DefaultParamNames().Sign, values.Get(p.Back))
	if !verifyProtocolSignature(proof, DefaultParamNames(), secret, verification) {
		reject(ErrClientMismatch)
		return
	}
	if r.Method == http.MethodGet {
		// A fresh form nonce allows another confirmation after partial delivery. 刷新确认页产生新随机值，允许部分投递失败后重新确认。
		form := h.options.ReplayProtection.stamp(values, p, actionConfirmLogout)
		form = NewSignerWithParams(secret, p).AttachSign(form)
		label := "退出当前浏览器的所有应用"
		if scope == LogoutScopeAccount {
			label = "退出该账号在所有设备上的全部应用"
		}
		c.Header("Referrer-Policy", "same-origin")
		c.Header("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>确认退出</title><h1>确认退出</h1><form method="post" action="?`+html.EscapeString(form.Encode())+`"><button>`+label+`</button></form></html>`))
		return
	}
	if err := h.options.ReplayProtection.claim(r.Context(), values, p, action); err != nil {
		reject(err)
		return
	}
	h.finishLogout(c, session, scope, redirect)
}
