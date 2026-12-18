// Command go-zero demonstrates generated DToken route policies on loopback. go-zero 示例在本地回环地址演示生成的 DToken 路由规则。
package main

import (
	"fmt"
	"log"
	"net/http"

	"github.com/Zany2/dtoken-go"
	"github.com/Zany2/dtoken-go/examples/go-zero/internal/auth"
	gozerodt "github.com/Zany2/dtoken-go/integrations/go-zero"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/pathvar"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
	}
}

func run() error {
	var cfg rest.RestConf
	if err := conf.LoadFromYamlBytes([]byte("Name: dtoken-example\nHost: 127.0.0.1\nPort: 8888\n"), &cfg); err != nil {
		return err
	}
	user, err := dtoken.NewBuilder().AuthType("user").TokenName("user-token").Build()
	if err != nil {
		return err
	}
	defer user.Close()

	s, err := newServer(cfg)
	if err != nil {
		return err
	}
	defer s.Stop()
	s.Start()
	return nil
}

// newServer registers the example routes without starting a listener. newServer 注册示例路由，不启动监听器。
func newServer(cfg rest.RestConf) (*rest.Server, error) {
	s, err := rest.NewServer(cfg, gozerodt.WithAccessRules(auth.Rules, gozerodt.WithManagerResolver(dtoken.GetManager)))
	if err != nil {
		return nil, err
	}

	// In a goctl project use handler.RegisterHandlers(s, svcCtx) here. 在 goctl 工程中此处使用 handler.RegisterHandlers(s, svcCtx)。
	s.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/health", Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }},
		{Method: http.MethodPost, Path: "/login", Handler: login},
		{Method: http.MethodGet, Path: "/me", Handler: profile},
		{Method: http.MethodGet, Path: "/profiles/:id", Handler: profile},
	}, rest.WithPrefix("/api"))
	if err := gozerodt.ValidateRoutes(s.Routes(), auth.Rules); err != nil {
		s.Stop()
		return nil, err
	}
	return s, nil
}

// login uses a fixed demo account only on loopback. login 仅在本地示例中使用固定账号，实际业务先校验身份凭据。
func login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mgr, err := gozerodt.GetManagerByCtx(ctx)
	if err != nil {
		http.Error(w, "missing manager", 500)
		return
	}
	token, err := mgr.Login(ctx, "demo")
	if err == nil {
		err = mgr.AddRoles(ctx, "demo", []string{"editor"})
	}
	if err == nil {
		err = mgr.AddPermissions(ctx, "demo", []string{"profile:read", "profile:export"})
	}
	if err != nil {
		http.Error(w, "login failed", 500)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_, _ = fmt.Fprint(w, token)
}

// profile receives the same context as a generated Logic. profile 读取与生成的 Logic 相同的上下文。
func profile(w http.ResponseWriter, r *http.Request) {
	id, namespace, err := gozerodt.GetCurrentIdentityByCtx(r.Context())
	if err != nil {
		http.Error(w, "missing identity", 401)
		return
	}
	_, _ = fmt.Fprintf(w, "account=%s%s profile=%s", namespace, id, pathvar.Vars(r)["id"])
}
