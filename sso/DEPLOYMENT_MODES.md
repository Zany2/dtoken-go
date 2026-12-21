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

For standalone pattern one, share `store`, namespace, cookie name, parent domain and path. Trust every subdomain and cover authorization, logout and application pages with the cookie path. Keep `requestKey` and [replay protection](REPLAY_PROTECTION.md). Leave cookie keys empty. Each login gets a random UUID v4 token valid for two hours by default. One GET retrieves the plain login ID without renewal. In separate processes, use `NewSharedCookieBackend` with the same store and namespace. See the [cross-language protocol](CROSS_LANGUAGE_PROTOCOL.md). Here `server` is the SSO protocol server.

```go
cookie := sso.DefaultCookieOptions()
cookie.Domain, cookie.Secure = "example.com", true
const appOrigin = "https://alpha.example.com"

opts, err := sso.NewCenterOptions(sso.SessionBackendOptions{Storage: store, Namespace: "company"}, cookie)
if err != nil {
    return err
}
opts.LoginPageURL, opts.LogoutOrigin = "/login", "https://center.example.com"
sessions, replay := opts.Sessions, opts.ReplayProtection
opts.Clients["alpha"] = sso.Client{
    SharedCookie: true, AllowOrigins: []string{appOrigin}, SecretKey: requestKey,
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
browser, err := cfg.NewBrowserClient(sso.BrowserClientOptions{Origin: appOrigin})
if err != nil {
    return err
}
appRouter := gin.New()
appRouter.GET("/orders", browser.SharedSessionHandler(showOrders))
appRouter.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, ""))
```

1. With an active shared session, `SharedSessionHandler` calls `showOrders(c *gin.Context, loginID string)`. Check resource permissions there. Otherwise `BeginLogin` combines the configured `Origin` with the original path and query and sends the result to the center as `redirect` in the signed authorization request. Keep sensitive data out of URLs. Storage failures stop the flow. Use `ResolveSessionCookie` and `BeginLogin` for custom handling.
2. The login page returns the center's authorization URL in an escaped hidden `back` field. Use a same-origin POST with only `name`, `pwd` and `back` in the URL-encoded form body. Field names follow `ParamNames`. Allow the browser to send a same-origin Origin on login and logout forms, for example with `Referrer-Policy: same-origin`. The handler checks origin, size, authorization path, configured signatures and registered application origin before authentication and session creation. Existing center sessions resume authorization directly. Custom login routes can call `sessions.Create` and store `session.Token` directly in the shared HttpOnly cookie, bounded by the session deadline. `SetLoginIDCookie` is for signed cookies only. Leave `LoginIDResolver` and `CenterLogout` unset when using `Sessions`.
3. The center checks the return URL against the application's `AllowOrigins` and shared cookie scope, then applies replay protection and authorization policy. It redirects directly to the original page. The browser sends the shared cookie and the application resolves the session again. This flow needs no temporary cookie, browser state, callback, Ticket, PKCE or child session. Direct session reads do not invoke the center authorization policy.
4. A same-origin application POST initiates logout. After a confirmation POST checked against `LogoutOrigin`, the center deletes the current mapping with `RevokeSessionToken` and clears the cookie. All subdomains in this browser lose access on the next lookup. Other browsers stay signed in. Pattern one only supports browser logout.

### Pattern one troubleshooting

- `RequireLogin` and `SharedSessionHandler` automatically redirect to the center for missing, invalid or expired cookies and missing, expired or revoked sessions. If the center has no active session, it shows the login page and returns the user to the original page after login. Storage failures stop the flow.
- When the application cannot resolve an active session, the automatic authorization request carries `sharedCookieMiss=1` without the cookie value. After confirming the session and authorizing the first return, the center stops another such return for the same session, application and full destination within five seconds with HTTP 409 (`ErrSharedLoginLoop`). The cookie is preserved. Concurrent tabs opening the same page can also trigger the limit. Try the page again after the window expires. If the error persists, check cookie settings, shared storage and session namespaces. Explicit `BeginLogin` requests are exempt.
- The short-lived record uses the center's replay store, falling back to the SSO server's protocol store when replay protection is disabled. Center replicas should share the corresponding store and key prefix.
- The original URL is embedded in the authorization request. At the center, `HTTPOptions.RequestLimits.MaxQueryBytes` defaults to 8 KiB for the entire encoded query including signature and replay metadata. Oversized requests return 413 without truncating the URL. Shorten the link or adjust [request limits](REQUEST_LIMITS.md) at the center and gateway as needed.
- With replay protection, the default five-minute window starts when authorization begins. An expired login form returns 401 without creating a session. Restart login from the application.

