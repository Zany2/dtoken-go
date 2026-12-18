package gf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Zany2/dtoken-go"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
)

type metaPublicReq struct {
	g.Meta `path:"/public" method:"get"`
}
type metaLoginReq struct {
	g.Meta `path:"/me" method:"get" auth:"true"`
}
type metaExportReq struct {
	g.Meta `path:"/export" method:"get" role:"admin|editor" permission:"read&export"`
}
type metaDisableReq struct {
	g.Meta `path:"/restricted" method:"get" disable:"true"`
}
type metaServiceReq struct {
	g.Meta `path:"/comment" method:"get" service:"comment"`
}
type metaServiceLevelReq struct {
	g.Meta `path:"/comments" method:"get" service:"comment" level:"2" disable:"true" role:"admin|editor" permission:"read"`
}
type metaAdminReq struct {
	g.Meta `path:"/admin" method:"get" authType:"admin" role:"admin"`
}
type metaScopeReq struct {
	g.Meta `path:"/scope" method:"get" authType:"admin"`
}
type metaInvalidReq struct {
	g.Meta `path:"/invalid" method:"get" permission:""`
}
type metaResponse struct{}
type metaController struct{}

// metaReached marks actual controller execution even if another middleware changes the status. metaReached 标记实际进入控制器，避免仅凭状态码推断放行。
func metaReached(ctx context.Context, value string) (*metaResponse, error) {
	r := g.RequestFromCtx(ctx)
	r.Response.Header().Set("X-Controller", "called")
	r.Response.Write(value)
	return &metaResponse{}, nil
}

func (*metaController) Public(ctx context.Context, _ *metaPublicReq) (*metaResponse, error) {
	if _, err := GetCurrentLoginIDByCtx(ctx); err == nil {
		return metaReached(ctx, "unexpected identity")
	}
	return metaReached(ctx, "public")
}

func (*metaController) Me(ctx context.Context, _ *metaLoginReq) (*metaResponse, error) {
	id, name, err := GetCurrentIdentityByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return metaReached(ctx, name+id)
}

func (*metaController) Export(ctx context.Context, _ *metaExportReq) (*metaResponse, error) {
	return metaReached(ctx, "export")
}

func (*metaController) Restricted(ctx context.Context, _ *metaDisableReq) (*metaResponse, error) {
	return metaReached(ctx, "restricted")
}

func (*metaController) Comment(ctx context.Context, _ *metaServiceReq) (*metaResponse, error) {
	return metaReached(ctx, "comment")
}

func (*metaController) Comments(ctx context.Context, _ *metaServiceLevelReq) (*metaResponse, error) {
	return metaReached(ctx, "comments")
}

func (*metaController) Admin(ctx context.Context, _ *metaAdminReq) (*metaResponse, error) {
	id, err := GetCurrentLoginIDByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return metaReached(ctx, id)
}

func (*metaController) Scope(ctx context.Context, _ *metaScopeReq) (*metaResponse, error) {
	if _, err := GetCurrentAuthTypeByCtx(ctx); err == nil {
		return metaReached(ctx, "unexpected identity")
	}
	mgr, err := GetManagerByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return metaReached(ctx, mgr.GetConfig().AuthType)
}

func (*metaController) Invalid(ctx context.Context, _ *metaInvalidReq) (*metaResponse, error) {
	return metaReached(ctx, "invalid")
}

