package gf

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/gogf/gf/v2/net/ghttp"
	"github.com/gogf/gf/v2/util/gmeta"
)

// TestMetaRuleCache checks concurrent route reuse and isolation from other handlers. TestMetaRuleCache 验证并发访问同一路由时复用规则且与其他处理器隔离。
func TestMetaRuleCache(t *testing.T) {
	var cache sync.Map
	ctrl := &metaController{}
	export := &ghttp.HandlerItem{}
	export.Info.Type = reflect.TypeOf(ctrl.Export)

	// GoFrame wraps the registered handler with path values for each match. GoFrame 为匹配到的处理器附加各自的路径参数。
	var rules [32]*metaRule
	var wg sync.WaitGroup
	for i := range rules {
		wg.Add(1)
		go func() {
			defer wg.Done()
			route := &ghttp.HandlerItemParsed{Handler: export, Values: map[string]string{"id": strconv.Itoa(i)}}
			rules[i] = loadMetaRule(&cache, route)
		}()
	}
	wg.Wait()
	for _, rule := range rules {
		if rule == nil || rule != rules[0] || rule.err != nil || rule.access.RoleLogic != LogicOr || rule.access.PermissionLogic != LogicAnd {
			t.Fatalf("unexpected export rule: %+v", rule)
		}
	}

	invalid := &ghttp.HandlerItem{}
	invalid.Info.Type = reflect.TypeOf(ctrl.Invalid)
	route := &ghttp.HandlerItemParsed{Handler: invalid}
	bad := loadMetaRule(&cache, route)
	if bad == nil || !errors.Is(bad.err, derror.ErrInvalidParam) || loadMetaRule(&cache, route) != bad {
		t.Fatalf("invalid route must keep its own rejection: %+v", bad)
	}
}

// BenchmarkMetaRuleLookup compares a warm route with full tag parsing. BenchmarkMetaRuleLookup 对比路由缓存命中与完整标签解析的成本。
func BenchmarkMetaRuleLookup(b *testing.B) {
	route := &ghttp.HandlerItemParsed{Handler: &ghttp.HandlerItem{}}
	route.Handler.Info.Type = reflect.TypeOf((&metaController{}).Export)
	b.Run("parse", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			parseMetaRule(gmeta.Data(route.Handler.Info.Type.In(1)))
		}
	})
	b.Run("cached", func(b *testing.B) {
		var cache sync.Map
		loadMetaRule(&cache, route)
		b.ReportAllocs()
		for b.Loop() {
			loadMetaRule(&cache, route)
		}
	})
}

// TestMetaRule verifies implicit authentication and independent grant groups. TestMetaRule 验证隐式登录要求和独立的授权分组。
func TestMetaRule(t *testing.T) {
	for _, tags := range []map[string]string{nil, {"auth": "false"}, {"disable": "false"}, {"authType": "admin"}} {
		if rule := parseMetaRule(tags); rule.err != nil || rule.request.CheckLogin {
			t.Errorf("public tags %v: %+v", tags, rule)
		}
	}
	for key, value := range map[string]string{"role": "admin", "permission": "read", "disable": "true", "auth": "true", "service": "comment"} {
		if rule := parseMetaRule(map[string]string{key: value}); rule.err != nil || !rule.request.CheckLogin {
			t.Errorf("%s should require login: %+v", key, rule)
		}
	}
	rule := parseMetaRule(map[string]string{"role": "admin & editor & admin", "permission": "user:read | user:write"})
	if rule.err != nil || rule.access.RoleLogic != LogicAnd || rule.access.PermissionLogic != LogicOr ||
		!slices.Equal(rule.request.Roles, []string{"admin", "editor"}) ||
		!slices.Equal(rule.request.Permissions, []string{"user:read", "user:write"}) {
		t.Fatalf("unexpected combined rule: %+v", rule)
	}
}

// TestMetaServiceRule checks the independent service and device switches. TestMetaServiceRule 验证服务封禁与设备封禁可独立配置。
func TestMetaServiceRule(t *testing.T) {
	for _, tags := range []map[string]string{{"service": "comment"}, {"service": " comment ", "level": "0", "disable": "false"}} {
		rule := parseMetaRule(tags)
		if rule.err != nil || !rule.request.CheckLogin || rule.request.CheckDisable || rule.access.Service != "comment" || rule.access.Level != 0 {
			t.Fatalf("service tags %v: %+v", tags, rule)
		}
	}
	rule := parseMetaRule(map[string]string{"service": "comment", "level": "2", "disable": "true"})
	if rule.err != nil || !rule.request.CheckLogin || !rule.request.CheckDisable || rule.access.Level != 2 {
		t.Fatalf("combined restrictions: %+v", rule)
	}
}

// TestMetaInvalidRules rejects conflicting or malformed declarations. TestMetaInvalidRules 拒绝冲突或格式错误的声明。
func TestMetaInvalidRules(t *testing.T) {
	for _, tags := range []map[string]string{
		{"auth": "ture"}, {"disable": "1"}, {"authType": " "}, {"authType": ":"},
		{"auth": "false", "permission": "read"}, {"auth": "false", "role": "admin"},
		{"auth": "false", "disable": "true"},
		{"auth": "false", "service": "comment"}, {"service": " "}, {"service": "a|b"}, {"service": "a&b"},
		{"level": "0"}, {"level": "2", "disable": "true"}, {"service": "comment", "level": ""},
		{"service": "comment", "level": "-1"}, {"service": "comment", "level": "2.5"},
		{"service": "comment", "level": "999999999999999999999999"},
		{"role": ""}, {"role": "a|b&c"}, {"role": "a||b"}, {"role": "&reader"},
		{"permission": "a& "}, {"permission": "(a|b)"}, {"permission": "a,b"},
	} {
		if err := parseMetaRule(tags).err; !errors.Is(err, derror.ErrInvalidParam) {
			t.Errorf("invalid tags %v: %v", tags, err)
		}
	}
}
