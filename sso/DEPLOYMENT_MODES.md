# Three SSO deployment patterns

[中文](DEPLOYMENT_MODES_zh.md)

SSO manages application registration, authorization, exchange and coordinated logout. Applications choose their own identity and session providers. Shared components are reusable without initializing DToken Auth or its registry. Java Sa-Token informs the design without implying wire compatibility.

| Deployment | Identity transfer | Sessions and logout | Integration today |
| --- | --- | --- | --- |
| 1. Same parent domain, shared storage | Share a cookie and resolve the same session without a Ticket | Revocation affects all applications on their next check | Use `HTTPOptions.Sessions` and `DeploymentConfig.NewBrowserClient`. |
| 2. Different parent domains, shared storage | Redirect with a one-time Ticket and exchange locally against shared protocol storage | Separate cookies, shared authentication data | Use `DeploymentSharedStore` for managed terminals. See the [three-site example](examples/sharedstore/README.md). |
| 3. Different parent domains, independent storage | Redirect with a one-time Ticket and exchange over HTTP at the center | Independent sessions with logout notifications | Use `DeploymentHTTP` for [managed independent sessions](examples/independent/README.md). |

Shared storage requires the same logical authentication data, compatible namespaces, key prefixes and encoding. Sharing a Redis instance or only Ticket data is insufficient. Pattern one also requires a compatible cookie domain and path. With isolated storage even applications under one parent domain can use HTTP exchange.

Deployment and credential types (`ModeTicket`, `ModeOAuth2`, `ModeSharedToken`, `ModeRemoteSession`) are separate choices. `DeploymentConfig.Validate()` checks configuration only.

## Shared sessions in pattern one

The [two-subdomain Gin demo](examples/sharedcookie/README.md) includes a form and working routes. Supply `loginPage`, `showOrders` and an `authenticate` function with signature `func(context.Context, string, string) (string, error)`. Return a trusted login ID on success, an empty ID with nil error for invalid credentials, or an error for a service failure.

Use the same logical session backend (`sessions`) and cookie name, domain, path, signing and rotation keys at the center and applications. All subdomains must be trusted. Choose a parent domain you control that browsers accept for cookies. Cover the center, callback and protected pages with the cookie path. Here `server` is the SSO protocol server and both routers use Gin. Use separate keys for protocol signing, shared cookies and each application's state. Configure [replay protection](REPLAY_PROTECTION.md) in production.

