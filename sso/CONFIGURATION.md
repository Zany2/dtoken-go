# SSO configuration and startup validation

[中文](CONFIGURATION_zh.md)

`ClientConfig.SharedStoreServer` explicitly enables shared-store Ticket/code exchange; `UseHTTPCheck=true` forces HTTP. Without a local service, historical HTTP behavior is preserved. Validation checks local initialization, credential mode, and parameter-name equality without probing Redis. See [deployment patterns](DEPLOYMENT_MODES.md).

Center HTTP failures use fixed public messages and the optional `OnHTTPError` observer for private diagnostics. See [HTTP errors and diagnostics](HTTP_ERRORS.md) for all six endpoints, status compatibility and callback rules.

Use checked constructors when assembling an application so configuration failures are returned before HTTP listening starts. These checks are local: they do not contact the center, probe storage availability, or verify that client and server secrets match.

## Managed application setup

These three pattern-three snippets form one Go file for the repository's documentation compiler. In deployment each site calls its own mounting function and checks the returned error before starting Gin. Load matching application settings and a shared signing key from trusted configuration. Use a separate signing key for the temporary state cookie. Each site issues its own UUID session cookie.

<!-- dtoken-compile: sso-managed -->
```go
package main

import (
	"github.com/Zany2/dtoken-go/contract"
	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

const centerURL = "https://login.example.com"

// orders defines the settings shared by the two sites. orders 定义两端一致的应用配置。
func orders(signingKey string) sso.Application {
	return sso.Application{
		Deployment:        sso.DeploymentHTTP,
		ClientID:          "orders",
		SecretKey:         signingKey,
		CallbackURL:       "https://orders.example.org/sso/callback",
		LogoutCallbackURL: "https://orders.example.org/sso/notify",
	}
}
```

**At the center**, create the protocol core with `sso.NewServer(sso.WithStorage(protocolStore))` and close it after draining requests. The supplied `centerStore` holds center sessions and replay records. `Registration` builds the record and `NewHTTPServerChecked` persists it. This example declares `BrowserLogout` because the application below handles signed notifications for individual center logins.

<!-- dtoken-compile: sso-managed -->
```go
// mountCenter registers the application and the center's Gin routes. mountCenter 登记应用并挂载中心 Gin 路由。
func mountCenter(router *gin.Engine, server *sso.Server, centerStore contract.Storage,
	signingKey string, loginPage gin.HandlerFunc, authenticate sso.CenterLoginFunc) error {
	opts, err := sso.NewIndependentCenterOptions(
		sso.SessionBackendOptions{Storage: centerStore, Namespace: "company"},
		sso.CookieOptions{Secure: true},
	)
	if err != nil {
		return err
	}
	opts.LoginPageURL, opts.LogoutOrigin = "/login", centerURL

	app := orders(signingKey)
	registration, err := app.Registration()
	if err != nil {
		return err
	}
	registration.BrowserLogout = true
	opts.Clients[app.ClientID] = registration

	center, err := sso.NewHTTPServerChecked(server, opts)
	if err != nil {
		return err
	}
	return center.RegisterWithLogin(router, centerURL, loginPage, authenticate)
}
```

The `loginPage` handler reads the `back` query value and escapes it using an HTML template. Submit a same-origin form to `POST /login` as `application/x-www-form-urlencoded` with exactly one each of `name`, `pwd` and the hidden `back` field. The authenticator returns the center account ID on success, an empty ID and nil for rejected credentials, or an error for service failure.

**At the application**, use a separate `appStore` for sessions, browser state and replay records. `RegisterRoutes` mounts the callback and logout receiver automatically. Use same-origin POST forms for logout and keep login and logout routes outside `RequireLogin`.

