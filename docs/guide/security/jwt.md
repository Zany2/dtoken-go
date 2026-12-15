# JWT Guide

[中文文档](../security/jwt_zh.md) | English

Here dt names the root, adapter contract, and dgenerator generator/dgenerator. Build registers automatically; use auth.Login(ctx, dt.LoginOptions{...}), dt.LoginID, or dt.AuthType(name).

## Overview

The current project supports switching the token generation style to `JWT` through:

- `dt.NewBuilder().TokenStyle(adapter.TokenStyleJWT).JwtSecretKey(key)`
- `dt.NewBuilder().JwtSecret(key)` sets both the style and the key

## Important Note

In the current implementation, JWT only changes the token format. It does not make the whole system fully stateless.

The server stores a primary token record, details and a Session, adding Extra, throttle and activity records as needed. Regular `CheckLogin` uses [server-side login state](../core/authentication.md). Calling `ValidateJWT` alone cannot detect a server-side logout or kickout.

That means:

1. `Kickout`, `Replace`, and `Logout` still work
2. permissions, roles, disable checks, and session features still work
3. storage backends such as Memory or Redis are still meaningful

## JWT Claims

The current generator writes claims like:

```json
{
  "loginId": "10001",
  "device": "web",
  "deviceId": "chrome-mac",
  "jti": "93a9f2b4-a7ea-4f71-a8f1-679f2c20b249",
  "iat": 1710000000,
  "exp": 1710003600
}
```

The built-in generator includes `loginId`, `device`, `deviceId` and `iat`, adding `exp` only for a positive global `Timeout`. Each independent issuance includes a random `jti` to distinguish tokens generated within the same second. Older tokens without `jti` remain readable.

## Basic Usage

```go
package main

import (
    dt "github.com/Zany2/dtoken-go"
    "context"

    "github.com/Zany2/dtoken-go/storage/memory"
    adapter "github.com/Zany2/dtoken-go/contract"
)

func initDToken() {
    _, err := dt.NewBuilder().
        Storage(memory.NewStorage()).
        TokenStyle(adapter.TokenStyleJWT).
        JwtSecretKey("your-very-strong-secret-key").
        Timeout(2 * 60 * 60).
        RenewMaxRefresh(3600).
        Build()
    if err != nil {
        panic(err)
    }
}

func main() {
    initDToken()
    defer dt.CloseAll()

    ctx := context.Background()
    token, _ := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web", DeviceID: "chrome-mac"})
    _ = token
}
```

### Shortcut

```go
auth, err := dt.NewBuilder().
    Storage(memory.NewStorage()).
    JwtSecret("your-very-strong-secret-key").
    Timeout(2 * 60 * 60).
    RenewMaxRefresh(3600).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`JwtSecret(...)` both enables JWT style and sets the secret.

## Login and Validation

```go
ctx := context.Background()

token, err := dt.Login(ctx, dt.LoginOptions{LoginID: "10001", Device: "web"})

isLogin := dt.IsLogin(ctx, token)
loginID, err := dt.GetLoginID(ctx, token)
info, err := dt.GetTokenInfo(ctx, token)
ttl, err := dt.GetTokenTTL(ctx, token)
```

The usage is the same as with UUID or random token styles.

## Generator APIs

```go
generator := dgenerator.NewGenerator(7200, "your-secret", adapter.TokenStyleJWT)

token, err := generator.Generate("10001", "web", "chrome-mac")
claims, err := generator.ParseJWT(token)
err = generator.ValidateJWT(token)
loginID, device, deviceID, err := generator.GetLoginInfoFromJWT(token)
```

## Configuration

| Option | Description |
|------|------|
| `TokenStyle(adapter.TokenStyleJWT)` | enable JWT style |
| `JwtSecretKey(key)` | set the JWT secret |
| `JwtSecret(key)` | enable JWT and set the secret in one step |
| `Timeout(seconds)` | Sets the lifetime used for `exp` by the built-in generator and the default server TTL. Per-login `LoginOptions.Timeout` overrides only the server TTL |
| `AutoRenew(true)` | controls server-side renew behavior |

`exp` is fixed at issuance. Server-side renewal does not rewrite the signed token, so `ParseJWT` / `ValidateJWT` still check its original expiration claim. Issue a new token when the JWT claim lifetime must be extended.

## Security Notes

### Use a Strong Secret

When `TokenStyleJWT` is enabled, explicitly configure `JwtSecretKey`. Empty or whitespace-only keys and the public default `dtoken-go` (including surrounding whitespace) are rejected. Use a long, random secret in production. Valid custom keys are used byte-for-byte without trimming whitespace.

The builder rejects these invalid keys during configuration validation. Direct JWT generation, parsing, and validation through `dgenerator` also return parameter errors. Tokens previously signed with the default key no longer pass JWT validation; configure a new key and log in again.

The generator only signs and accepts `HS256`, rejecting `HS384`, `HS512`, and other algorithms. `GetLoginInfoFromJWT` accepts older tokens without `device` or `deviceId` and returns empty strings for missing fields. Present fields must be strings; `null` and other types return errors.

### Do Not Treat It As Fully Stateless

If you need a truly stateless authentication architecture, that is not the current design goal of this project. Here, JWT is better understood as:

1. a token format option
2. a convenient way to inspect basic claims
3. something that coexists with session, permission, and login-state features

### Use HTTPS

JWT is signed, not encrypted. It should still be transported over HTTPS in production.

## JWT vs Regular Token

| Item | JWT Style | UUID / Random Style |
|------|------|------|
| Token readability | higher | lower |
| Token length | longer | shorter |
| Server-side storage | still required | required |
| Kickout / Replace | supported | supported |
| Permissions / Session | supported | supported |

## Related Documentation

- [Authentication Guide](../core/authentication.md)
- [Token Styles](../core/token-style.md)
- [Redis Storage](../integration/redis-storage.md)
- [Framework Integration Guide](../integration/framework-integration.md)