```go
cookie := sso.DefaultCookieOptions()
cookie.Domain, cookie.Secure, cookie.SecretKey = "example.com", true, cookieKey
const callback = "https://alpha.example.com/sso/callback"

opts := sso.DefaultHTTPOptions()
opts.Cookie, opts.Sessions, opts.LoginPageURL = cookie, sessions, "/login"
opts.LogoutOrigin, opts.ReplayProtection = "https://center.example.com", replay
opts.Clients["alpha"] = sso.Client{
    SharedCookie: true, RedirectURIs: []string{callback}, SecretKey: requestKey,
}
center, err := sso.NewHTTPServerChecked(server, opts)
if err != nil {
    return err
}
centerRouter := gin.New()
center.Register(centerRouter)
submit, err := center.LoginHandler("https://center.example.com", authenticate)
if err != nil {
    return err
}
centerRouter.GET("/login", loginPage)
centerRouter.POST("/login", submit)

cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedCookie, Cookie: cookie, Sessions: sessions,
    Client: sso.ClientConfig{
        ClientID: "alpha", ServerURL: "https://center.example.com",
        CheckSign: true, SecretKey: requestKey, ReplayProtection: replay,
    },
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    Storage: stateStore, CallbackURL: callback,
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
appRouter := gin.New()
appRouter.GET("/orders", browser.SharedSessionHandler(showOrders))
appRouter.GET("/sso/callback", browser.CallbackHandler(nil))
appRouter.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
appRouter.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

1. With an active shared session, `SharedSessionHandler` calls `showOrders(c *gin.Context, loginID string)`. Check resource permissions there. Without a session the handler saves the original path and query before redirecting. Storage failures stop the flow. Use `ResolveSessionCookie` and `BeginLogin` for custom handling.
2. The login page returns the authorization URL in an escaped hidden `back` field. Use a same-origin POST with only `name`, `pwd` and `back` in the URL-encoded form body. Field names follow `ParamNames`. Allow the browser to send a same-origin Origin on login and logout forms, for example with `Referrer-Policy: same-origin`. The handler checks origin, size, authorization path, configured signatures and registered callback before authentication and session creation. Existing center sessions resume authorization directly. Custom login routes can call `sessions.Create` and sign `session.Token` themselves. Leave `LoginIDResolver` and `CenterLogout` unset when using `Sessions`.
3. The center checks the registered application, exact callback and authorization policy. Only `back` and `sign` return to the application. The signature binds the application, callback, state and session. The callback verifies the current session and signature before consuming browser-bound state and restoring the original path. Failures stop the flow. No Ticket, exchange, child session or PKCE is involved. Direct session reads do not run the center authorization policy.
4. Same-origin POST logout preserves the cookie until the center calls `RevokeSessionAccount` and clears it. All subdomains observe revocation on their next lookup. Shared cookies cannot support application-only logout. See scoped logout below for browser logout.

## Shared-store exchange

### Managed application sessions

The [three-site Gin example](examples/sharedstore/README.md) shares authentication data and protocol data. These two stores can be separate from each other. Configure `HTTPOptions.Sessions` at the center and register the application with `SharedStore: true` before constructing the center. Applications read the existing registration. Align session namespaces, protocol key prefixes, codecs, signing, authorization policy and replay protection across processes.

Here `peer` is an `sso.Server` over the shared protocol store, `exchangeOptions` matches the center's rules and `sessions` can come from `sso.NewSessionBackend`. Place registration and application setup in their respective processes.

```go
opts.LogoutOrigin, opts.ReplayProtection = "https://login.center.test", exchangeOptions.ReplayProtection
opts.Clients["alpha"] = sso.Client{
    SharedStore: true, RequirePKCE: true, SecretKey: requestKey,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
}

exchange, err := sso.NewExchangeService(peer, exchangeOptions)
if err != nil {
    return err
}
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedStore, Sessions: sessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", SecretKey: appCookieKey, Secure: true},
    Client: sso.ClientConfig{
        ClientID: "alpha", ServerURL: "https://login.center.test",
        CheckSign: true, SecretKey: requestKey, ExchangeService: exchange,
        ReplayProtection: exchangeOptions.ReplayProtection,
    },
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    PKCE: true, Storage: stateStore, CallbackURL: "https://app.alpha.test/sso/callback",
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
router.GET("/orders", browser.SharedSessionHandler(showOrders))
router.GET("/sso/callback", browser.CallbackHandler(nil))
router.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
router.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
router.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

- `BeginLogin` sends `deployment=shared-store`. The center stores the trusted grant on a one-time Ticket. Only Ticket and state return in the URL. Managed Tickets require the local exchange path. Authentication, callback binding, PKCE, policy and replay checks still apply. There is no HTTP fallback.
- `CompleteLogin` rechecks the center login and creates the child before writing a host-only HttpOnly cookie. Leave `Cookie.Domain` empty, use separate keys and omit `RegisterCallback` and application hooks. The earliest center, browser, cookie or backend deadline wins. Ticket TTL limits redemption only.
- Protect GET pages with `SharedSessionHandler`. For other requests use `browser.ResolveSession(r)` to check application, subject and center login. Stop on errors and enforce resource permissions locally. The lower-level `ResolveSessionCookie` checks only the local record.
- The built-in backend reuses the center token's storage digest as a non-bearer reference. The Ticket and application never receive the center token. Custom backends supply a unique `CenterSessionID` per login and implement `CenterSessionResolver` on the shared store. Return that ID, subject and deadline with an empty token. Preserve `SessionGrant` on child creation and reads.
- Local logout revokes just this terminal. Provide a public `/signed-out` page because protected pages will reuse the center login. Global logout goes to the center for account-wide revocation. Other sites observe it on their next read. Use `ScopedLogoutHandler` for browser-wide logout.

