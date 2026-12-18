# Authentication Guide

[中文文档](../core/authentication_zh.md) | English

Here `dt` names the root package. `Build()` registers automatically; use `dt.XXX()` for the default namespace or `dt.AuthType("user").XXX()` for another namespace. Business method signatures match Auth methods. See [Auth API](../../api/auth.md).

## Basic Login

### Initialization

<!-- dtoken-compile: complete-example -->
```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "context"

    "github.com/Zany2/dtoken-go/storage/memory"
)

func initDToken() {
    _, err := dt.NewBuilder().
        Storage(memory.NewStorage()).
        Build()
    if err != nil {
        panic(err)
    }
}

func main() {
    initDToken()
    defer dt.CloseAll()

    ctx := context.Background()
    token, _ := dt.Login(ctx, dt.LoginOptions{LoginID: "10001"})
    _ = token
}
```

### Simple Login

```go
ctx := context.Background()

// Default login
token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001"})

// Login with device type
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web"})

// Login with device type and device ID
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "app", DeviceID: "ios-iphone-15"})
```

### Login With Custom Timeout

```go
ctx := context.Background()

// Set a dedicated 2-hour TTL for the current token
token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Timeout: 2*time.Hour})

// Combine timeout with device type and device ID
token, err = dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Timeout: 2*time.Hour, Device: "web", DeviceID: "chrome-mac"})
```

A positive `LoginOptions.Timeout` is passed to storage as supplied at issuance. Otherwise the global lifetime applies. Token details store whole seconds rounded up. Shared login, automatic renewal, and `LoginByToken` use that stored duration. For example, an initial `1500*time.Millisecond` becomes 2 seconds on reuse. Use whole seconds for a consistent lifetime across renewals.

### Renew Login By Existing Token

```go
ctx := context.Background()

err := dt.LoginByToken(ctx, token)
```

`LoginByToken` validates the token and Session, then schedules forced renewal using the stored token duration. It bypasses the automatic threshold and interval. If the pool is unavailable, renewal runs inline. A `nil` result confirms foreground validation. Check storage and `EventRenew` for the renewal outcome.

`RenewTimeout(ctx, token, timeout)` changes the lifetime synchronously. A positive duration selects the requested lifetime. Otherwise the global setting applies. Manual renewal preserves the last activity timestamp and any longer or unlimited Session lifetime. Both entry points read token details once under the account lock during foreground validation. Manual renewal rechecks the primary mapping before writing, updates only the TTL of a finite primary key, and re-encodes details only when the stored duration in seconds changes. Unlimited lifetimes use `Persist` when available, with a read and write of the original value as the fallback.

Automatic renewal compares the storage TTL against its threshold without rounding to whole seconds; an unexpired token with less than one second remaining can still renew. Shared login invalidates older queued maintenance so it cannot overwrite newer activity. A limited token that expires before renewal does not emit a successful renewal event.

Automatic and forced renewal workers recheck required activity records, including per-token policies that disable inactivity checks in dynamic mode. When a timeout applies, the worker uses the later of the stored timestamp and pending activity for the same login. Missing or malformed records and inactivity timeouts reached while queued prevent renewal. This check adds no foreground storage requests.

If the activity timestamp or policy TTL update fails, the worker skips `EventRenew`. Multi-key updates run sequentially. A later failure leaves earlier TTL updates in place.

## Check Login Status

`IsLogin`, `CheckLogin`, and `GetLoginID` share one validation path. A closed Manager or an empty token requires no storage access. Otherwise, validation reads the primary token record once to determine identity and state. It stops immediately if the record is missing, invalid, or revoked. For a valid primary record, it reads the activity record once if `ActiveTimeout > 0 || DynamicActiveTimeout` is true. Validation skips token details, Session, Extra, restriction records, and the general Codec. Renewal, activity refresh, and timeout cleanup can perform additional storage operations.

