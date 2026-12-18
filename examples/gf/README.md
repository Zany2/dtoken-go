# GoFrame DToken Example

This example shows how to use `github.com/Zany2/dtoken-go/integrations/gf` with GoFrame middleware.

Build automatically registers and returns one Auth instance. The application explicitly binds that instance with `WithAuth`; login and request checks use the bound engine. Close it after draining requests. Use `BuildInstance()` for an unregistered instance.

## Run

```bash
cd examples/gf
go run .
```

The server listens on `http://localhost:8080`.

## Endpoints

- `POST /login`: logs in a demo user and returns an access token plus refresh token. Password must be `123456`.
- `POST /refresh`: rotates both tokens and returns a new token pair; the old access and refresh tokens become invalid.
- `GET /me`: returns current login information.
- `GET /introspect`: returns current token introspection.
- `GET /admin`: requires the `admin` role.
- `GET /articles`: requires the `article:read` permission.
- `POST /logout`: logs out the current access token and revokes its associated refresh token.
- `GET /access/public`: skips authentication through route access rules.
- `GET /access/me`: checks login and account or device restrictions without requiring a permission.
- `GET /access/articles`: requires `article:read` through route access rules.
- `GET /access/admin`: requires `admin` through route access rules.

Both route groups use one `AccessMiddleware` check per protected request. It checks login, account and device restrictions, and any role or permission required by the matched route.

Both profile routes use `gfdt.GetCurrentLoginIDByCtx(r.Context())` to reuse the verified account ID. They call `mgr.GetRolesAndPermissions(ctx, loginID)` to read both lists from a single Session in this example. The [g.Meta example](meta/main.go) uses `gfdt.GetCurrentIdentityByCtx(ctx)` to read the account ID and auth type together. Use `gfdt.GetLoginIDByCtx(ctx)` when you need to validate the token again.

The example uses bundled memory storage through `dtoken.NewBuilder()`, so no Redis service is required. Login state and authorization data are lost on restart. Access tokens last two hours, automatic renewal uses a one-hour threshold, and refresh tokens last 30 days. Registered Managers are closed when `main` returns.

This is a demonstration: any nonempty username can log in with password `123456`, and every successful login receives the `admin` role and `article:read` permission. A real application must verify credentials and load each user's own authorization rules.

Login and refresh credentials must be strings in the request body, using `application/json`, `application/x-www-form-urlencoded`, or `multipart/form-data`. Query parameters are not used as credentials. Malformed bodies and missing fields return 400, invalid credentials return 401, account/device restrictions and insufficient permissions return 403, and backend failures return 500 without exposing internal error details.

Protected routes read access tokens from the `dtoken` header, falling back to `Authorization`; both raw tokens and `Bearer <access-token>` are supported. Cookie, Query, and Body access-token extraction are disabled by default. The JSON/form fields on `/login` and `/refresh` are separate from that access-token extraction policy.

The access rules use GoFrame's matched handler route. Repeated slashes or an `X-Url-Path` routing override therefore retain the target handler's login, role, and permission checks.

## Try

```bash
curl -X POST http://localhost:8080/login \
  -d "username=admin&password=123456"

curl http://localhost:8080/me \
  -H "Authorization: Bearer <access-token>"

curl -X POST http://localhost:8080/refresh \
  -d "refreshToken=<refresh-token>"

# Save both tokens from the refresh response; use the new access token below.
curl http://localhost:8080/introspect \
  -H "Authorization: Bearer <new-access-token>"

curl http://localhost:8080/access/articles \
  -H "Authorization: Bearer <new-access-token>"

curl -X POST http://localhost:8080/logout \
  -H "Authorization: Bearer <new-access-token>"
```

After logout, both the new access token and its associated refresh token are invalid.

## Key APIs

The middleware fragments below belong in a setup function that returns `error`; propagate binding errors to the caller and stop startup if setup fails.

Build an instance first and keep it open while the server handles requests. These fragments use the handlers and error callbacks from `main.go`.

```go
authInstance, err := dtoken.NewBuilder().TokenName("Authorization").Build()
if err != nil { panic(err) }
defer authInstance.Close()
```

```go
authOption1, authErr := gfdt.WithAuth(authInstance)
if authErr != nil {
    return authErr
}
s.Use(gfdt.RegisterDTokenContextMiddleware(ctx, authOption1, gfdt.WithFailFunc(handleAuthFail)))

group.Middleware(gfdt.AuthMiddleware(ctx, gfdt.WithFailFunc(handleAuthFail)))
group.GET("/admin", gfdt.CheckRoleMiddleware(ctx, []string{"admin"}, handleAdmin, handleAuthFail))
group.GET("/articles", gfdt.CheckPermissionMiddleware(ctx, []string{"article:read"}, handleArticles, handleAuthFail))

group.Middleware(gfdt.AccessMiddleware(ctx,
	gfdt.WithRouteAccessHandler(resolveRouteAccess),
	gfdt.WithFailFunc(handleAuthFail),
))

pair, err := authInstance.LoginWithRefreshToken(ctx, loginID, "web", "gf-example")
pair, err = authInstance.RefreshToken(ctx, refreshToken)
info, err := gfdt.IntrospectTokenByCtx(ctx)
```