### Low-level exchange with application-owned sessions

The following setup uses ordinary Ticket registrations, application hooks and no `Client.SharedStore` flag.

There is still one login center. It serves the login page, authenticates users, and exposes `/sso/authorize`. An application composes a local protocol service connected to the center's storage solely for exchange. `HTTPServer` already owns these protocol rules; the local instance needs neither `Register` nor a listener.

Here `sharedStore` is an initialized shared `contract.Storage`, `centerExchangeOptions` supplies the same exchange rules as the center, and `clientConfig` is the existing application configuration:

```go
peer := sso.NewServer(
    sso.WithStorage(sharedStore),
    sso.WithKeyPrefix("company:sso:"), // Match the center.
    sso.WithAuthType("sso"),           // Match the center.
)

// Read registrations maintained by the center; do not overwrite them.
centerExchangeOptions.Clients = nil
centerExchangeOptions.AllowAnonymousClient = false
localExchange, err := sso.NewHTTPServerChecked(peer, centerExchangeOptions)
if err != nil {
    _ = peer.Close()
    return err
}
clientConfig.SharedStoreServer = localExchange
clientConfig.UseHTTPCheck = false
clientApp, err := sso.NewClientAppChecked(clientConfig)
if err != nil {
    _ = peer.Close()
    return err
}
// Pass clientApp to the existing NewBrowserClient and retain the same routes.
// Close peer after draining application requests; sharedStore remains owner-managed.
```

Prefix and AuthType values are illustrative and must match the actual center. See the complete [public API example](example_shared_store_test.go) and [browser integration](BROWSER_CLIENT.md).

| SharedStoreServer | UseHTTPCheck | Ticket/code exchange |
| --- | --- | --- |
| nil | false or true | HTTP, preserving historical behavior |
| non-nil | false | Local shared storage |
| non-nil | true | Force HTTP; ignore the local service |

Neither path falls back to the other on failure. `ServerURL` remains necessary for browser authorization and logout redirects. `Introspect`, `UserInfo`, and `Revoke` still use HTTP. Local exchange supports Ticket and code only; checked client configuration rejects an active local service with Shared Token or Remote Session mode.

### Application-managed login and logout

1. `BrowserClient.BeginLogin` stores state and PKCE proof before redirecting to the center.
2. The center resolves its session, requests authentication if missing, or reuses the existing session to issue a Ticket.
3. The application callback validates and consumes browser state.
4. `ClientApp.ExchangeCredential` locally executes the same parsing, signing, replay, client authentication, PKCE, authorization policy, consumption, enrichment, and logout registration pipeline as `/sso/token`.
5. The application hook establishes its local session. A second application repeats this flow using the existing center login.
6. Global logout remains center-owned: notify applications, revoke their sessions through hooks, revoke the center session and old SSO credentials, and clear bindings.

Shared protocol storage does not automatically revoke independent Auth sessions. Configure `EnableSLO`, `RegisterCallback`, a valid `LogoutCallbackURL`, and a callback that actually revokes local sessions. `CenterLogout` revokes the business-owned center session. Clearing a cookie alone does not revoke a stored session. Direct exchange writes callback bindings visible to the center.

## Independent sessions in pattern three

The [three-site Gin example](examples/independent/README.md) isolates authentication storage at the center and both applications. In production, use trusted HTTPS for exchange and callbacks, validate certificates and keep clocks synchronized.

