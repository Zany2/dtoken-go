// @Author daixk 2025/12/22 15:56:00
package context

import (
	"context"
	"strings"

	adapter "github.com/Zany2/dtoken-go/contract"
	derror "github.com/Zany2/dtoken-go/errors"
	manager "github.com/Zany2/dtoken-go/internal/engine"
)

// Request token extraction constants 请求 Token 提取常量。
const (
	bearerScheme = "Bearer"
	authHeader   = "Authorization"
)

// DTokenContext defines current request dtoken context DTokenContext 定义当前请求 DToken 上下文
type DTokenContext struct {
	reqCtx          adapter.RequestContext
	manager         *manager.Manager
	capabilities    Capabilities
	managerResolver func(...string) (*manager.Manager, error)
}

// NewContext borrows bindings; token extraction and cookie operations require a request adapter, while standalone capabilities may omit the manager. NewContext 借用绑定；Token 提取和 Cookie 操作需要请求适配器，独立能力可不绑定管理器。
func NewContext(reqCtx adapter.RequestContext, mgr *manager.Manager) *DTokenContext {
	return &DTokenContext{
		reqCtx:  reqCtx,
		manager: mgr,
	}
}

// GetTokenValue gets token from current request GetTokenValue 从当前请求读取 Token
func (c *DTokenContext) GetTokenValue() string {
	token, _ := c.requireToken()
	return token
}

// requireToken validates bindings once before reading the enabled token sources in priority order. requireToken 校验一次绑定后按优先级读取已启用的 Token 来源。
func (c *DTokenContext) requireToken() (string, error) {
	if err := c.requireRequest(); err != nil {
		return "", err
	}
	cfg := manager.RuntimeConfig(c.manager)

	if cfg.IsReadHeader {
		// Continue source lookup when the configured header contains no usable token. 配置请求头无法解析出 Token 时继续查找后续来源。
		if token := extractBearerToken(c.reqCtx.GetHeader(cfg.TokenName)); token != "" {
			return token, nil
		}
		if cfg.TokenName != authHeader {
			if token := extractBearerToken(c.reqCtx.GetHeader(authHeader)); token != "" {
				return token, nil
			}
		}
	}
	if cfg.IsReadCookie {
		if token := strings.TrimSpace(c.reqCtx.GetCookie(cfg.TokenName)); token != "" {
			return token, nil
		}
	}
	if cfg.IsReadQuery {
		if token := strings.TrimSpace(c.reqCtx.GetQuery(cfg.TokenName)); token != "" {
			return token, nil
		}
	}
	if cfg.IsReadBody {
		if token := strings.TrimSpace(c.reqCtx.GetPostForm(cfg.TokenName)); token != "" {
			return token, nil
		}
	}

	return "", derror.ErrNotLogin
}

// GetRequestContext returns raw request context GetRequestContext 获取原始请求上下文
func (c *DTokenContext) GetRequestContext() adapter.RequestContext {
	return c.reqCtx
}

// WithRequestContext copies the scope for a new adapter without changing the parent request. WithRequestContext 为新适配器复制作用域，不修改父请求。
func (c *DTokenContext) WithRequestContext(reqCtx adapter.RequestContext) *DTokenContext {
	scoped := *c
	scoped.reqCtx = reqCtx
	return &scoped
}

// GetManager returns related manager GetManager 获取关联的认证管理器
func (c *DTokenContext) GetManager() *manager.Manager {
	return c.manager
}

// WithManagerResolver preserves an explicit registry for subsequent request checks. WithManagerResolver 为后续请求检查保留显式注册表。
func (c *DTokenContext) WithManagerResolver(resolver func(...string) (*manager.Manager, error)) *DTokenContext {
	if resolver != nil {
		c.managerResolver = resolver
	}
	return c
}

// GetManagerResolver returns the registry bound to this request. GetManagerResolver 返回此请求绑定的注册表。
func (c *DTokenContext) GetManagerResolver() func(...string) (*manager.Manager, error) {
	return c.managerResolver
}

// boundManager maps uninitialized bindings to nil for the engine's nil-safe lifecycle checks. boundManager 将未初始化的绑定视为 nil，复用引擎的空指针安全生命周期检查。
func (c *DTokenContext) boundManager() *manager.Manager {
	if c == nil || manager.RuntimeConfig(c.manager) == nil {
		return nil
	}
	return c.manager
}

// requireRequest validates authentication bindings before touching request data. requireRequest 在访问请求数据前校验认证绑定。
func (c *DTokenContext) requireRequest() error {
	if c.boundManager().IsClosed() {
		return derror.ErrManagerNotFound
	}
	if isNilBinding(c.reqCtx) {
		return derror.ErrInvalidParam
	}
	return nil
}

// currentLoginID resolves login ID from current token currentLoginID 通过当前 Token 解析登录 ID
func (c *DTokenContext) currentLoginID(ctx context.Context) (string, error) {
	token, err := c.requireToken()
	if err != nil {
		return "", err
	}
	return c.manager.GetLoginID(ctx, token)
}

// setTokenCookie writes current token cookie setTokenCookie 写入当前 Token Cookie
func (c *DTokenContext) setTokenCookie(token string) {
	if token == "" {
		return
	}
	c.setCookie(token, c.tokenCookieMaxAge())
}

// clearTokenCookie clears current token cookie clearTokenCookie 清理当前 Token Cookie
func (c *DTokenContext) clearTokenCookie() {
	c.setCookie("", -1)
}

// setCookie writes token cookie with configured options setCookie 按配置写入 Token Cookie
func (c *DTokenContext) setCookie(value string, maxAge int64) {
	if c.requireRequest() != nil {
		return
	}
	cfg := manager.RuntimeConfig(c.manager)
	cookieCfg := cfg.CookieConfig
	if cookieCfg == nil {
		c.reqCtx.SetCookie(cfg.TokenName, value, int(maxAge), "/", "", false, true)
		return
	}
	c.reqCtx.SetCookieWithOptions(&adapter.CookieOptions{
		Name:     cfg.TokenName,
		Value:    value,
		MaxAge:   int(maxAge),
		Path:     cookieCfg.Path,
		Domain:   cookieCfg.Domain,
		Secure:   cookieCfg.Secure,
		HttpOnly: cookieCfg.HttpOnly,
		SameSite: string(cookieCfg.SameSite),
	})
}

// tokenCookieMaxAge returns configured cookie max age tokenCookieMaxAge 返回配置的 Cookie 最大有效期
func (c *DTokenContext) tokenCookieMaxAge() int64 {
	if c.requireRequest() != nil {
		return 0
	}
	cfg := manager.RuntimeConfig(c.manager)
	if cfg.CookieConfig == nil {
		return 0
	}
	return cfg.CookieConfig.MaxAge
}

// extractBearerToken accepts a raw token or a Bearer pair without building a field slice. extractBearerToken 接受单个原始 Token 或 Bearer 和 Token 两个字段，无需创建字段切片。
func extractBearerToken(auth string) string {
	var first, second string
	for field := range strings.FieldsSeq(auth) {
		switch {
		case first == "":
			first = field
		case second == "":
			second = field
		default:
			return ""
		}
	}
	if strings.EqualFold(first, bearerScheme) {
		return second
	}
	if second != "" {
		return ""
	}
	return first
}
