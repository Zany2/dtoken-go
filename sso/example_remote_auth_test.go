package sso_test

import (
	"net/http"
	"time"

	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// ExampleRemoteAuth_Middleware demonstrates protecting an API with per-request center validation. ExampleRemoteAuth_Middleware 演示通过每次请求的中心校验保护 API。
func ExampleRemoteAuth_Middleware() {
	app := sso.NewClientApp(sso.ClientConfig{
		Mode:     sso.ModeRemoteSession,
		ClientID: "orders", ClientSecret: "replace-client-secret",
		ServerURL: "https://sso.example.com",
		CheckSign: true, SecretKey: "replace-signing-secret",
	})
	guard, err := sso.NewRemoteAuth(app, sso.RemoteAuthOptions{
		RequiredScopes: []string{"orders:read"}, Timeout: 2 * time.Second,
	})
	if err != nil {
		panic(err)
	}
	router := gin.New()
	router.GET("/orders", guard.Middleware(), func(c *gin.Context) {
		identity, _ := sso.RemoteIdentityFromContext(c.Request.Context())
		c.String(http.StatusOK, "Orders for %s", identity.LoginID)
	})
}
