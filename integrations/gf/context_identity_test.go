package gf

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Zany2/dtoken-go"
	jsoncodec "github.com/Zany2/dtoken-go/codec/json"
	derror "github.com/Zany2/dtoken-go/errors"
	"github.com/Zany2/dtoken-go/storage/memory"
	"github.com/gogf/gf/v2/net/ghttp"
)

type identityCodec struct {
	jsoncodec.JSONSerializer
	decodes int
}

// Decode counts deserialization during the request. Decode 统计请求期间的反序列化次数。
func (c *identityCodec) Decode(data []byte, target any) error {
	c.decodes++
	return c.JSONSerializer.Decode(data, target)
}

// TestMetaIdentityReads checks login and identity retrieval together. TestMetaIdentityReads 验证标签登录校验与身份读取的总开销。
func TestMetaIdentityReads(t *testing.T) {
	storage := &gfReviewStorage{Storage: memory.NewStorage()}
	codec := &identityCodec{}
	auth, err := dtoken.NewBuilder().AuthType("user").Storage(storage).SetCodec(codec).
		IsPrintBanner(false).IsLog(false).AutoRenew(false).AsyncEvent(false).BuildInstance()
	if err != nil {
		t.Fatal(err)
	}
	mgr := auth.Manager()
	t.Cleanup(mgr.CloseManager)
	gfReviewLogin(t, mgr, "profile-token")
	codec.decodes = 0
	reads := 0
	storage.inspect = func(context.Context) { reads++ }
	s := newGFRouteServer(t, func(s *ghttp.Server) {
		s.Group("/api", func(group *ghttp.RouterGroup) {
			group.Middleware(MetaAccessMiddleware(context.Background(), WithManager(mgr)))
			group.Bind(&metaController{})
		})
	})
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("Authorization", "Bearer profile-token")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "user:reader" || reads != 1 || codec.decodes != 0 {
		t.Fatalf("status=%d body=%q reads=%d decodes=%d, want 200 user:reader, one read and no decoding", rec.Code, rec.Body.String(), reads, codec.decodes)
	}
}

// TestIdentityBinding checks snapshot isolation and explicit revalidation. TestIdentityBinding 验证请求身份隔离和显式实时校验。
func TestIdentityBinding(t *testing.T) {
	ctx := context.Background()
	mgr := newGFReviewManager(t, "user", nil)
	other := newGFReviewManager(t, "admin", nil)
	const token = "identity-token"
	gfReviewLogin(t, mgr, token)
	r := &ghttp.Request{Request: httptest.NewRequest(http.MethodGet, "/", nil)}
	r.Header.Set("Authorization", "Bearer "+token)
	getDContext(r, mgr)

	missing := func(ctx context.Context) {
		t.Helper()
		if id, err := GetCurrentLoginIDByCtx(ctx); id != "" || !errors.Is(err, derror.ErrNotLogin) {
			t.Fatalf("unexpected identity: %q, %v", id, err)
		}
		if name, err := GetCurrentAuthTypeByCtx(ctx); name != "" || !errors.Is(err, derror.ErrNotLogin) {
			t.Fatalf("unexpected auth type: %q, %v", name, err)
		}
	}
	missing(nil)
	missing(r.Context())
	CheckLoginMiddleware(ctx, func(*ghttp.Request) {}, nil)(r)
	verified := r.Context()
	if err := mgr.Logout(ctx, token); err != nil {
		t.Fatal(err)
	}
	if id, err := GetCurrentLoginIDByCtx(verified); err != nil || id != "reader" {
		t.Fatalf("snapshot after logout: %q, %v", id, err)
	}
	if id, err := GetLoginIDByCtx(verified); err == nil || id != "" {
		t.Fatalf("live lookup after logout: %q, %v", id, err)
	}

	r.Header.Set("Authorization", "Bearer different-token")
	missing(verified)
	r.Header.Set("Authorization", "Bearer "+token)
	getDContext(r, other)
	missing(verified)
	missing(r.Context())
}