On failure, `IsLogin` returns `false`, `CheckLogin` returns the cause, and `GetLoginID` returns an empty ID and the same kind of error. A storage read failure returns `ErrStorageUnavailable`. A missing or malformed required activity record, including a boolean, fractional, or negative timestamp, returns `ErrInvalidToken`. Only confirmed inactivity returns `ErrActiveTimeout`.

For restricted access, explicitly set `CheckDisable: true` in HTTP checks or call the appropriate `CheckDisable`, `CheckDisableDevice`, and `CheckDisableDeviceAndDeviceID` operations at the business entry. Permission/role checks and token-based Session access do not imply restriction checks. Introspection, new login, and refresh issuance continue to enforce restrictions.

```go
ctx := context.Background()

// Boolean check
isLogin := dt.IsLogin(ctx, token)

// Returns an error if the token is invalid
err := dt.CheckLogin(ctx, token)
```

Check the entry point when diagnosing failures. With an available Manager, `dt.CheckLogin` returns `ErrInvalidToken` for empty tokens, missing primary records (including natural expiry) and logout. While their markers exist, kickout and replacement return `ErrTokenKickout` and `ErrTokenReplaced`. HTTP `Auth().CheckLogin` returns `ErrNotLogin` if valid bindings yield no token. Middleware using `CheckLogin` can map credential errors through `LoginError`. See the [validation checks](../integration/validation.md).

## Get Login Information

### Get Login ID

```go
ctx := context.Background()

loginID, err := dt.GetLoginID(ctx, token)
```

### Get Token Info

`GetTokenInfo` reads stored metadata; success does not prove the token is logged in. It does not check account/device bans, inactivity timeout, or session validity. Use `IsLogin` or `CheckLogin` for ordinary login validation. These methods and identity queries such as `GetLoginID` validate credentials and enabled inactivity timeout without reading Session or restriction records on the normal path. Access credentials use fixed-field parsing only; the runtime rejects unknown formats without Codec decoding. Storage TTL determines absolute expiry, and background maintenance checks renewal eligibility.

Operations requiring Session content and `IntrospectToken` still validate the account Session. Introspection checks the token TTL before loading `Extra`. Permission and role queries by account or token prefer AccessProvider and load the Session only when the provider is absent or returns nil. Deleting or corrupting a Session alone does not revoke a token for ordinary login checks. Use logout or kickout APIs to revoke credentials.

Inactivity cleanup loads the Session. Automatic renewal checks restrictions and the Session TTL, stopping if the key is missing without decoding its contents. Activity-only maintenance rechecks the credential lifecycle without reading the Session or restriction records.

```go
ctx := context.Background()

info, err := dt.GetTokenInfo(ctx, token)
if err == nil {
    fmt.Println("Auth Type:", info.AuthType)
    fmt.Println("Login ID:", info.LoginID)
    fmt.Println("Device:", info.Device)
    fmt.Println("Device ID:", info.DeviceID)
    fmt.Println("Create Time:", info.CreateTime)
    fmt.Println("Timeout:", info.Timeout)
    fmt.Println("Active Timeout:", info.ActiveTimeout)
    fmt.Println("Extra:", info.Extra)
}
```

Current `TokenInfo` includes:

- `AuthType`
- `LoginID`
- `Device`
- `DeviceID`
- `CreateTime`
- `Timeout` (positive seconds or `-1` for unlimited lifetime). The engine resolves a zero login option at issuance and rejects a stored `0` when reading token details.
- `ActiveTimeout` (seconds; `0` means inherit the manager setting)
- `Extra`

Login checks that `Extra` and `TerminalExtra` can be encoded before cleaning up or replacing existing logins. Non-nil Token `Extra` is encoded once with the configured Codec; the login keeps a byte copy of that result and reuses it when writing the separate extension key. Nil creates no extension key, while an empty map still does. `TerminalExtra` is prevalidated and later encoded as part of the complete Session. Refresh-token issuance and rotation use the same login path, but their complete refresh records still require separate encoding. This optimization changes neither public APIs nor the storage format.

### Get Additional Token Fields

