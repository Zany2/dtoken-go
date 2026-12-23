# Advanced Features

English | [中文文档](advanced-features_zh.md)

This page lists advanced DToken-Go capabilities that can be used on top of the normal login, logout, permission, and role APIs.

The following are topic-specific fragments. ctx is the current context.Context; place fragments returning errors in an error-returning function. dt names the root package, listener names event, and the SSO fragment additionally imports the independent sso module. Auth introspection and refresh-token APIs are separate from capability services.

## Explicit composition

These examples use Auth and independent capability services. Build registers Auth automatically; compose capabilities through constructors and inject them with WithCapabilities, without separately registering capability services. Use BuildInstance for an unregistered Auth.

```go
import (
    dt "github.com/Zany2/dtoken-go"
    "github.com/Zany2/dtoken-go/nonce"
    "github.com/Zany2/dtoken-go/ticket"
    "github.com/Zany2/dtoken-go/shortkey"
)

auth, err := dt.NewBuilder().Build()
if err != nil {
    panic(err)
}
defer auth.Close()
cfg := auth.Config()
nonceManager, err := nonce.NewDefaultNonceManager(cfg.AuthType, cfg.KeyPrefix, auth.Storage())
if err != nil {
	return err
}
nonceService := nonce.NewService(nonceManager, auth)
ticketManager, err := ticket.NewDefaultManager(cfg.AuthType, cfg.KeyPrefix, auth.Storage(), auth.Codec())
if err != nil {
	return err
}
ticketService := ticket.NewService(ticketManager, auth)
shortKeyManager, err := shortkey.NewDefaultManager(cfg.AuthType, cfg.KeyPrefix, auth.Storage(), auth.Codec())
if err != nil {
	return err
}
shortKeyService := shortkey.NewService(shortKeyManager, auth)
```

Service interfaces live in contract/nonce, contract/ticket, and contract/shortkey. HTTP binds these interfaces through WithCapabilities and supports custom implementations. Services borrow Auth components and do not close them; stop using those components when Auth closes.

## Token Introspection

Token introspection checks whether a token is currently active without renewing it. It returns ownership information, TTL, permissions, roles, token extra data, and an inactive reason.

Introspection checks account and device restrictions, the inactivity policy, and the account Session. It does not renew a valid credential or update its last activity. If a locked recheck confirms inactivity expiry, it still retires the credential. The returned `ActiveTimeout` is the limit in seconds used by the successful check; `0` means no limit.

Introspection reads the TTL before loading `Extra`. After resolving permissions and roles, it reads the primary token record once more to verify the account, login instance, and revocation status. If the credential has become inactive or the token has been reused, the result contains only `Active=false` and the reason. Missing expected `Extra` on a still-valid credential returns `ErrKeyNotFound`. Storage and provider failures return an error. The reads are not an atomic snapshot; `ExpiresIn` reflects the remaining seconds at the TTL lookup.

```go
info, err := auth.IntrospectToken(ctx, token)
if err != nil {
	return err
}
if !info.Active {
	fmt.Println("invalid reason:", info.Error)
	return nil
}
fmt.Println(info.LoginID, info.ExpiresIn, info.Permissions, info.Roles)
```

Use the request context from GetDTokenContext(r) for IntrospectToken. Default and named-system calls live in the root package; frameworks do not re-export them.

## Refresh Token

Rotation consumes the old refresh token once, issues a replacement pair, then retires the old access token. Failed issuance does not restore the consumed refresh token; the old access token remains until its original expiry unless another operation terminates it.

Natural access-token expiry preserves an independently valid refresh credential. Rotation prunes expired session terminals while preserving other terminals and account data. Explicit logout, kickout, or replacement cleans up linked refresh credentials.

New reverse indexes from access tokens to refresh tokens use the refresh lifetime so access-token renewal does not lose revocation links. Existing shorter-lived indexes are not migrated automatically; newly issued or rotated pairs use the new rule.

Consumption prefers `AtomicStorage.GetAndDelete`. Basic storage is serialized by the account lock within one Manager, without atomic consumption guarantees across instances or processes.

```go
pair, err := auth.LoginWithRefreshToken(ctx, "user-1001")
if err != nil {
	return err
}

nextPair, err := auth.RefreshToken(ctx, pair.RefreshToken)
if err != nil {
	return err
}

ttl, err := auth.GetRefreshTokenTTL(ctx, nextPair.RefreshToken)
if err != nil {
	return err
}
fmt.Println(ttl)

_ = auth.RevokeRefreshToken(ctx, nextPair.RefreshToken)
```