<!-- dtoken-compile: sso-managed -->
```go
// mountOrders attaches the independent application to its own Gin engine. mountOrders 在独立应用自己的 Gin 引擎上挂载路由。
func mountOrders(router *gin.Engine, appStore contract.Storage, signingKey, stateKey string) error {
	browser, err := orders(signingKey).NewBrowserClient(sso.ApplicationOptions{
		ServerURL:   centerURL,
		Storage:     appStore,
		Cookie:      sso.CookieOptions{Secure: true},
		StateCookie: sso.CookieOptions{SecretKey: stateKey, Secure: true},
	})
	if err != nil {
		return err
	}
	if err := browser.RegisterRoutes(router, sso.BrowserRoutes{
		ApplicationLogout: "/leave", ApplicationReturnTo: "/signed-out",
		BrowserLogout: "/browser-logout", AccountLogout: "/logout",
	}); err != nil {
		return err
	}

	router.GET("/signed-out", func(c *gin.Context) { c.String(200, "Signed out") })
	router.GET("/", browser.RequireLogin(), func(c *gin.Context) {
		c.JSON(200, gin.H{"loginId": sso.CurrentLoginID(c)})
	})
	return nil
}

// main leaves storage, keys, authentication and listeners to the host. main 由宿主提供存储、密钥、身份验证和监听服务。
func main() {}
```

The [runnable pattern-three example](examples/independent/README.md) includes a login page, account mapping and two applications.

| Deployment | Required settings | Complete example |
| --- | --- | --- |
| `DeploymentSharedCookie` | Share the center sessions and parent-domain cookie. Set `Origin`. Omit `CallbackURL`, `StateCookie` and the logout callback. | [Pattern one](examples/sharedcookie/main.go) |
| `DeploymentSharedStore` | Share center sessions, supply an `ExchangeService` backed by shared protocol storage and use a host-only cookie. Omit the logout callback. Configure replay protection separately on the exchange service. | [Pattern two](examples/sharedstore/main.go) |
| `DeploymentHTTP` | Supply a same-origin logout callback and a host-only cookie. Local sessions default to the `ClientID` namespace. You may supply a custom `Sessions` backend implementing `GrantRevoker`. | [Pattern three](examples/independent/main.go) |

For standalone pattern one, set `Cookie.Domain` and leave `Cookie.SecretKey` and `Cookie.VerificationKey` empty. Pass a dedicated Auth with automatic renewal disabled to `NewSharedCookieAuthOptions`. Use `opts.Sessions` and `opts.Cookie` in the application. Lightweight cross-language deployments use `NewCenterOptions` and `NewSharedCookieBackend`. Keep `Application.SecretKey` for protocol signatures. Set `LogoutOrigin` at the center and mount only `BrowserLogout` for logout. Mixed deployments need cookie signing keys and `NewSessionBackend`.