```go
ctx := context.Background()

device, err := dt.GetDevice(ctx, token)
deviceID, err := dt.GetDeviceID(ctx, token)
createTime, err := dt.GetTokenCreateTime(ctx, token)
ttl, err := dt.GetTokenTTL(ctx, token)
```

`GetTokenTTL` reads the primary key’s lifetime in whole seconds without scheduling renewal. `-2` means missing, `-1` means persistent, and `0` can mean less than a second remains. An invalidation marker can still have a positive TTL. Use `CheckLogin` to determine login state.

## Logout

### Logout By Token

```go
ctx := context.Background()

err := dt.LogoutByToken(ctx, token)
```

### Logout By Account Dimension

```go
ctx := context.Background()

// Logout all terminals of one account
err := dt.LogoutByLoginID(ctx, "10001")

// Logout all terminals of one device type
err = dt.LogoutByDevice(ctx, "10001", "web")

// Logout a single terminal by device type + device ID
err = dt.LogoutByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

## Kickout

### Kickout By Token

```go
ctx := context.Background()

err := dt.KickoutByToken(ctx, token)
```

### Kickout By Account Dimension

```go
ctx := context.Background()

err := dt.KickoutByLoginID(ctx, "10001")
err = dt.KickoutByDevice(ctx, "10001", "web")
err = dt.KickoutByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

Kicked tokens are not deleted immediately. They are marked with the `kickout` state and will fail later checks with the corresponding error.

## Replace

### Replace By Token

```go
ctx := context.Background()

err := dt.ReplaceByToken(ctx, token)
```

### Replace By Account Dimension

```go
ctx := context.Background()

err := dt.ReplaceByLoginID(ctx, "10001")
err = dt.ReplaceByDevice(ctx, "10001", "web")
err = dt.ReplaceByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

Replaced tokens are marked with the `replaced` state, which is useful for "new login overrides old login" scenarios.

### Retirement Operation Costs

Account, device-type and concrete-device operations load the Session once under the account lock and select the target terminals. Each normally valid primary credential is read once and reused for ownership checks, liveness checks and Extra deletion, without reading the Extra payload. Kickout and replacement use the matched terminal directly, avoiding repeated Session scans and copies of terminal, role or permission lists.

Logout deletes the selected primary, detail and Extra keys in a batch. Kickout and replacement write individual state markers using the remaining TTL when available. When a primary record has expired or already holds a retirement marker, scoped logout still removes the stale Session entry and verified refresh bindings belonging to the account. It preserves the existing cause and skips the logout event for that entry. Renewal and activity keys are removed in one batch. The engine saves a changed Session once or deletes it if empty, then releases the account lock before dispatching events.

Direct `Logout`, `Kickout`, and `Replace` normally read the primary record three times. The first read identifies the account and login lifecycle. Under the account lock, the engine reads the details once and checks ownership. After loading the Session, it rechecks the primary `AccessID` and revocation state. A changed lifecycle stops the old request even when the account and device metadata match. This path reads and decodes the Session once and skips the Extra payload. Activity checks, TTL queries and refresh cleanup are counted separately.

An explicitly selected credential can still be retired if the Session or terminal entry is missing. Corrupt or foreign Sessions and storage failures return errors. Suspected inactivity requires additional context and a lock-held recheck, which can add reads.

These steps run sequentially without a multi-key transaction. A storage failure returns an error and can leave some credentials already retired. The Session index is persisted only after cleanup succeeds, allowing another account/device cleanup attempt. Retrying kickout or replacement does not emit duplicate events for state markers already written by the failed operation.

## Online Terminal Statistics

```go
ctx := context.Background()

