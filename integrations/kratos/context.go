// @Author daixk 2025/12/22 15:56:00
package kratos

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/internal/utils"
	"github.com/go-kratos/kratos/v2/transport"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

// KratosContext adapts request context KratosContext 适配 Kratos 请求上下文
type KratosContext struct {
	ctx     context.Context
	shared  *KratosContext // Derived transports share the original request's values and abort state. 派生传输共享原请求的值及中止状态。
	values  map[string]any
	mu      sync.RWMutex
	aborted bool
}

// Interface assertions keep request context contracts checked at compile time 接口断言在编译期检查请求上下文契约
var (
	_ adapter.RequestContext    = (*KratosContext)(nil)
	_ adapter.RequestContextExt = (*KratosContext)(nil)
)

// NewKratosContext creates request context adapter NewKratosContext 创建 Kratos 请求上下文适配器
func NewKratosContext(ctx context.Context) adapter.RequestContext {
	if ctx == nil {
		ctx = context.Background()
	}
	return &KratosContext{ctx: ctx}
}

// requestState keeps the lock and mutable data on one adapter across transport changes. requestState 在传输切换时将锁与可变数据保留在同一个适配器上。
func (k *KratosContext) requestState() *KratosContext {
	if k.shared != nil {
		return k.shared
	}
	return k
}

// Get implements adapter.RequestContext Get 实现 adapter.RequestContext 接口
func (k *KratosContext) Get(key string) (any, bool) {
	k = k.requestState()
	k.mu.RLock()
	defer k.mu.RUnlock()

	if k.values == nil {
		return nil, false
	}

	value, exists := k.values[key]
	return value, exists
}

// GetHeaders implements adapter.RequestContext GetHeaders 实现 adapter.RequestContext 接口
func (k *KratosContext) GetHeaders() map[string][]string {
	headers := make(map[string][]string)
	if request := k.GetRawRequest(); request != nil {
		for key, values := range request.Header {
			headers[key] = append([]string(nil), values...)
		}
		return headers
	}

	if tr, ok := transport.FromServerContext(k.ctx); ok {
		header := tr.RequestHeader()
		for _, key := range header.Keys() {
			headers[key] = append([]string(nil), header.Values(key)...)
		}
	}

	return headers
}

// GetHeader implements adapter.RequestContext GetHeader 实现 adapter.RequestContext 接口
func (k *KratosContext) GetHeader(key string) string {
	if request := k.GetRawRequest(); request != nil {
		return request.Header.Get(key)
	}
	if tr, ok := transport.FromServerContext(k.ctx); ok {
		return tr.RequestHeader().Get(key)
	}
	return ""
}

// GetQuery implements adapter.RequestContext GetQuery 实现 adapter.RequestContext 接口
func (k *KratosContext) GetQuery(key string) string {
	if request := k.GetRawRequest(); request != nil && request.URL != nil {
		return request.URL.Query().Get(key)
	}
	return ""
}

// GetQueryAll implements adapter.RequestContext GetQueryAll 实现 adapter.RequestContext 接口
func (k *KratosContext) GetQueryAll() map[string][]string {
	if request := k.GetRawRequest(); request != nil && request.URL != nil {
		// URL.Query already returns a fresh map. URL.Query 已返回独立的参数映射。
		return request.URL.Query()
	}
	return make(map[string][]string)
}

// GetPostForm implements adapter.RequestContext GetPostForm 实现 adapter.RequestContext 接口
func (k *KratosContext) GetPostForm(key string) string {
	request := k.GetRawRequest()
	if request == nil {
		return ""
	}

	// Let PostFormValue parse multipart as well as URL-encoded bodies. 由 PostFormValue 解析 multipart 和 URL 编码请求体，不混入 Query。
	return request.PostFormValue(key)
}

// GetCookie implements adapter.RequestContext GetCookie 实现 adapter.RequestContext 接口
func (k *KratosContext) GetCookie(key string) string {
	request := k.GetRawRequest()
	if request == nil {
		return ""
	}

	cookie, err := request.Cookie(key)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// GetBody implements adapter.RequestContext GetBody 实现 adapter.RequestContext 接口
func (k *KratosContext) GetBody() ([]byte, error) {
	request := k.GetRawRequest()
	if request == nil {
		return nil, nil
	}
	return utils.ReadAndRestoreBody(&request.Body)
}

// GetClientIP implements adapter.RequestContext GetClientIP 实现 adapter.RequestContext 接口
func (k *KratosContext) GetClientIP() string {
	// Proxy middleware must validate forwarding headers before normalizing the peer address. 代理中间件应先验证转发头，再规范化连接地址。
	var remoteAddr string
	if request := k.GetRawRequest(); request != nil {
		remoteAddr = request.RemoteAddr
	} else if p, ok := peer.FromContext(k.ctx); ok && p.Addr != nil {
		remoteAddr = p.Addr.String()
	}

	remoteAddr = strings.TrimSpace(remoteAddr)
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}

	return remoteAddr
}

// GetMethod implements adapter.RequestContext GetMethod 实现 adapter.RequestContext 接口
func (k *KratosContext) GetMethod() string {
	if request := k.GetRawRequest(); request != nil {
		return request.Method
	}
	return ""
}