## Shared-store exchange

### Managed application sessions

The [three-site Gin example](examples/sharedstore/README.md) shares authentication data and protocol data. These two stores can be separate from each other. Configure `HTTPOptions.Sessions` at the center and register the application with `SharedStore: true` before constructing the center. Applications read the existing registration. Align session namespaces, protocol key prefixes, codecs, signing, authorization policy and replay protection across processes.

Use `NewSharedStoreCenterOptions` for lightweight sessions in standalone pattern two. This example reuses `opts.Sessions`. In a separate process, use `NewSharedStoreBackend` with the same authentication store and namespace and configure shared replay storage for local exchange. Here `peer` is an `sso.Server` over the shared protocol store. Each browser client scopes its session keys by `ClientID`.

```go
opts, err := sso.NewSharedStoreCenterOptions(
    sso.SessionBackendOptions{Storage: store, Namespace: "company"},
    sso.CookieOptions{Secure: true},
)
if err != nil {
    return err
}
opts.LogoutOrigin = "https://login.center.test"
opts.Clients["alpha"] = sso.Client{
    SharedStore: true, RequirePKCE: true, SecretKey: requestKey,
    RedirectURIs: []string{"https://app.alpha.test/sso/callback"},
}

exchangeOptions := sso.DefaultExchangeOptions()
exchangeOptions.ReplayProtection = opts.ReplayProtection
exchange, err := sso.NewExchangeService(peer, exchangeOptions)
if err != nil {
    return err
}
cfg := sso.DeploymentConfig{
    Deployment: sso.DeploymentSharedStore, Sessions: opts.Sessions,
    Cookie: sso.CookieOptions{Name: "alpha_session", Secure: true},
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
```

- `BeginLogin` sends `deployment=shared-store`. The center stores the trusted grant on a one-time Ticket. Only Ticket and state return in the URL. Managed Tickets require the local exchange path. Authentication, callback binding, PKCE, policy and replay checks still apply. There is no HTTP fallback.
- The center and each application issue separate UUID v4 tokens in host-only HttpOnly cookies. Leave `Cookie.Domain` and session cookie signing keys empty. Keep application request signing and a separate `StateCookie.SecretKey`. The center token stays at the center. Lightweight Tickets start with `st1.` and use a digest in both the storage key and payload.
- `CompleteLogin` creates a local session after checking the center login. `RequireLogin()`, `SharedSessionHandler` and `browser.ResolveLoginID(r)` read only the local identity. `browser.ResolveSession(r)` also reads the center reference for the full session. Enforce resource permissions locally.
- `Introspect` and `UserInfo` recheck the center session for managed Tickets. If the center login expires first, they return `active=false` and HTTP 401 respectively. A storage failure remains a server error. The lower-level `Server.ValidateTicket` checks protocol state, expiration and revocation markers only. Use the managed endpoints to confirm that the original login is still active.
- Local logout removes the current application token and its link. Return to a public `/signed-out` page because protected pages reuse the center login. Confirmed browser logout closes the index for this login, deletes its application sessions, center session and index, and invalidates pending Tickets. Other browsers stay signed in.

#### Cross-language lookups for lightweight pattern two

`H(x)` is the lowercase hexadecimal SHA-256 digest of the UTF-8 text. Tokens are lowercase UUID v4 strings with hyphens. Replace the fields in braces. Applications use one GET on the first key. The second key belongs to the center.