1. At the center configure `HTTPOptions.Sessions` with `CenterSessionResolver`, enable `CheckSign` and `EnableSLO` and pin each application's exact logout URL in `IndependentCallbackURL`. Register the login callback separately in `RedirectURIs`.
2. At the application use `DeploymentHTTP` with a signed host-only cookie and an independent backend. `NewSessionBackend` supports `GrantRevoker`. Custom backends must share revocations across application replicas and reject revoked links on both `Create` and `Resolve`. Leave local exchange services unset.
3. The optional `MapLoginID` maps a verified center ID to a local account. It defaults to the same ID. Errors and empty IDs fail login and preserve the prior session. After login `Identity.LoginID` holds the local ID and `Identity.CenterID` the original subject.
4. The center verifies the original login on signed POST exchange and records its binding before returning `clientId`, `centerSessionId` and `grantExpiresAt`. The center token stays private. An explicit zero time permits an unbounded center login. A missing deadline fails managed login. Application, cookie, backend and grant limits all apply. Ticket lifetime only bounds redemption.

Use the first registration at the center with `DefaultHTTPOptions()`, a center session backend, cookie and replay protection. Configure the remaining code at the application with local sessions, state, replay protection, an account mapper and a page handler.

```go
const callback = "https://app.alpha.test/sso/callback"
const notify = "https://app.alpha.test/sso/notify"
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    IndependentCallbackURL: notify, BrowserLogout: true, RedirectURIs: []string{callback},
    SecretKey: requestKey, RequirePKCE: true,
}

client := sso.DefaultClientConfig()
client.ClientID, client.ServerURL, client.SecretKey = "alpha", "https://login.center.test", requestKey
client.RegisterCallback, client.LogoutCallbackURL, client.ReplayProtection = true, notify, replay
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentHTTP, Client: client, Sessions: localSessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", SecretKey: cookieKey},
    MapLoginID: mapAccount,
}
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{
    PKCE: true, Storage: stateStore, CallbackURL: callback,
    StateCookie: sso.CookieOptions{SecretKey: stateKey},
})
if err != nil {
    return err
}
app.GET("/orders", browser.SharedSessionHandler(showOrders))
app.GET("/sso/callback", browser.CallbackHandler(nil))
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, ""))
```

`/leave` revokes the local terminal. `/logout` continues to account logout at the center. Each application can receive several signed notifications, one per center login. The handler verifies the client, signature, action, timestamp and configured nonce before recording the revoked link. Even delivery ahead of the exchange response blocks login. Unbounded grants require persistent markers.

Normal requests only read local storage. Cross-domain cookies remain in the browser and missed notifications may leave a session active until delivery or expiry. Check delivery reports and retry policies. Revoking a single center token alone does not notify independent applications. Enable browser logout as described below.

## Scoped logout and mixed deployments

One center can serve all three deployments. Its own cookie identifies the current login. All managed applications can initiate browser and account logout.

| `ScopedLogoutHandler` scope | Effect |
| --- | --- |
| `LogoutScopeApplication` | Revoke one local terminal in patterns two and three. Shared cookies return 409 |
| `LogoutScopeBrowser` | Revoke one center login, its linked Tickets and corresponding application terminals. Keep other logins active |
| `LogoutScopeAccount` | Revoke the account's center sessions, SSO credentials and registered terminals |

A browser means one center login lifecycle. Logging in again after clearing cookies creates a new link. In pattern two use `browser.ResolveSession` or `SharedSessionHandler` to check the live center link. A local token lookup alone is insufficient.

Start with `DefaultHTTPOptions()`, `Sessions`, a signed cookie, `CheckSign`, `EnableSLO` and `ReplayProtection`. Set `LogoutOrigin` to the public center origin including scheme and non-default port without a trailing slash or path. Use signing and replay protection at applications too. The backend must provide a stable, unique `CenterSessionID` per login and support token and account revocation.

```go
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    SecretKey: requestKey, RequirePKCE: true,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
    IndependentCallbackURL: "https://app.alpha.test/sso/notify",
    BrowserLogout: true,
    LogoutRedirectURI: "https://app.alpha.test/done",
}
```

