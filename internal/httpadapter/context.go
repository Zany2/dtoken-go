// Package httpadapter adapts standard HTTP requests for shared authentication checks. httpadapter 包将标准 HTTP 请求适配到共用鉴权逻辑。
package httpadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
)

// Context adapts request context Context 适配 HTTP 请求上下文
type Context struct {
	w       http.ResponseWriter
	r       *http.Request
	aborted bool
}

// Interface assertions keep request context contracts checked at compile time 接口断言在编译期检查请求上下文契约
var (
	_ adapter.RequestContext    = (*Context)(nil)
	_ adapter.RequestContextExt = (*Context)(nil)
)

// NewContext creates request context adapter NewContext 创建请求上下文适配器
func NewContext(w http.ResponseWriter, r *http.Request) Context {
	return Context{
		w: w,
		r: r,
	}
}

// Get implements adapter.RequestContext Get 实现 adapter.RequestContext 接口
func (c *Context) Get(key string) (interface{}, bool) {
	value := c.r.Context().Value(key)
	return value, value != nil
}

// GetHeaders implements adapter.RequestContext GetHeaders 实现 adapter.RequestContext 接口
func (c *Context) GetHeaders() map[string][]string {
	return c.r.Header
}

// GetHeader implements adapter.RequestContext GetHeader 实现 adapter.RequestContext 接口
func (c *Context) GetHeader(key string) string {
	return c.r.Header.Get(key)
}

// GetQuery implements adapter.RequestContext GetQuery 实现 adapter.RequestContext 接口
func (c *Context) GetQuery(key string) string {
	return c.r.URL.Query().Get(key)
}

// GetQueryAll implements adapter.RequestContext GetQueryAll 实现 adapter.RequestContext 接口
func (c *Context) GetQueryAll() map[string][]string {
	return c.r.URL.Query()
}

// GetPostForm implements adapter.RequestContext GetPostForm 实现 adapter.RequestContext 接口
func (c *Context) GetPostForm(key string) string {
	return c.r.PostFormValue(key)
}

// GetCookie implements adapter.RequestContext GetCookie 实现 adapter.RequestContext 接口
func (c *Context) GetCookie(key string) string {
	cookie, err := c.r.Cookie(key)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// GetBody implements adapter.RequestContext GetBody 实现 adapter.RequestContext 接口
func (c *Context) GetBody() ([]byte, error) {
	return utils.ReadAndRestoreBody(&c.r.Body)
}

// GetClientIP implements adapter.RequestContext GetClientIP 实现 adapter.RequestContext 接口
func (c *Context) GetClientIP() string {
	// Trusted proxy middleware must normalize RemoteAddr before adaptation. 可信代理中间件应在适配前规范化 RemoteAddr，避免信任客户端伪造的请求头。
	host, _, err := net.SplitHostPort(c.r.RemoteAddr)
	if err == nil {
		return host
	}
	return c.r.RemoteAddr
}

// GetMethod implements adapter.RequestContext GetMethod 实现 adapter.RequestContext 接口
func (c *Context) GetMethod() string {
	return c.r.Method
}

// GetPath implements adapter.RequestContext GetPath 实现 adapter.RequestContext 接口
func (c *Context) GetPath() string {
	if c.r == nil || c.r.URL == nil {
		return ""
	}
	return c.r.URL.Path
}

// GetURL implements adapter.RequestContext GetURL 实现 adapter.RequestContext 接口
func (c *Context) GetURL() string {
	return c.r.URL.String()
}

// GetUserAgent implements adapter.RequestContext GetUserAgent 实现 adapter.RequestContext 接口
func (c *Context) GetUserAgent() string {
	return c.r.UserAgent()
}

// IsTLS implements adapter.RequestContext IsTLS 实现 adapter.RequestContext 接口
func (c *Context) IsTLS() bool {
	return c.r.TLS != nil
}

// SetStatusCode implements adapter.RequestContext SetStatusCode 实现 adapter.RequestContext 接口
func (c *Context) SetStatusCode(code int) {
	c.w.WriteHeader(code)
}

// SetHeader implements adapter.RequestContext SetHeader 实现 adapter.RequestContext 接口
func (c *Context) SetHeader(key, value string) {
	c.w.Header().Set(key, value)
}

// Write implements adapter.RequestContext Write 实现 adapter.RequestContext 接口
func (c *Context) Write(data []byte) (int, error) {
	return c.w.Write(data)
}

// SetCookie implements adapter.RequestContext SetCookie 实现 adapter.RequestContext 接口
func (c *Context) SetCookie(name, value string, maxAge int, path, domain string, secure, httpOnly bool) {
	http.SetCookie(c.w, &http.Cookie{
		Name:     name,
		Value:    value,
		MaxAge:   maxAge,
		Path:     path,
		Domain:   domain,
		Secure:   secure,
		HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode,
	})
}

// SetCookieWithOptions implements adapter.RequestContext SetCookieWithOptions 实现 adapter.RequestContext 接口
func (c *Context) SetCookieWithOptions(options *adapter.CookieOptions) {
	cookie := &http.Cookie{
		Name:     options.Name,
		Value:    options.Value,
		MaxAge:   options.MaxAge,
		Path:     options.Path,
		Domain:   options.Domain,
		Secure:   options.Secure,
		HttpOnly: options.HttpOnly,
		SameSite: http.SameSiteLaxMode,
	}

	switch options.SameSite {
	case "Strict":
		cookie.SameSite = http.SameSiteStrictMode
	case "Lax":
		cookie.SameSite = http.SameSiteLaxMode
	case "None":
		cookie.SameSite = http.SameSiteNoneMode
	}

	http.SetCookie(c.w, cookie)
}

// Set implements adapter.RequestContext Set 实现 adapter.RequestContext 接口
func (c *Context) Set(key string, value interface{}) {
	c.r = c.r.WithContext(context.WithValue(c.r.Context(), key, value))
}

// GetString implements adapter.RequestContext GetString 实现 adapter.RequestContext 接口
func (c *Context) GetString(key string) string {
	value := c.r.Context().Value(key)
	if value == nil {
		return ""
	}
	str, ok := value.(string)
	if !ok {
		return ""
	}
	return str
}

// GetRequired returns a context value or ErrKeyNotFound when missing. GetRequired 返回上下文值，不存在时返回 ErrKeyNotFound。
func (c *Context) GetRequired(key string) (any, error) {
	value, ok := c.Get(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", derror.ErrKeyNotFound, key)
	}
	return value, nil
}

// Abort implements adapter.RequestContext Abort 实现 adapter.RequestContext 接口
func (c *Context) Abort() {
	c.aborted = true
}

// IsAborted implements adapter.RequestContext IsAborted 实现 adapter.RequestContext 接口
func (c *Context) IsAborted() bool {
	return c.aborted
}

// JSON implements adapter.RequestContextExt JSON 实现 adapter.RequestContextExt 接口
func (c *Context) JSON(code int, v any) error {
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(code)
	return json.NewEncoder(c.w).Encode(v)
}

// GetRawRequest implements adapter.RequestContextExt GetRawRequest 实现 adapter.RequestContextExt 接口
func (c *Context) GetRawRequest() *http.Request {
	return c.r
}

// GetRawResponseWriter implements adapter.RequestContextExt GetRawResponseWriter 实现 adapter.RequestContextExt 接口
func (c *Context) GetRawResponseWriter() http.ResponseWriter {
	return c.w
}