// GetPath implements adapter.RequestContext GetPath 实现 adapter.RequestContext 接口
func (k *KratosContext) GetPath() string {
	tr, ok := transport.FromServerContext(k.ctx)
	if !ok {
		return ""
	}
	if tr.Kind() == transport.KindHTTP {
		if httpTr, ok := tr.(khttp.Transporter); ok {
			if request := httpTr.Request(); request != nil && request.URL != nil {
				return request.URL.Path
			}
		}
		return ""
	}
	return tr.Operation()
}

// GetURL implements adapter.RequestContext GetURL 实现 adapter.RequestContext 接口
func (k *KratosContext) GetURL() string {
	if request := k.GetRawRequest(); request != nil && request.URL != nil {
		return request.URL.String()
	}
	return ""
}

// GetUserAgent implements adapter.RequestContext GetUserAgent 实现 adapter.RequestContext 接口
func (k *KratosContext) GetUserAgent() string {
	return k.GetHeader("User-Agent")
}

// IsTLS implements adapter.RequestContext IsTLS 实现 adapter.RequestContext 接口
func (k *KratosContext) IsTLS() bool {
	if request := k.GetRawRequest(); request != nil {
		return request.TLS != nil
	}
	if p, ok := peer.FromContext(k.ctx); ok {
		switch p.AuthInfo.(type) {
		case credentials.TLSInfo, *credentials.TLSInfo:
			return true
		}
	}
	return false
}

// SetStatusCode implements adapter.RequestContext SetStatusCode 实现 adapter.RequestContext 接口
func (k *KratosContext) SetStatusCode(code int) {
	if writer := k.GetRawResponseWriter(); writer != nil {
		writer.WriteHeader(code)
	}
}

// SetHeader implements adapter.RequestContext SetHeader 实现 adapter.RequestContext 接口
func (k *KratosContext) SetHeader(key, value string) {
	if writer := k.GetRawResponseWriter(); writer != nil {
		writer.Header().Set(key, value)
		return
	}
	if tr, ok := transport.FromServerContext(k.ctx); ok {
		tr.ReplyHeader().Set(key, value)
	}
}

// Write implements adapter.RequestContext Write 实现 adapter.RequestContext 接口
func (k *KratosContext) Write(data []byte) (int, error) {
	writer := k.GetRawResponseWriter()
	if writer == nil {
		return 0, http.ErrNotSupported
	}
	return writer.Write(data)
}

// SetCookie implements adapter.RequestContext SetCookie 实现 adapter.RequestContext 接口
func (k *KratosContext) SetCookie(name, value string, maxAge int, path, domain string, secure, httpOnly bool) {
	writer := k.GetRawResponseWriter()
	if writer == nil {
		return
	}
	http.SetCookie(writer, &http.Cookie{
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
func (k *KratosContext) SetCookieWithOptions(options *adapter.CookieOptions) {
	writer := k.GetRawResponseWriter()
	if writer == nil {
		return
	}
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
	case "None":
		cookie.SameSite = http.SameSiteNoneMode
	}

	http.SetCookie(writer, cookie)
}

// Set implements adapter.RequestContext Set 实现 adapter.RequestContext 接口
func (k *KratosContext) Set(key string, value any) {
	k = k.requestState()
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.values == nil {
		k.values = make(map[string]any)
	}

	k.values[key] = value
}

// GetString implements adapter.RequestContext GetString 实现 adapter.RequestContext 接口
func (k *KratosContext) GetString(key string) string {
	value, exists := k.Get(key)
	if !exists {
		return ""
	}

	str, ok := value.(string)
	if !ok {
		return ""
	}
	return str
}

// GetRequired returns a context value or ErrKeyNotFound when missing. GetRequired 返回上下文值，不存在时返回 ErrKeyNotFound。
func (k *KratosContext) GetRequired(key string) (any, error) {
	value, ok := k.Get(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", derror.ErrKeyNotFound, key)
	}
	return value, nil
}

// Abort implements adapter.RequestContext Abort 实现 adapter.RequestContext 接口
func (k *KratosContext) Abort() {
	k = k.requestState()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.aborted = true
}

// IsAborted implements adapter.RequestContext IsAborted 实现 adapter.RequestContext 接口
func (k *KratosContext) IsAborted() bool {
	k = k.requestState()
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.aborted
}

// JSON implements adapter.RequestContextExt JSON 实现 adapter.RequestContextExt 接口
func (k *KratosContext) JSON(code int, value any) error {
	writer := k.GetRawResponseWriter()
	if writer == nil {
		return http.ErrNotSupported
	}

	k.SetHeader("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(code)
	return json.NewEncoder(writer).Encode(value)
}

// GetRawRequest implements adapter.RequestContextExt GetRawRequest 实现 adapter.RequestContextExt 接口
func (k *KratosContext) GetRawRequest() *http.Request {
	if tr, ok := transport.FromServerContext(k.ctx); ok {
		if httpTr, ok := tr.(khttp.Transporter); ok {
			return httpTr.Request()
		}
	}
	return nil
}

// GetRawResponseWriter implements adapter.RequestContextExt GetRawResponseWriter 实现 adapter.RequestContextExt 接口
func (k *KratosContext) GetRawResponseWriter() http.ResponseWriter {
	writer, ok := khttp.ResponseWriterFromServerContext(k.ctx)
	if !ok {
		return nil
	}
	return writer
}