Only enable `BrowserLogout` for independent applications with a link-aware callback. Patterns one and two keep their existing registration types. A nonempty global return path is combined with the application's callback origin and must exactly match `LogoutRedirectURI`. An empty path requests a JSON result. Use a public landing page.

```go
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, "/done"))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, "/done"))
```

The same-origin application POST signs navigation bound to the initiating login. The center GET displays a confirmation page. The same-origin confirmation POST checks the signature, login and one-time nonce. Canceling leaves sessions intact. Setting `LogoutOrigin` rejects unscoped requests at that center. Migrate initiating applications together. Leaving it unset preserves `LogoutHandler` and the earlier account flow. Administrative `LogoutAccount` retains its existing order.

Browser logout checks capabilities at registration and delivery. Ambiguous legacy bindings or unsupported targets block the operation without escalating to account logout. Independent notifications sign `logoutScope`, client, subject, center link and deadline. Cleanup preserves other browsers' bindings. Cross-domain cookies can remain but their revoked terminals fail later checks.

Explicit scopes use strict delivery. Inspect `Scope`, `Stage`, `CenterRevoked` and `Notifications` in `OnLogoutResult`. If delivery fails or new targets appear, reopen the original signed link while valid and confirm again with the still-active center session. Callbacks must be idempotent. Completed revocations stand. There is no background retry queue or cross-replica transaction guarantee.

See the [Gin example](examples/independent/README.md) and [mixed deployment tests](scoped_logout_test.go) for the three actions, concurrent logins, notification retries and stale Tickets. These sources have not been executed.

## Configuration and runtime boundaries

- Keep protocol parameters, signing trust, replay namespace, client limits, authorization policy, and enrichment consistent between the center and local service. Checked client configuration rejects mismatched parameter names and uninitialized services. It cannot copy functions from another process or verify remote configuration equality.
- Shared authentication storage places applications in the same trust boundary. Applications should not overwrite registrations at startup. Use HTTP exchange when application storage permissions must be isolated.
- Local policy and enrichment execute in the application process. The direct `ExchangeService` hook receives a Context and typed result. Only the legacy `SharedStoreServer` HTTP hook receives a synthetic POST with form values, the center URL, and the caller's Context, without browser cookies, network provenance, or HTTP middleware state. Hooks needing center-only resources must use shared resources or retain HTTP exchange.
- Request limits, signatures, and nonces still apply. `HTTPClient.Timeout` and `MaxResponseBytes` do not govern local calls. Supply a Context deadline; storage and hooks must honor it. Browser flows preserve request Context.
- Local calls return original Go errors and skip JSON encoding and `OnHTTPError`. Browser handlers still produce their existing bounded error responses. Do not render raw errors to users.
- Policy, proof, and callback ownership rejection leave credentials intact, although a nonce may already be consumed. Enrichment failure after consumption does not restore credentials or browser state; restart login.
- Atomic storage supports one-time consumption across instances. Ordinary storage retains Get/Delete fallback with instance-local locking. Prefer an atomic-capable Redis adapter for concurrent processes.

## Verification status

[Independent session tests](independent_test.go) cover mapping failures, multiple logins, callback validation, concurrent revocation and replica reads. The [three-site Gin flow](examples/independent/main_test.go) covers form login, PKCE, local logout and account logout.

New regression sources cover separate issuer/consumer instances, Ticket and code, ordinary/atomic storage, PKCE, reduced grants, invalid requests, nonces, capacity, cancellation, failure lifecycles, two-domain center-session reuse, and global logout. They use memory and controlled transports, without listeners or real Redis.

Only static checks were performed; no builds, tests, examples, or services were run. User-run commands:

```powershell
go test ./sso/... -run 'TestScopedLogout|TestIndependent|TestSharedStore|TestManagedStore|ExampleClientApp_sharedStore' -count=1
go test ./sso/... -count=1
```

Shared-memory tests do not establish real Redis, cross-process deployment, or network logout acceptance; verify those in the intended environment.