// TestMetaAccessMiddleware exercises matched GoFrame controller metadata and request isolation. TestMetaAccessMiddleware 验证实际匹配的 GoFrame 控制器元数据及请求隔离。
func TestMetaAccessMiddleware(t *testing.T) {
	ctx := context.Background()
	user := newGFReviewManager(t, "", nil)
	admin := newGFReviewManager(t, "admin", nil)
	for _, mgr := range []*dtoken.Manager{user, admin} {
		if err := dtoken.SetManager(mgr); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { dtoken.DeleteManager(mgr.GetConfig().AuthType) })
	}
	login := func(mgr *dtoken.Manager, id string) string {
		t.Helper()
		token, err := mgr.Login(ctx, id, "web", "browser")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	editor := login(user, "editor")
	reader := login(user, "reader")
	operator := login(admin, "operator")
	if err := user.AddRoles(ctx, "editor", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	if err := user.AddPermissions(ctx, "editor", []string{"read"}); err != nil {
		t.Fatal(err)
	}
	if err := user.AddPermissions(ctx, "reader", []string{"read", "export"}); err != nil {
		t.Fatal(err)
	}
	if err := admin.AddRoles(ctx, "operator", []string{"admin"}); err != nil {
		t.Fatal(err)
	}

	s := newGFRouteServer(t, func(s *ghttp.Server) {
		bind := func(prefix string, opts ...AuthOption) {
			s.Group(prefix, func(group *ghttp.RouterGroup) {
				group.Middleware(MetaAccessMiddleware(ctx, opts...))
				group.Bind(&metaController{})
			})
		}
		bind("/api", WithManagerResolver(dtoken.GetManager))
		bind("/fixed", WithManager(user))
		bind("/fixed-mismatch", WithAuthType("admin"), WithManager(user))
		bind("/named", WithAuthType(" admin: "), WithManagerResolver(dtoken.GetManager))
		bind("/resolver-mismatch", WithAuthType(user.GetConfig().AuthType), WithManagerResolver(func(...string) (*dtoken.Manager, error) {
			return admin, nil
		}))
	})
	check := func(path, token string, status int, body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		called := rec.Header().Get("X-Controller") == "called"
		if rec.Code != status || called != (status == http.StatusOK) || called && rec.Body.String() != body {
			t.Fatalf("%s: status=%d called=%t body=%q, want %d %q", path, rec.Code, called, rec.Body.String(), status, body)
		}
	}
	check("/api/public", "", 200, "public")
	check("/api/public", editor, 200, "public")
	check("/api/me", "", 401, "")
	check("/api/me", editor, 200, "auth:editor")
	check("/api/me", reader, 200, "auth:reader")
	check("/api/export", "", 401, "")
	check("/api/export", editor, 403, "")
	if err := user.AddPermissions(ctx, "editor", []string{"export"}); err != nil {
		t.Fatal(err)
	}
	check("/api/export", editor, 200, "export")
	check("/api/export", reader, 403, "")

	// Cached declarations must observe changes to the account's service restriction. 缓存路由规则后仍要读取账号当前的服务封禁状态。
	check("/api/comment", "", 401, "")
	check("/api/comment", editor, 200, "comment")
	check("/api/comments", reader, 403, "")
	if err := user.DisableService(ctx, "editor", "comment", time.Minute); err != nil {
		t.Fatal(err)
	}
	check("/api/comment", editor, 403, "")
	check("/api/comment", reader, 200, "comment")
	check("/api/comments", editor, 200, "comments")
	if err := user.DisableServiceLevel(ctx, "editor", "comment", 2, time.Minute); err != nil {
		t.Fatal(err)
	}
	check("/api/comments", editor, 403, "")
	check("/api/restricted", editor, 200, "restricted")
	if err := user.UntieService(ctx, "editor", "comment"); err != nil {
		t.Fatal(err)
	}
	check("/api/comment", editor, 200, "comment")
	check("/api/comments", editor, 200, "comments")

	if err := user.DisableDeviceAndDeviceID(ctx, "editor", "web", "browser", time.Minute); err != nil {
		t.Fatal(err)
	}
	check("/api/restricted", editor, 403, "")
	check("/api/comment", editor, 200, "comment")
	check("/api/comments", editor, 403, "")
	check("/api/me", editor, 200, "auth:editor")
	check("/api/scope", "", 200, "admin:")
	check("/api/scope", operator, 200, "admin:")
	check("/api/admin", editor, 401, "")
	check("/api/admin", operator, 200, "operator")
	check("/fixed/admin", operator, 404, "")
	check("/fixed-mismatch/me", editor, 404, "")
	check("/resolver-mismatch/me", operator, 404, "")
	check("/resolver-mismatch/admin", operator, 200, "operator")
	check("/named/me", operator, 200, "admin:operator")
	check("/named/me", editor, 401, "")
	check("/named/public", "", 200, "public")
	check("/api/invalid", editor, 400, "")
}