For pattern two with Auth, use `NewSharedStoreAuthOptions(auth, cookie)` and pass `opts.Sessions` to applications. For lightweight pattern two use `NewSharedStoreCenterOptions`. Applications reuse `opts.Sessions` or construct `NewSharedStoreBackend` with matching authentication storage and `Namespace`. Leave `Domain`, `SecretKey` and `VerificationKey` empty on both center and application session cookies. Use `Secure` in production. Keep `Application.SecretKey`, `StateCookie.SecretKey`, request signing and replay protection for local exchange. Mount only `ApplicationLogout` and `BrowserLogout` for logout. See [single-GET identity checks and migration](DEPLOYMENT_MODES.md#cross-language-lookups-for-lightweight-pattern-two).

For pattern three use `NewIndependentAuthOptions(centerAuth, cookie)` at the center. Set `ApplicationOptions.Sessions` to the backend returned by `NewIndependentAuthBackend(localAuth, app.ClientID)`. Give the center and each application independent storage and a dedicated `AuthType`. All Auth integrations require `AutoRenew(false)`. Avoid manual renewal and reuse of old UUIDs. The caller closes each instance after draining requests.

Pattern one uses the center's shared cookie name. In patterns two and three, an empty `Cookie.Name` defaults to `dtoken_sso_app_` followed by the hexadecimal SHA-256 digest of `ClientID`. Replicas of an application use the same name. After an upgrade, terminals that used the old default `dtoken_sso` must go through the login flow once more. Explicit names remain unchanged. In mixed deployments, choose distinct names for host-only and parent-domain cookies.

The center uses session storage for replay records by default. In pattern one, `ApplicationOptions.Storage` is only used for replay protection and can reuse shared storage. Patterns two and three also store browser state. Pattern three stores local sessions there by default. Callers own the stores. Patterns two and three enable S256 PKCE automatically. For multiple login callbacks, custom protocol parameters, key rotation or separate replay storage, use `HTTPOptions`, `Client` and `DeploymentConfig` directly.

## Gin route shortcuts

Call each shortcut once with a `*gin.Engine` before serving. Both check literal paths, decoded duplicates and existing same-method route conflicts before mounting. For route groups, custom handlers or proxy path rewriting, use `center.Register(group)`, `center.LoginHandler` and the individual browser handlers. Mount each route only once.

- `center.RegisterWithLogin` mounts six protocol endpoints and GET/POST for the same-origin login page. Protocol paths are relative to the public center base. The login page uses the complete path from `LoginPageURL`. For example, a base of `https://login.example.com/gateway` gives the default authorization path `/gateway/sso/authorize`. Set `LoginPageURL = "/gateway/login"` for a login page under the same prefix. Submit the form to that path and supply a `CenterLoginFunc` authenticator. Setting `LoadUser` or a nonempty `Messages` map also mounts the center message POST endpoint.
- `browser.RegisterRoutes(router, sso.BrowserRoutes{})` mounts the login callback GET only in patterns two and three. Pattern three also mounts the same-origin logout notification POST. Enable other routes explicitly as shown below. Use absolute literal paths without root-only paths, trailing slashes, queries or wildcards.
- Use `browser.RequireLogin()` on protected GET pages or groups of GET routes. It preserves the original path and query when redirecting to login. Read the local application identity with `sso.CurrentLoginID(c)`, which returns an empty string when unset. The application checks permissions. Keep callbacks, notifications, login and logout outside this middleware.

| `BrowserRoutes` field | Method and purpose | Destination |
| --- | --- | --- |
| `Login` | GET starts explicit login | Fixed `LoginReturnTo`, default `/` |
| `ApplicationLogout` | POST ends the local terminal in patterns two and three | `ApplicationReturnTo`, default `/` |
| `BrowserLogout` | POST requests browser logout confirmation | `LogoutReturnTo` |
| `AccountLogout` | In patterns two and three with full sessions, POST requests account logout confirmation | `LogoutReturnTo` |
| `Messages` | POST receives [profile updates or business messages](MESSAGES.md) at the registered `MessageURL` | Message handler result |

Login and logout landing pages cannot point to the login callback. `LoginReturnTo` also cannot point back to the explicit login entry. Registration compares decoded paths after resolving dot segments and ignoring queries, fragments and trailing slashes. Valid redirects retain the original parameters. Center endpoints use the nine methods covered by Gin's `Any`, so custom methods such as `PROPFIND` can share the same path.

Application logout keeps the center session active. If `/` uses `RequireLogin()`, the default redirect immediately starts SSO again. Set `ApplicationReturnTo` to a public page such as `/signed-out` in the example above and mount it outside the login middleware.

Logout requires a same-origin POST within the session cookie path. Browser and account logout require signing and replay protection on both sides and `LogoutOrigin` on the center. Independent clients supporting browser logout must declare `BrowserLogout: true`. A nonempty `LogoutReturnTo` joined to the application origin must exactly match the registered `LogoutRedirectURI`. Leave it empty for a JSON response from the center.

## Entry points

Configured protocol names also define scalar request fields. Duplicate values, including query/body duplicates, are rejected before nonce consumption. Credential operations accept only fields matching the selected mode. See [request consistency](REQUEST_VALIDATION.md) for custom names and compatibility.

HTTP(S) URL validation rejects empty, zero, or out-of-range explicit ports. Origin comparisons normalize host case, IP spelling, and effective default ports. Pattern one checks the registered origin and cookie scope. Credential callbacks require exact string matches. Browser state cookies also reject unknown `SameSite` values. See [browser integration](BROWSER_CLIENT.md) for Origin header constraints.

| API | Behavior |
| --- | --- |
| `Endpoints.Validate()` / `ParamNames.Validate()` | Validate after filling omitted fields with defaults; do not mutate the input |
| `(*Client).Validate()` | Check registration metadata without persistence |
| `(*Server).RegisterClientChecked(client)` | Validate metadata, then use the existing registration lifecycle |
| `HTTPOptions.Validate()` | Validate routes, parameters, cookies, signing/replay wiring, and inline clients without storage access |
| `NewHTTPServerChecked(server, options)` | Validate all local options, register inline clients, and return any initialization failure |
| `httpserver.NewChecked(server, options)` | The same checked constructor through the optional facade |
| `ClientConfig.Validate()` / `(*ClientApp).Validate()` | Check normalized client settings without HTTP requests |
| `NewClientAppChecked(config)` | Validate and create a client helper |
| `DeploymentConfig.Validate()` | Check the deployment, session backend capabilities, cookie and client settings without contacting the center |
| `DeploymentConfig.NewBrowserClient(options)` | Validate deployment settings. Check the application origin in pattern one and the callback URL, state cookie and PKCE in patterns two and three. No separate ClientApp construction is needed |
| `(*HTTPServer).InitializationError()` | Read a retained initialization error; this is not a health check |

`NewBrowserClient` and `NewRemoteAuth` also validate their complete `ClientApp` configuration, including endpoints that the current flow does not use. Their own mode, state-cookie, timeout, and scope restrictions still apply.

`HTTPOptions.RequestLimits` and `ClientConfig.RequestLimits` default to 8 KiB queries and 64 KiB form bodies. Each nonpositive field independently uses its default; it does not disable limits. These inbound limits are independent of response `MaxResponseBytes`. See [HTTP request limits](REQUEST_LIMITS.md) for 413 responses, cached forms and proxy configuration.

## Startup example

<!-- dtoken-compile: sso-configuration -->
```go
package main

import (
	"github.com/Zany2/dtoken-go/sso"
	"github.com/gin-gonic/gin"
)

// assembleSSO checks configuration and transfers the server lifetime to the caller on success. assembleSSO 检查配置，成功后由调用方管理 Server 生命周期。
func assembleSSO(resolve sso.LoginIDResolver, exchangeKey, signingKey string) (*sso.Server, *gin.Engine, *sso.ClientApp, error) {
	server := sso.NewServer()
	options := sso.DefaultHTTPOptions()
	options.RequestLimits = sso.RequestLimits{MaxQueryBytes: 8 << 10, MaxBodyBytes: 64 << 10}
	options.LoginIDResolver = resolve
	options.Clients = map[string]sso.Client{
		"orders": {
			ClientSecret: exchangeKey,
			SecretKey:    signingKey,
			RedirectURIs: []string{"https://orders.example.com/sso/callback"},
			Modes:        []sso.Mode{sso.ModeTicket},
			Scopes:       []string{"profile"},
		},
	}
	handler, err := sso.NewHTTPServerChecked(server, options)
	if err != nil {
		_ = server.Close()
		return nil, nil, nil, err
	}

	config := sso.DefaultClientConfig()
	config.RequestLimits = options.RequestLimits
	config.ClientID = "orders"
	config.ClientSecret = exchangeKey
	config.SecretKey = signingKey
	config.ServerURL = "https://login.example.com"
	app, err := sso.NewClientAppChecked(config)
	if err != nil {
		_ = server.Close()
		return nil, nil, nil, err
	}
	return server, handler.Handler(), app, nil
}

// main leaves authentication, secret injection and HTTP listening to the application. main 将身份核验、密钥注入及 HTTP 监听交给应用。
func main() {}
```

Use persistent shared storage for deployment; the example above uses the default in-memory store only to show assembly. `ClientSecret` authenticates credential exchange; `SecretKey` signs protocol requests. A client-specific signing key takes precedence over the server fallback. A center does not need a global fallback when all relevant clients have independent keys.

The application supplies its trusted identity resolver and managed secrets, mounts the returned handler only after successful construction, and closes the returned Server after requests have drained. The example is included in the repository's documentation compilation checks; that check does not run `main` or verify authentication and deployment.

## Validation rules

For [managed deployments](DEPLOYMENT_MODES.md), call `cfg.NewBrowserClient(options)` directly. Start login with `SharedSessionHandler` or `BeginLogin` and mount `CallbackHandler(nil)` in Gin only for patterns two and three. Set the center login page with `HTTPOptions.LoginPageURL`. For independent applications, enable `EnableSLO` at the center, set `RegisterCallback` and `LogoutCallbackURL` on the client and mount the notification handler. The client fields `LoginURL` and `EnableSLO` are reserved.

- To migrate pattern one, update the center and application together. Replace `Application.CallbackURL` with `Application.Origin`, for example `https://alpha.example.com`. For manual setup, replace `RedirectURIs` with `Client.AllowOrigins` at the center and set `BrowserClientOptions.Origin` in the application. Remove `StateCookie` and the login callback route. The original path and query pass through the center, so keep sensitive data out of URLs.
- When adopting the [UUID v4 format](CROSS_LANGUAGE_PROTOCOL.md), update the backend, cookie settings and token validation on the center and every subdomain together. Remove the account logout route. Users with signed cookies or old 64-character tokens must sign in again. Old session keys expire according to their TTL.
- For patterns two and three, register the exact `BrowserClientOptions.CallbackURL` without a query or trailing `?`. Pass the original application path and query to `BeginLogin` as `returnTo`. A `Secure` state cookie requires an HTTPS callback.
- Both `LoginHandler` and `RegisterWithLogin` check that the center cookie covers the login page, authorization and logout URLs. A form POST outside the cookie path returns HTTP 500 before authentication or cookie issuance. For a login page at `/gateway/login` and protocol endpoints under `/gateway/sso/`, set `Cookie.Path = "/gateway"`. For manual routes or gateway rewrites, ensure the POST path received by the handler also matches.
- In shared-store and HTTP deployments, the application session cookie path must cover the login callback, protected pages and logout routes. For example, a cookie scoped to `/app` works with `/app/logout`. `RegisterRoutes` rejects logout routes outside this scope. A manually mounted terminal logout at `/logout` returns HTTP 500 without clearing the cookie or redirecting.
- Local exchange through `ExchangeService` or `SharedStoreServer` requires matching protocol parameter names. The message-only field `Params.Message` needs to match only between the HTTP message sender and receiver. If the service verifies signatures, enable `CheckSign` and configure a signing key on the client. If the service enforces replay protection, also configure client `ReplayProtection`. With `UseHTTPCheck`, validation skips the inactive `SharedStoreServer`. Verify remote settings during integration.

- Optional `VerificationKey` requires `SecretKey` in the same configuration. Checked HTTP/ClientApp construction also requires signing to be enabled when a companion is configured. Dedicated client keys never combine with fallback keys; see [rotation](SIGNING_ROTATION.md). Cookie signing is unaffected by this companion field.

- Six center routes (`Authorize`, `Token`, `Introspect`, `UserInfo`, `Revoke`, `Logout`) must be distinct, clean absolute literal paths. Root/trailing slashes, wildcards, method/host patterns, queries, fragments, controls, backslashes, encoded separators, and decoded duplicates are rejected. Ordinary escapes such as `/sso/%61uth` are allowed. With `HTTPOptions.Messages` or `LoadUser`, the same checks cover the [optional POST receiver](MESSAGES.md) at `Endpoints.Message`. Client paths belong to the application.
- Parameter names are checked after default completion and must be distinct, nonempty, and free of whitespace/control characters. Custom routes and parameters must match on both sides. A gateway prefix in `ServerURL` is preserved.
- Client IDs must be nonempty without whitespace/control characters. Modes must be implemented; scopes must be individual nonempty names without whitespace or commas. Redirects must be absolute HTTP(S) URLs without userinfo or fragments. Allowed origins may have no path or `/`, and no query. `RequirePKCE` requires at least one Ticket/Code mode; omitted modes retain the Ticket default. Empty redirect lists remain valid for direct core API use but do not authorize an arbitrary HTTP redirect.
- Except with the built-in UUID cookie backends, a center must supply `LoginIDResolver` or a signed center-cookie key (`Cookie.SecretKey`, falling back to `ServerOptions.SecretKey`). Cookie names/domains/paths, secure prefixes, and `SameSite=None` with `Secure` are checked. A custom resolver does not disable checks on configured cookie attributes.
- Signing requires a key for each inline client, either independent or fallback. When anonymous access and signing are both enabled, supply the fallback or an explicit inline anonymous client with its own key. Anonymous allow-list URLs are checked when anonymous access is enabled. Existing clients in external storage cannot be enumerated by static validation; request-time client/key checks still apply. An existing stored anonymous key alone does not satisfy this static rule.
- Client `ServerURL` must be absolute HTTP(S), without userinfo, query, fragment, or path whitespace/backslashes. Replay protection requires signing and a valid replay component.
- Logout notifications sign only the POST form. The registered `IndependentCallbackURL` and the active `LogoutCallbackURL` with `RegisterCallback` enabled must be absolute HTTP(S) URLs without a query or trailing `?`. The browser landing page `LogoutRedirectURI` may still contain query parameters.

Existing defaults remain in effect. Omitted route/parameter fields are filled individually. Existing nonpositive defaults for client response size, callback age, center callback timeout/concurrency/retries, and cookie age remain in effect. A zero-valued options struct does not enable boolean defaults; start with `DefaultHTTPOptions()` / `DefaultClientConfig()` when their defaults are desired. Browser and RemoteAuth retain their own documented negative-value rules.

## Errors, compatibility, and ownership

`errors.Is(err, sso.ErrSSOConfig)` identifies static validation errors. `errors.As` into `*sso.ConfigurationError` exposes `Field` and a fixed `Reason`; diagnostics do not echo URLs, keys, or registration values. Existing domain classifications such as `ErrInvalidRedirectURI`, `ErrSignSecretRequired`, and `ErrModeUnsupported` are preserved where applicable. Validation returns the first error; inline client keys are sorted for stable reporting. Nil/uninitialized core errors and storage failures retain their separate classifications. Custom storage errors may contain backend details, so do not expose raw initialization errors in public HTTP responses.

All inline settings are checked before initial registrations are written, and validation does not fill IDs into the caller's map. Actual registration remains sequential and nontransactional. A storage failure may leave some registrations persisted, including overwritten existing entries; there is no rollback. Constructors do not close the supplied server, HTTP client, or borrowed storage. Keep ownership and cleanup in the application.

`Handler()` returns a Gin engine responding with 500 on initialization failure. `Register(router)` skips registration for missing core objects or invalid endpoints. Use distinct static paths without Gin parameters (`:` and `*`), including after decoding. Check existing application routes for conflicts before registering to avoid a Gin panic.

The Gin examples check their configuration before listening. Regression sources in `config_validation_test.go` cover rejection before writes, ownership, legacy routing, registration checks, diagnostics, constructor integration, and a signed authorize/exchange flow. See [testing instructions](TESTING.md) for commands to run locally.