// TestIdentityRecheck isolates successive checks even when two managers accept the same token text. TestIdentityRecheck 验证两个体系使用相同 Token 文本时各次鉴权的身份隔离。
func TestIdentityRecheck(t *testing.T) {
	ctx := context.Background()
	user := newGFReviewManager(t, "user", nil)
	admin := newGFReviewManager(t, "admin", nil)
	const token = "shared-text"
	gfReviewLogin(t, user, token)
	if _, err := admin.LoginWithOptions(ctx, dtoken.ManagerLoginOptions{LoginID: "operator", Token: token}); err != nil {
		t.Fatal(err)
	}
	r := &ghttp.Request{Request: httptest.NewRequest(http.MethodGet, "/", nil)}
	r.Header.Set("Authorization", "Bearer "+token)
	check := CheckLoginMiddleware(ctx, func(*ghttp.Request) {}, nil)
	assertIdentity := func(ctx context.Context, wantID, wantType string, wantErr error) {
		t.Helper()
		id, name, err := GetCurrentIdentityByCtx(ctx)
		if id != wantID || name != wantType || !errors.Is(err, wantErr) {
			t.Fatalf("identity = (%q, %q, %v), want (%q, %q, %v)", id, name, err, wantID, wantType, wantErr)
		}
	}

	getDContext(r, user)
	check(r)
	type traceKey struct{}
	first := context.WithValue(r.Context(), traceKey{}, "trace")
	assertIdentity(first, "reader", "user:", nil)
	check(r)
	second := r.Context()
	assertIdentity(first, "", "", derror.ErrNotLogin)
	assertIdentity(second, "reader", "user:", nil)

	getDContext(r, admin)
	check(r)
	assertIdentity(second, "", "", derror.ErrNotLogin)
	assertIdentity(r.Context(), "operator", "admin:", nil)
	admin.CloseManager()
	assertIdentity(r.Context(), "", "", derror.ErrManagerNotFound)

	aborted := &ghttp.Request{Request: httptest.NewRequest(http.MethodGet, "/", nil)}
	aborted.Header.Set("Authorization", "Bearer "+token)
	scope := getDContext(aborted, user)
	check(aborted)
	assertIdentity(aborted.Context(), "reader", "user:", nil)
	scope.GetRequestContext().Abort()
	assertIdentity(aborted.Context(), "", "", derror.ErrNotLogin)
}

// TestIdentityAfterDeniedRole prevents earlier middleware results from leaking into a failed chain. TestIdentityAfterDeniedRole 验证后续角色检查失败时无法复用前一层身份。
func TestIdentityAfterDeniedRole(t *testing.T) {
	ctx := context.Background()
	mgr := newGFReviewManager(t, "user", nil)
	gfReviewLogin(t, mgr, "reader-token")
	r := &ghttp.Request{Request: httptest.NewRequest(http.MethodGet, "/", nil)}
	r.Header.Set("Authorization", "Bearer reader-token")
	getDContext(r, mgr)
	CheckLoginMiddleware(ctx, func(*ghttp.Request) {}, nil)(r)
	if id, err := GetCurrentLoginIDByCtx(r.Context()); err != nil || id != "reader" {
		t.Fatalf("verified login: %q, %v", id, err)
	}

	var denied error
	gfReviewExpectExit(t, r, CheckRoleMiddleware(ctx, []string{"admin"}, nil, func(r *ghttp.Request, err error) {
		denied = err
		if id, lookupErr := GetCurrentLoginIDByCtx(r.Context()); id != "" || !errors.Is(lookupErr, derror.ErrNotLogin) {
			t.Errorf("failed chain exposed %q, %v", id, lookupErr)
		}
	}))
	if !errors.Is(denied, derror.ErrRoleDenied) {
		t.Fatalf("role check: %v", denied)
	}
}