count, err := dt.GetOnlineTerminalCount(ctx, "10001")
webCount, err := dt.GetOnlineTerminalCountByDevice(ctx, "10001", "web")
singleCount, err := dt.GetOnlineTerminalCountByDeviceAndDeviceID(ctx, "10001", "app", "ios-iphone-15")
```

## Login Configuration

The configuration fragments below are alternative builds. Do not build the same registered namespace repeatedly in one process; use BuildInstance for independent instances with the same name.

### Concurrent Login

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`IsConcurrent(true)` allows multiple active terminals for the same account.  
`IsConcurrent(false)` lets the new login handle older terminals according to the current strategy.

### Shared Token

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    IsShare(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

With both `IsConcurrent` and `IsShare` enabled, login searches the terminal list newest first for an eligible token. Only nonempty device fields after trimming constrain the selection:

| Supplied fields | Eligible terminals |
|---|---|
| Neither | Any device |
| Only `Device` | Same device type |
| Only `DeviceID` | Same device ID, regardless of type |
| Both | Same type and ID |

Each restriction scope is queried once per login attempt. Additional device scopes on a candidate are still checked. Results are not reused across requests.

A nonempty `Token`, nonzero `Timeout` or `ActiveTimeout`, or non-nil `Extra` or `TerminalExtra` skips reuse. Disabling sharing or requesting a refresh-token pair also issues a separate token.

Shared login keeps the original token identity and timeout policy. Unchanged primary and detail values are renewed with `Expire`, or with optional `Persist` for unlimited lifetimes; Extra follows the same lifetime without decoding its contents. Ordinary storage without Persist reads and writes back the raw value for unlimited lifetimes, without atomicity between those operations. Session retains a longer or unlimited lifetime; activity and renewal markers still refresh, and successful reuse still emits the shared-login event. A missing key encountered during renewal returns an error rather than recreating the missing credential. This reduces value rewriting, not necessarily command counts.

### Max Login Count

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(3).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

When `MaxLoginCount > 0`, older terminals beyond the limit are removed automatically.

### Session Writes During Login

A new login combines expired-entry pruning, overflow eviction or replacement, and terminal insertion into one final Session save. It no longer serializes and writes the entire session after each removal. Shared login saves no Session content when the list is unchanged, and saves once after necessary pruning or eviction. Token states, auxiliary keys, and TTL maintenance still have separate costs; these counts cover Session content writes only.

These counts describe one internal login phase. Refresh-token rotation also retires the old terminal, whose logout phase can write the Session separately.

Ordinary replacement preserves account data, historical counts, and a longer existing Session TTL. If on-demand pruning finds every old terminal invalid, the existing reset behavior remains: create a fresh Session with new account data and history, using this login's lifetime. Successful reset overwrites the old session without an intermediate Session deletion. Destroy, create, and login events still run in order after releasing the account lock.

Login-triggered replacement, overflow eviction and eviction during shared login reuse the primary record checked under the account lock for state writes and Extra deletion. These steps do not reread the primary or load the Extra payload. Occupancy validation still has its own read: a normal candidate is checked once, then rechecked if selected for retirement. This does not mean the whole login performs only one GET. State markers use the current remaining TTL, falling back to the known credential's lifetime when TTL is unavailable.

Early failures attempt to persist completed list cleanup; failed token persistence still removes the terminal appended by this login. Failure paths can require additional writes. Already retired credentials are not restored, and the operation does not provide a transaction across keys.

If the old Session was deleted or overwritten successfully, login emits one `EventDestroySession` for it after unlocking, even if issuance later fails. A failed deletion or rollback of a new, unpublished Session alone does not emit that event.

If access-token issuance fails, that login attempt does not emit `EventCreateSession` or `EventLogin`. When requesting a token pair, the access-token stage publishes its events before refresh-token issuance. A later failure does not retract those events. Check the return value or listen for `EventRefreshTokenCreate` to confirm that the pair was issued.

## Auto Renew

### Configuration

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(24 * 60 * 60).
    AutoRenew(true).
    RenewMaxRefresh(30 * 60).
    RenewInterval(60).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### How It Works

1. With `AutoRenew` enabled, successful validation schedules maintenance. Concurrent requests for the same login lifecycle share pending work.
2. The worker requires a positive remaining TTL. If `RenewMaxRefresh > 0`, the TTL must be at or below that threshold. If `RenewInterval > 0`, the worker renews only after confirming the interval marker is absent. An existing marker or a lookup error skips this renewal without changing the foreground validation result.
3. For eligible tokens, the worker checks ownership, activity policy, account and device restrictions, and the Session TTL. A missing Session stops renewal.
4. The worker updates credential and related lifetimes, releases the account lock, then publishes `EventRenew`. Valid requests that do not qualify for renewal can still refresh activity.

## Active Timeout

### Configuration

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    Timeout(24 * 60 * 60).
    ActiveTimeout(30 * 60).
    RenewMaxRefresh(3600).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

### How It Works

When `ActiveTimeout` is enabled:

1. The token gets an activity timestamp at login
2. Use the later of the stored activity time and any pending activity accepted by this Manager for the same login generation. In Unix seconds, inactivity must strictly exceed the effective timeout.
3. On success, submit maintenance. If the pool is absent or rejects the task, activity can be updated inline and ordinary auto-renewal skips this attempt.
4. On expiry, return `ErrActiveTimeout` without waiting for cleanup. The worker rechecks identity and activity before attempting to write `ACTIVE_TIMEOUT`. Rejected cleanup tasks do not run inline.

`Timeout` is the absolute expiration time, while `ActiveTimeout` is the inactivity window.

### Per-login activity policy

Manager `ActiveTimeout` is used by default. Enable `DynamicActiveTimeout(true)` on the Builder, or `config.Config.SetDynamicActiveTimeout(true)`, to allow per-token overrides.

<!-- dtoken-compile: dynamic-activity -->
```go
package main