```text
dtoken:sso:store:v2:app:{Namespace}:{H(ClientID)}:token:{H(AppToken)} -> LoginID
dtoken:sso:store:v2:center:{Namespace}:token:{H(CenterToken)}         -> LoginID
```

The application key returns a nonempty UTF-8 login ID. Preserve leading zeros. Treat missing or expired keys as signed out. Stop on storage errors or malformed values. Identity checks require no SDK, session JSON decoding, TTL checks or HTTP requests to the center. Cross-domain login still requires signed authorization, state validation and one-time Ticket exchange.

The application key with suffix `:center` stores the center token digest. The center key with suffix `:apps` indexes token digests for this browser during login and logout. Sessions default to two hours. Application tokens use the shorter of the remaining center TTL and the local limit. Reads leave TTLs unchanged and return a zero `SessionInfo.ExpiresAt`. Ticket lifetime limits redemption only.

**Use the SSO logout flow or the center backend's `Revoke` for early revocation.** Manually deleting the center key, shortening its TTL or evicting it early leaves issued application tokens active. Ensure sessions and indexes expire on schedule without early eviction. Built-in Redis and SSO memory stores use conditional updates to preserve concurrent registrations. Custom stores without `CompareAndSwapBytes` serialize updates only within one backend and its copies.

When upgrading lightweight pattern two from v1, switch the center and applications to v2 together and sign in again. Old mappings expire on their original TTL. A v1 center digest must never be treated as a login ID.

Keep `NewSessionBackend` and signed cookies for account logout or mixed deployments. To migrate, update the center and applications together, remove account logout routes, restart pending flows and sign in again. Custom backends implement `CenterSessionResolver` with a unique `CenterSessionID` per login. Return that ID, subject and deadline with an empty token. Preserve `SessionGrant` on child creation and reads.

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

Mixed centers use `NewSessionBackend` and signed cookies to link sessions across deployments. All applications can initiate browser logout. The center identifies the current login by its cookie.

| `ScopedLogoutHandler` scope | Effect |
| --- | --- |
| `LogoutScopeApplication` | Revoke one local terminal in patterns two and three. Shared cookies return 409 |
| `LogoutScopeBrowser` | Revoke one center login, its linked Tickets and corresponding application terminals. Keep other logins active |
| `LogoutScopeAccount` | Patterns two and three with full sessions can revoke the account's center sessions, SSO credentials and registered terminals |

A browser means one center login lifecycle. Clearing cookies and logging in again creates a new link. Lightweight pattern two revokes application tokens through a per-login index. Full sessions use `browser.ResolveSession` or `SharedSessionHandler` to check the live center session.

For mixed deployments use `DefaultHTTPOptions()`, `Sessions`, a signed cookie, `CheckSign`, `EnableSLO` and `ReplayProtection`. Set `LogoutOrigin` to the public center origin including scheme and non-default port without a trailing slash or path. Use signing and replay protection at applications too. The backend must provide a stable, unique `CenterSessionID` per login and support token and account revocation.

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

Only enable `BrowserLogout` for independent applications with a link-aware callback. Patterns one and two keep their existing registration types. A nonempty global return path is combined with the application's origin and must exactly match `LogoutRedirectURI`. An empty path requests a JSON result. Use a public landing page.

```go
app.POST("/sso/notify", browser.LogoutCallbackHandler())
app.POST("/leave", browser.ScopedLogoutHandler(sso.LogoutScopeApplication, "/signed-out"))
app.POST("/browser-logout", browser.ScopedLogoutHandler(sso.LogoutScopeBrowser, "/done"))
app.POST("/logout", browser.ScopedLogoutHandler(sso.LogoutScopeAccount, "/done"))
```

The same-origin application POST signs navigation bound to the initiating login. The center GET displays a confirmation page. The same-origin confirmation POST checks the signature, login and one-time nonce. Canceling leaves sessions intact. Setting `LogoutOrigin` rejects unscoped requests at that center. Migrate initiating applications together. Pattern one requires `LogoutOrigin` for logout and rejects legacy account logout requests. Administrative `LogoutAccount` requires account revocation support.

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