The default refresh-token TTL is `30` days. You can override it globally with `RefreshTokenTimeout(...)` or per login with `LoginWithRefreshTokenOptions(...)`.

## Temporary Ticket

For one-time tickets, temporary authorization, and system-to-system ticket exchange.

Ticket validation and state updates use the precise `ExpiresAt` deadline. `CreateTime` remains a Unix timestamp in seconds and `ExpiresIn` remains the TTL rounded up to seconds. Stored tickets without `ExpiresAt` retain their previous whole-second expiration behavior.

Consumption prefers `contract.AtomicStorage`. With plain `Storage`, consumption and revocation are serialized within one Ticket manager instance; this fallback does not provide atomic consumption across manager instances or processes. Use atomic storage when multiple instances share tickets.

```go
createdTicket, err := ticketService.CreateTicket(ctx, ticket.CreateOptions{LoginID: "user-1001"})
if err != nil {
	return err
}

result, err := ticketService.ConsumeTicket(ctx, createdTicket.Ticket)
if err != nil {
	return err
}
fmt.Println(result.Ticket.LoginID)
```

## Short-Key Access Credential

For short-link access, QR confirmation, temporary authorization, and system-to-system ticket exchange.

Short keys use the precise `ExpiresAt` deadline for validation and state updates. `CreateTime`, `UpdateTime`, and `ExpiresIn` retain their second-based units; stored keys without `ExpiresAt` retain the previous expiration rules.

Creation writes, confirmation, consumption, and revocation are serialized within each ShortKey manager instance. Creation and consumption prefer `contract.AtomicStorage`; plain `Storage` supports a local fallback. This instance lock does not coordinate separate managers or processes, and atomic create/consume operations do not make cross-instance confirmation and revocation transactional.

```go
createdKey, err := shortKeyService.CreateShortKey(ctx, shortkey.CreateOptions{})
if err != nil {
	return err
}

confirmedKey, err := shortKeyService.ConfirmShortKey(ctx, createdKey.Key, shortkey.ConfirmOptions{LoginID: "user-1001"})
if err != nil {
	return err
}

result, err := shortKeyService.ConsumeShortKey(ctx, confirmedKey.Key)
if err != nil {
	return err
}
fmt.Println(result.ShortKey.LoginID)
```

## SSO

For unified login, ticket exchange, cross-system login-state sharing, and unified logout. SSO lives in the optional module `github.com/Zany2/dtoken-go/sso`; it is not coupled to the base auth architecture and only depends on storage and codec adapters. It provides primitives for Ticket, shared token, remote session, and OAuth2 authorization-code modes, plus HTTP service wrappers for redirect, token exchange, introspection, revoke, userinfo, logout, and callback handling. See [SSO](../../../sso/README.md) for details.

```go
server := sso.NewServer()
defer server.Close()
err := server.RegisterClient(&sso.Client{
	ClientID:     "app-a",
	ClientSecret: "secret-a",
	RedirectURIs: []string{
		"https://app.example.com/sso/callback",
	},
	Modes: []sso.Mode{sso.ModeTicket},
})
if err != nil {
	return err
}

ticket, err := server.GenerateTicket(
	ctx,
	"app-a",
	"user-1001",
	"https://app.example.com/sso/callback",
	nil,
	nil,
)
if err != nil {
	return err
}

info, err := server.ConsumeTicket(
	ctx,
	ticket.Ticket,
	"app-a",
	"secret-a",
	"https://app.example.com/sso/callback",
)
if err != nil {
	return err
}
fmt.Println(info.LoginID)
```

## Nonce Anti-Replay

One-time random value generation, verification, and consumption to prevent replay attacks.

```go
nonce, err := nonceService.GenerateNonce(ctx)
if err != nil {
	return err
}

err = nonceService.VerifyAndConsumeNonce(ctx, nonce)
```

## Event Listener

The event system can listen to login, logout, renewal, permission, role, ban, unban, and other core lifecycle events.

```go
eventMgr := auth.EventManager()
eventMgr.RegisterFunc(listener.EventAll, func(data *listener.EventData) {
	fmt.Println(data.Event, data.LoginID)
})
```

## Related Documentation

- [Auth instance API](../../api/auth.md)
- [Lifecycle](../../design/api-lifecycle.md)
- [SSO Redis storage](../../../sso/README.md#redis-storage)
