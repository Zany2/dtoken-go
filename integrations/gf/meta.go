package gf

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	derror "github.com/Zany2/dtoken-go/errors"
	authcheck "github.com/Zany2/dtoken-go/httpauth"
	"github.com/gogf/gf/v2/net/ghttp"
	"github.com/gogf/gf/v2/util/gmeta"
)

// metaRule contains only static route data, never a token or manager. metaRule 只保存静态路由规则，不保存 Token 或 Manager。
type metaRule struct {
	authType string
	request  authcheck.Request
	access   authcheck.AccessOptions
	err      error
}

// loadMetaRule caches static rules per registered handler, independent of path values. loadMetaRule 按注册的处理器缓存静态规则，不受路径参数影响。
func loadMetaRule(cache *sync.Map, route *ghttp.HandlerItemParsed) *metaRule {
	if route == nil || route.Handler == nil {
		return nil
	}
	handler := route.Handler
	cached, ok := cache.Load(handler)
	if !ok {
		// Publish the initializer before inspecting the signature so concurrent first requests share the work. 先发布初始化函数，让并发首请求共享一次反射解析。
		initRule := sync.OnceValue(func() *metaRule {
			fn := handler.Info.Type
			if fn == nil || fn.NumIn() != 2 {
				return nil
			}

			// GetMetaTag returns "" for both missing and explicitly empty tags. GetMetaTag 无法区分未声明和显式空值。
			return parseMetaRule(gmeta.Data(fn.In(1)))
		})
		cached, _ = cache.LoadOrStore(handler, initRule)
	}
	return cached.(func() *metaRule)()
}

// parseMetaRule infers login from any required grant or restriction check. parseMetaRule 在要求角色、权限或封禁检查时隐式启用登录校验。
func parseMetaRule(tags map[string]string) *metaRule {
	rule := &metaRule{}
	for _, key := range []string{"auth", "disable"} {
		if value, ok := tags[key]; ok && value != "true" && value != "false" {
			rule.err = fmt.Errorf("%w: g.Meta %s must be true or false", derror.ErrInvalidParam, key)
			return rule
		}
	}
	if name, ok := tags["authType"]; ok {
		rule.authType = strings.TrimSpace(name)
		if strings.Trim(rule.authType, ":") == "" {
			rule.err = fmt.Errorf("%w: empty g.Meta authType", derror.ErrInvalidParam)
			return rule
		}
	}

	if name, ok := tags["service"]; ok {
		rule.access.Service = strings.TrimSpace(name)
		if rule.access.Service == "" || strings.ContainsAny(rule.access.Service, "&|(),") {
			rule.err = fmt.Errorf("%w: g.Meta service requires one name", derror.ErrInvalidParam)
			return rule
		}
	}
	if value, ok := tags["level"]; ok {
		level, err := strconv.Atoi(strings.TrimSpace(value))
		if rule.access.Service == "" || err != nil || level < 0 {
			rule.err = fmt.Errorf("%w: g.Meta level requires service and a non-negative integer", derror.ErrInvalidParam)
			return rule
		}
		rule.access.Level = level
	}

	req := &rule.request
	req.Permissions, rule.access.PermissionLogic, rule.err = parseMetaList(tags, "permission")
	if rule.err != nil {
		return rule
	}
	req.Roles, rule.access.RoleLogic, rule.err = parseMetaList(tags, "role")
	if rule.err != nil {
		return rule
	}
	req.CheckDisable = tags["disable"] == "true"
	req.CheckLogin = tags["auth"] == "true" || rule.access.Service != "" || authcheck.NeedAuth(*req)
	if req.CheckLogin && tags["auth"] == "false" {
		rule.err = fmt.Errorf("%w: g.Meta auth=false conflicts with access requirements", derror.ErrInvalidParam)
	}
	return rule
}

// parseMetaList accepts one operator per group and rejects empty operands. parseMetaList 每组只允许一种运算符，拒绝空操作数。
func parseMetaList(tags map[string]string, key string) ([]string, LogicType, error) {
	value, ok := tags[key]
	if !ok {
		return nil, "", nil
	}
	separator, logic := "&", LogicAnd
	if strings.Contains(value, "|") {
		separator, logic = "|", LogicOr
	}
	var values []string
	for part := range strings.SplitSeq(value, separator) {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, "&|(),") {
			return nil, "", fmt.Errorf("%w: invalid g.Meta %s expression", derror.ErrInvalidParam, key)
		}
		if !slices.Contains(values, part) {
			values = append(values, part)
		}
	}
	return values, logic, nil
}
