// Package main demonstrates GoFrame controller authorization with g.Meta. Package main 演示通过 g.Meta 为 GoFrame 控制器声明鉴权规则。
package main

import (
	"context"
	"log"

	"github.com/Zany2/dtoken-go"
	gfdt "github.com/Zany2/dtoken-go/integrations/gf"
	"github.com/gogf/gf/v2/frame/g"
	"github.com/gogf/gf/v2/net/ghttp"
)

// LoginReq is public and accepts no caller-supplied identity. LoginReq 为公开接口，不接受客户端指定的身份。
type LoginReq struct {
	g.Meta `path:"/login" method:"post"`
}

// LoginRes carries the demo token. LoginRes 返回演示 Token。
type LoginRes struct {
	// Token authenticates subsequent requests. Token 用于后续请求认证。
	Token string `json:"token"`
}

// ProfileReq requires a valid login. ProfileReq 只要求登录。
type ProfileReq struct {
	g.Meta `path:"/me" method:"get" auth:"true"`
}

// ProfileRes identifies the current account. ProfileRes 返回当前账号标识。
type ProfileRes struct {
	// LoginID identifies the authenticated user. LoginID 标识已登录用户。
	LoginID string `json:"loginId"`
	// AuthType identifies the account's authentication namespace. AuthType 标识账号所属的认证体系。
	AuthType string `json:"authType"`
}

// ExportReq requires either role and both permissions, and rejects export bans at level two or higher. ExportReq 要求任一角色和全部权限，导出服务封禁达到二级时拒绝访问。
type ExportReq struct {
	g.Meta `path:"/export" method:"get" role:"admin|editor" permission:"user:read&user:export" disable:"true" service:"export" level:"2"`
}

// ControllerV1 groups the example endpoints. ControllerV1 汇集示例接口。
type ControllerV1 struct{}

// Login uses a fixed local demo identity. Real applications verify credentials first. Login 使用本地演示身份，实际应用应先校验身份凭据。
func (*ControllerV1) Login(ctx context.Context, _ *LoginReq) (*LoginRes, error) {
	token, err := dtoken.LoginID(ctx, "demo")
	if err != nil {
		return nil, err
	}
	return &LoginRes{Token: token}, nil
}

// Profile reuses the middleware identity without another storage lookup. Profile 复用中间件确认的身份，避免再次查询存储。
func (*ControllerV1) Profile(ctx context.Context, _ *ProfileReq) (*ProfileRes, error) {
	id, authType, err := gfdt.GetCurrentIdentityByCtx(ctx)
	if err != nil {
		return nil, err
	}
	return &ProfileRes{LoginID: id, AuthType: authType}, nil
}

// Export returns a sample row after the middleware authorizes the request. Export 在中间件鉴权通过后返回示例数据。
func (*ControllerV1) Export(context.Context, *ExportReq) (*ExportRes, error) {
	return &ExportRes{Rows: []string{"demo"}}, nil
}

// ExportRes contains the exported rows. ExportRes 包含导出数据。
type ExportRes struct {
	// Rows contains the sample account identifiers. Rows 存放示例账号标识。
	Rows []string `json:"rows"`
}

func main() {
	// The local demo has a single editor account. 本地示例仅有一个编辑账号。
	auth, err := dtoken.NewBuilder().SetAccessProvider(dtoken.AccessProviderFunc{
		RoleFunc: func(context.Context, dtoken.AccessSubject) ([]string, error) {
			return []string{"editor"}, nil
		},
		PermissionFunc: func(context.Context, dtoken.AccessSubject) ([]string, error) {
			return []string{"user:read", "user:export"}, nil
		},
	}).Build()
	if err != nil {
		log.Print(err)
		return
	}
	defer auth.Close()

	s := g.Server()
	s.SetAddr("127.0.0.1:8080")
	s.Group("/api", func(group *ghttp.RouterGroup) {
		group.Middleware(
			gfdt.MetaAccessMiddleware(context.Background(), gfdt.WithManagerResolver(dtoken.GetManager)),
			ghttp.MiddlewareHandlerResponse,
		)
		group.Bind(&ControllerV1{})
	})
	s.Run()
}