import (
    "context"
    "log"
    "time"

    dt "github.com/Zany2/dtoken-go"
)

func main() {
    auth, err := dt.NewBuilder().
        ActiveTimeout(30 * 60).
        DynamicActiveTimeout(true).
        BuildInstance()
    if err != nil {
        log.Print(err)
        return
    }
    defer auth.Close()

    ctx := context.Background()
    token, err := auth.Login(ctx, dt.LoginOptions{
        LoginID: "1001",
        ActiveTimeout: 10 * time.Minute,
    })
    if err != nil {
        log.Print(err)
        return
    }
    if err := auth.CheckLogin(ctx, token); err != nil {
        log.Print(err)
    }
}
```

`LoginOptions.ActiveTimeout` is a `time.Duration`: zero inherits, positive values override, and negative values disable inactivity expiry. When dynamic policy is off, any nonzero override returns `ErrInvalidParam` before login side effects, without silently ignoring the option or replacing existing logins. Manager configuration and TokenInfo durations are in seconds.

Validation reads primary identity/state, then uses Manager `ActiveTimeout > 0 || DynamicActiveTimeout` to decide whether to read activity. Dynamic mode resolves the stored override, falling back to the global duration when absent. Even a disabled per-token policy requires that read; missing or malformed records never mean unlimited activity. Basic validation, terminal liveness and timeout cleanup share this rule without loading Extra.

Login creates the policy record and refresh rotation preserves its override. Manual and automatic renewal maintain its TTL. Disabled inactivity policies need no continuous timestamp refresh, but their records must not expire before the primary credential. Disabling `AutoRenew` does not disable activity refresh for accepted requests; pool rejection still falls back inline for activity.

Instances sharing a namespace must use consistent activity configuration. Do not silently toggle dynamic policy for existing tokens: this changes override interpretation. Refresh credentials with overrides are rejected before consumption if dynamic policy is disabled.

## Complete Configuration Example

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    TokenName("dtoken").
    Timeout(24 * 60 * 60).
    ActiveTimeout(30 * 60).
    AutoRenew(true).
    RenewMaxRefresh(30 * 60).
    RenewInterval(60).
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(3).
    IsReadHeader(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

## Related Documentation

- [Quick Start](../../tutorial/quick-start.md)
- [Permission Management](../core/permission.md)
- [Annotation Guide](../integration/annotation.md)
- [JWT Guide](../security/jwt.md)
