package gozero

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/router"
)

// TestRuleBindingReusesSnapshot verifies that each matched handler keeps its original compiled policy. TestRuleBindingReusesSnapshot 验证路由处理器复用注册时的规则快照。
func TestRuleBindingReusesSnapshot(t *testing.T) {
	rule := RouteRule{Method: "GET", Path: "/users/:id", Roles: []string{"reader"}, Permissions: []string{"read"}}
	index, err := indexRules([]RouteRule{rule})
	if err != nil {
		t.Fatal(err)
	}
	rt := &ruleRouter{Router: router.NewRouter(), index: index}
	want := index[key(rule.Method, rule.Path)]
	if want == nil {
		t.Fatal("missing compiled policy")
	}
	calls := 0
	if err := rt.Handle(rule.Method, rule.Path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		got, ok := r.Context().Value(rt).(*policy)
		if !ok || got != want {
			t.Fatal("handler did not reuse the bound policy")
		}
		if !slices.Equal(got.request.Roles, []string{"reader"}) || !slices.Equal(got.request.Permissions, []string{"read"}) {
			t.Fatalf("registration retained mutable input: %+v", got.request)
		}
	})); err != nil {
		t.Fatal(err)
	}

	// Requests must not depend on another lookup in the registration index. 注册后处理请求无需再次查询规则索引。
	clear(index)
	rule.Roles[0], rule.Permissions[0] = "admin", "delete"
	for _, url := range []string{"/users/1", "/users/2?format=json", "/users/42/"} {
		rt.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", url, nil))
	}
	if calls != 3 {
		t.Fatalf("matched %d requests", calls)
	}
}

// TestInvalidRouteRules rejects invalid native policy fields before serving requests. TestInvalidRouteRules 验证原生路由规则中的无效字段在接收请求前被拒绝。
func TestInvalidRouteRules(t *testing.T) {
	for _, rule := range []RouteRule{
		{AuthType: "  "}, {AuthType: ":"}, {Service: "  "}, {Service: "a|b"}, {Service: "a", Level: -1},
		{Level: 2}, {RoleLogic: "XOR"}, {PermissionLogic: "not"}, {Roles: []string{"admin", ""}}, {Permissions: []string{" "}},
	} {
		if _, err := rule.compile(); !errors.Is(err, derror.ErrInvalidParam) {
			t.Errorf("accepted %+v", rule)
		}
	}
}

// TestRouteCoverage rejects missing, duplicate, malformed and unused rules. TestRouteCoverage 拒绝缺失、重复、无效或多余规则。
func TestRouteCoverage(t *testing.T) {
	route := rest.Route{Method: "GET", Path: "/a", Handler: func(http.ResponseWriter, *http.Request) { t.Error("unbound handler executed") }}
	rule := RouteRule{Method: "GET", Path: "/a"}
	for _, rules := range [][]RouteRule{
		nil, {rule, rule},
		{{Method: "GET", Path: "/a", Level: 1}},
		{{Method: "GET", Path: "/a", RoleLogic: "bad"}},
		{rule, {Method: "POST", Path: "/a"}},
	} {
		if err := ValidateRoutes([]rest.Route{route}, rules); !errors.Is(err, derror.ErrInvalidParam) {
			t.Fatalf("accepted %+v", rules)
		}
	}
	if err := ValidateRoutes([]rest.Route{{Method: "get", Path: "/a"}}, []RouteRule{rule}); !errors.Is(err, derror.ErrInvalidParam) {
		t.Errorf("invalid registered method accepted: %v", err)
	}
	s := newServer(t, WithAccessRules(nil))
	s.AddRoute(route)
	if _, err := rest.NewServerless(s); err == nil {
		t.Error("missing rule did not stop binding")
	}
	s = newServer(t, WithAccessRules([]RouteRule{rule}, WithManager(nil)))
	s.AddRoute(route)
	if _, err := rest.NewServerless(s); !errors.Is(err, derror.ErrManagerNotFound) {
		t.Fatalf("invalid fixed manager did not stop binding: %v", err)
	}
	s = newServer(t, WithAccessRules([]RouteRule{rule}), rest.WithRouter(router.NewRouter()))
	s.AddRoute(route)
	srv, err := rest.NewServerless(s)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.Serve(w, httptest.NewRequest("GET", "/a", nil))
	if w.Code != 400 {
		t.Fatalf("replaced router returned %d", w.Code)
	}
}

// TestParameterConflicts rejects identical parameter patterns but keeps exact route names for binding. TestParameterConflicts 拒绝等价参数模板，绑定时仍核对参数名。
func TestParameterConflicts(t *testing.T) {
	rules := []RouteRule{
		{Method: "GET", Path: "/users/:id", Auth: true},
		{Method: "GET", Path: "/users/:name/"},
	}
	routes := []rest.Route{{Method: "GET", Path: "/users/:id"}, {Method: "GET", Path: "/users/:name"}}
	if err := ValidateRoutes(routes, rules); !errors.Is(err, derror.ErrInvalidParam) {
		t.Fatalf("ambiguous rules accepted: %v", err)
	}
	if err := ValidateRoutes(routes[:1], rules[1:]); !errors.Is(err, derror.ErrInvalidParam) {
		t.Fatalf("renamed path variable accepted: %v", err)
	}
	rules[1].Method, routes[1].Method = "POST", "POST"
	if err := ValidateRoutes(routes, rules); err != nil {
		t.Fatal(err)
	}
	rules[1], routes[1] = RouteRule{Method: "GET", Path: "/users/me"}, rest.Route{Method: "GET", Path: "/users/me"}
	if err := ValidateRoutes(routes, rules); err != nil {
		t.Fatal(err)
	}
}
