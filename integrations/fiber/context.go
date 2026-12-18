// @Author daixk 2025/12/22 15:56:00
package fiber

import (
	"bytes"
	"fmt"
	"strings"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	gofiber "github.com/gofiber/fiber/v2"
)

// FiberContext adapts Fiber request context to DToken request context FiberContext 将 Fiber 请求上下文适配为 DToken 请求上下文。
type FiberContext struct {
	c       *gofiber.Ctx
	aborted bool
}

// Interface assertion keeps request context contract checked at compile time 接口断言在编译期检查请求上下文契约
var _ adapter.RequestContext = (*FiberContext)(nil)

// NewFiberContext creates a Fiber request context adapter NewFiberContext 创建 Fiber 请求上下文适配器。
func NewFiberContext(c *gofiber.Ctx) adapter.RequestContext {
	return &FiberContext{c: c}
}

// Get implements adapter.RequestContext Get 实现 adapter.RequestContext 接口。
func (f *FiberContext) Get(key string) (interface{}, bool) {
	value := f.c.Locals(key)
	return value, value != nil
}

// GetHeaders implements adapter.RequestContext GetHeaders 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetHeaders() map[string][]string {
	// Detach keys and values from fasthttp's pooled buffers. 将键和值从 fasthttp 的复用缓冲区中复制出来。
	headers := make(map[string][]string)
	f.c.Request().Header.VisitAll(func(key, value []byte) {
		name := string(key)
		headers[name] = append(headers[name], string(value))
	})
	return headers
}

// GetHeader implements adapter.RequestContext GetHeader 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetHeader(key string) string {
	// Token values may outlive Fiber's pooled request buffers during maintenance. Token 可能被异步维护任务持有，需要脱离 Fiber 复用的请求缓冲区。
	return strings.Clone(f.c.Get(key))
}

// GetQuery implements adapter.RequestContext GetQuery 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetQuery(key string) string {
	return strings.Clone(f.c.Query(key))
}

// GetQueryAll implements adapter.RequestContext GetQueryAll 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetQueryAll() map[string][]string {
	result := make(map[string][]string)
	f.c.Context().QueryArgs().VisitAll(func(key, value []byte) {
		name := string(key)
		result[name] = append(result[name], string(value))
	})
	return result
}

// GetPostForm implements adapter.RequestContext GetPostForm 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetPostForm(key string) string {
	// FormValue also reads query parameters; only inspect body fields here. FormValue 同时读取查询参数，此处仅检查请求体字段。
	if value := f.c.Context().PostArgs().Peek(key); len(value) > 0 {
		return string(value)
	}
	if form, err := f.c.MultipartForm(); err == nil && form != nil {
		if values := form.Value[key]; len(values) > 0 {
			return strings.Clone(values[0])
		}
	}
	return ""
}

// GetCookie implements adapter.RequestContext GetCookie 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetCookie(key string) string {
	return strings.Clone(f.c.Cookies(key))
}

// GetBody implements adapter.RequestContext GetBody 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetBody() ([]byte, error) {
	// Preserve raw bytes; Fiber Body decodes content and turns decode errors into body text. 保留原始字节；Fiber Body 会解压并将解压错误替换为正文。
	return bytes.Clone(f.c.BodyRaw()), nil
}

// GetClientIP implements adapter.RequestContext GetClientIP 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetClientIP() string {
	return strings.Clone(f.c.IP())
}

// GetMethod implements adapter.RequestContext GetMethod 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetMethod() string {
	return strings.Clone(f.c.Method())
}

// GetPath implements adapter.RequestContext GetPath 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetPath() string {
	return strings.Clone(f.c.Path())
}

// GetURL implements adapter.RequestContext GetURL 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetURL() string {
	return strings.Clone(f.c.OriginalURL())
}

// GetUserAgent implements adapter.RequestContext GetUserAgent 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetUserAgent() string {
	return f.GetHeader("User-Agent")
}

// IsTLS implements adapter.RequestContext IsTLS 实现 adapter.RequestContext 接口。
func (f *FiberContext) IsTLS() bool {
	return f.c.Secure()
}

// SetStatusCode implements adapter.RequestContext SetStatusCode 实现 adapter.RequestContext 接口。
func (f *FiberContext) SetStatusCode(code int) {
	f.c.Status(code)
}

// SetHeader implements adapter.RequestContext SetHeader 实现 adapter.RequestContext 接口。
func (f *FiberContext) SetHeader(key, value string) {
	f.c.Set(key, value)
}

// Write implements adapter.RequestContext Write 实现 adapter.RequestContext 接口。
func (f *FiberContext) Write(data []byte) (int, error) {
	return f.c.Write(data)
}

// SetCookie implements adapter.RequestContext SetCookie 实现 adapter.RequestContext 接口。
func (f *FiberContext) SetCookie(name, value string, maxAge int, path, domain string, secure, httpOnly bool) {
	f.c.Cookie(&gofiber.Cookie{
		Name:     name,
		Value:    value,
		MaxAge:   maxAge,
		Path:     path,
		Domain:   domain,
		Secure:   secure,
		HTTPOnly: httpOnly,
		SameSite: "Lax",
	})
}

// SetCookieWithOptions implements adapter.RequestContext SetCookieWithOptions 实现 adapter.RequestContext 接口。
func (f *FiberContext) SetCookieWithOptions(options *adapter.CookieOptions) {
	f.c.Cookie(&gofiber.Cookie{
		Name:     options.Name,
		Value:    options.Value,
		MaxAge:   options.MaxAge,
		Path:     options.Path,
		Domain:   options.Domain,
		Secure:   options.Secure,
		HTTPOnly: options.HttpOnly,
		SameSite: options.SameSite,
	})
}

// Set implements adapter.RequestContext Set 实现 adapter.RequestContext 接口。
func (f *FiberContext) Set(key string, value interface{}) {
	f.c.Locals(key, value)
}

// GetString implements adapter.RequestContext GetString 实现 adapter.RequestContext 接口。
func (f *FiberContext) GetString(key string) string {
	value, ok := f.c.Locals(key).(string)
	if !ok {
		return ""
	}
	return value
}

// GetRequired returns a context value or ErrKeyNotFound when missing. GetRequired 返回上下文值，不存在时返回 ErrKeyNotFound。
func (f *FiberContext) GetRequired(key string) (any, error) {
	value, ok := f.Get(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", derror.ErrKeyNotFound, key)
	}
	return value, nil
}

// Abort implements adapter.RequestContext Abort 实现 adapter.RequestContext 接口。
func (f *FiberContext) Abort() {
	f.aborted = true
}

// IsAborted implements adapter.RequestContext IsAborted 实现 adapter.RequestContext 接口。
func (f *FiberContext) IsAborted() bool {
	return f.aborted
}
