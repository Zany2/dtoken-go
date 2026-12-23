# Bidirectional messages and profile synchronization

All three [managed deployments](DEPLOYMENT_MODES.md) support optional synchronous HTTP messages between services. Pattern two still contacts the center for profile requests even with local Ticket exchange. Normal login, session checks and logout do not trigger messages.

| Use case | Caller | Receiver |
| --- | --- | --- |
| Fetch the current profile | Application `browser.CurrentUser(c)` | Center `opts.LoadUser` |
| Synchronize one user | Center `center.PushUser(ctx, clientID, centerID)` | Application `ClientMessages.SyncUser` |
| Send to the center | Application `browser.SendMessage(ctx, name, data, out)` | Center `opts.Messages[name]` |
| Send to an application | Center `center.SendMessage(ctx, clientID, name, data, out)` | Application `ClientMessages.Handlers[name]` |

## Fetch the current profile

During [managed startup](CONFIGURATION.md), configure `LoadUser` before creating the center. Select the fields each application may read for the given account. This example lets the orders application read the demo user's display name.

```go
opts.LoadUser = func(ctx context.Context, clientID, centerID string) (map[string]any, error) {
    if clientID != "orders" || centerID != "demo-1001" {
        return nil, sso.ErrAuthorizationDenied
    }
    return map[string]any{"displayName": "Demo"}, nil
}
```

Use a built-in backend or a custom `CenterSessionResolver`. With an Auth-backed center in any deployment, profile queries match the token digest against the account’s terminals and recheck the login and subject. Managed Ticket exchange also verifies the link. Ordinary application login checks skip this lookup. Each of `RegisterWithLogin`, `Register` and `Handler` mounts the center receiver. An application that only fetches profiles can omit `MessageURL` and its own receiver.

```go
router.GET("/profile", browser.RequireLogin(), func(c *gin.Context) {
    c.Header("Cache-Control", "no-store")
    user, err := browser.CurrentUser(c)
    if err != nil {
        switch {
        case errors.Is(err, sso.ErrStorageUnavailable), errors.Is(err, sso.ErrAuthorizationPolicyUnavailable):
            c.AbortWithStatus(http.StatusServiceUnavailable)
        case errors.Is(err, sso.ErrSessionRevoked):
            c.AbortWithStatus(http.StatusUnauthorized)
        case errors.Is(err, sso.ErrAuthorizationDenied):
            c.AbortWithStatus(http.StatusForbidden)
        default:
            c.AbortWithStatus(http.StatusBadGateway)
        }
        return
    }
    c.JSON(http.StatusOK, gin.H{"localId": sso.CurrentLoginID(c), "profile": user})
})
```

`CurrentUser` resolves the shared session in pattern one and the local session's center grant in patterns two and three. It sends the center account and a non-bearer session reference, keeping user tokens local. The center checks the original login and, in pattern three, the registered application binding. `UserProfile.CenterID` identifies the center account. `CurrentLoginID(c)` returns the mapped local account. The existing `ClientApp.UserInfo` still works with credentials. See the [independent storage example](examples/independent/README.md).

## Handle message errors

For rejected messages, declare `var failure *sso.MessageError` and use `errors.As(err, &failure)` to inspect the HTTP status in `failure.StatusCode` and the protocol code in `failure.Code`. A missing or unreadable code is zero. Both receivers send a public classification in `extra.reason`. Use `errors.Is` to check a cause. The client only restores a cause when the reason, status and code agree.

For example, an inactive center session and failed application authentication can both produce HTTP 401. Only `ErrSessionRevoked` indicates an inactive session. The example treats application authentication failures as upstream errors. Transport errors and context cancellation retain their original behavior.

## Push a profile from the center

Set `application.MessageURL = "https://orders.example.org/sso/messages"` on both sides before calling `application.Registration()` or `application.NewBrowserClient(...)`. Use a registered application origin and a query-free path separate from logout notifications. Add the receiver to your existing `BrowserRoutes` before mounting the routes once.

```go
routes.Messages = &sso.ClientMessages{
    SyncUser: func(ctx context.Context, user sso.UserProfile) error {
        return saveProfile(ctx, user.CenterID, user.Attributes)
    },
}
if err := browser.RegisterRoutes(router, routes); err != nil {
    return err
}
```

Implement `saveProfile` with your own account mapping and idempotent persistence. After committing a change, call `center.PushUser(ctx, "orders", "demo-1001")` and check its error. Pushes also work for offline users and use the same `LoadUser` projection. Both operations apply any configured `AuthorizationPolicy` at `AuthorizationInspect` with no credential scopes.

For messages in both directions and profile updates, the receiver checks the request context again after the handler succeeds. It withholds acknowledgment if the request has been canceled or timed out. Business writes may already have completed and the nonce remains consumed. If you decide to retry, call the sending API again to create a fresh request. Include a version in the profile and reject older versions in your storage if ordering matters. The framework does not enqueue messages, retry automatically, change sessions or create users.

## Business messages

Configure `opts.Messages` before creating the center. The following handler answers a request from the orders application.

```go
opts.Messages = map[string]sso.MessageHandler{
    "catalog.version": func(ctx context.Context, clientID string, data json.RawMessage) (any, error) {
        if clientID != "orders" {
            return nil, sso.ErrAuthorizationDenied
        }
        return 42, nil
    },
}
```

Declare `var version int` and call `err := browser.SendMessage(ctx, "catalog.version", nil, &version)`. Pass `nil` as the final argument for acknowledgment only. For reverse delivery, register `MessageURL` and add handlers under `routes.Messages.Handlers`. Lower-level clients can use `ClientApp.SendMessage` and `ClientApp.MessageHandler` directly.

- Handlers receive the authenticated application ID and must authorize the operation and validate its data. Names match exactly. Reserved names are `ticket.exchange`, `session.signout`, `session.logout_callback`, `user.current` and `user.sync`.
- Enable signing and replay protection with a dedicated key per application. The center also checks any configured `ClientSecret`. Use HTTPS in production. Each direction has its own action, `sso.message.center` or `sso.message.client`.
- Both receivers default to `POST /sso/messages`. Customize `Endpoints.Message` at the center and `Endpoints.ClientMessage` at the application. Managed startup derives the application path from `MessageURL`. Configuring a destination alone leaves receivers disabled.
- Requests use URL-encoded POST forms without a query. `Params.Name` carries the name and `Params.Message` the JSON data. Match custom names at both ends. [Request limits](REQUEST_LIMITS.md) apply. Applications use `HTTPClient` and the center uses `MessageHTTPClient`. Defaults are a 10-second timeout and a 1 MiB response limit.
