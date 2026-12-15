# Configuration Guide

Import aliases for code fragments: dt = github.com/Zany2/dtoken-go.

**[中文文档](../reference/configuration_zh.md)**

This page summarizes common DToken-Go configuration options, default behavior, and validation rules. Most projects can start with `dt.NewBuilder()` and override only the options they need.

`Build()` automatically registers and returns Auth; auth in these examples is not the underlying Manager. config names the public config package and contract the component-contract package. auth.Config() returns an independent snapshot. For runtime configuration changes, use BuildInstance followed by SetAuth to explicitly replace the same namespace after coordinating request draining; mutating the snapshot does not reconfigure the engine.

Duplicate Build calls for the same AuthType return ErrManagerAlreadyRegistered. BuildInstance creates unregistered instances, including independent instances with the same name. The snippets below are independent configuration alternatives.

`Builder.Config(cfg)` replaces all core settings with a copy. Call `Config` before individual overrides such as `Timeout`. `Config(nil)` restores the core defaults. `Builder.GetConfig()` exposes mutable build settings, while `auth.Config()` and `Manager.GetConfig()` return snapshots of built instances. See [component precedence](../integration/component-ecosystem.md) for instances and factories.

## Basic Example

```go
auth, err := dt.NewBuilder().
    // AuthType separates auth systems such as user, admin, and app.
    AuthType("user").
    // KeyPrefix is the shared storage key prefix for a project or environment.
    KeyPrefix("dtoken").
    // TokenName is the header, cookie, query, or body field used to read the Token.
    TokenName("Authorization").
    // Timeout is the absolute Token lifetime in seconds.
    Timeout(7200).
    // RefreshTokenTimeout is the absolute Refresh Token lifetime in seconds.
    RefreshTokenTimeout(30 * 24 * 60 * 60).
    // AutoRenew allows login checks to extend Token lifetime.
    AutoRenew(true).
    // RenewMaxRefresh triggers renewal when remaining TTL is less than or equal to this value.
    RenewMaxRefresh(3600).
    // RenewInterval is the minimum interval between two auto-renew operations.
    RenewInterval(60).
    // IsConcurrent controls whether one account can be online from multiple terminals.
    IsConcurrent(true).
    // IsShare controls whether a matching existing Token can be reused.
    IsShare(false).
    // MaxLoginCount limits online terminals in the configured scope.
    MaxLoginCount(5).
    // Tokens are read from headers by default; cookie, query, and body sources are optional.
    IsReadHeader(true).
    IsReadCookie(false).
    IsReadQuery(false).
    IsReadBody(false).
    // Banner and logging can be adjusted for production needs.
    IsLog(false).
    IsPrintBanner(false).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

## Common Options

| Option | Type | Default | Description |
| --- | --- | --- | --- |
| `AuthType` | `string` | `auth:` | Auth system identifier; separates managers, Tokens, Sessions, permissions, and roles |
| `KeyPrefix` | `string` | `dtoken:` | Storage key prefix, usually separated by project or environment |
| `TokenName` | `string` | `dtoken` | Header, cookie, query, or body field name used to read Tokens |
| `Timeout` | `int64` (seconds) | `2592000` | Absolute Token expiration time |
| `RefreshTokenTimeout` | `int64` (seconds) | `2592000` | Absolute Refresh Token expiration time |
| `AutoRenew` | `bool` | `true` | Whether login checks can automatically renew Tokens |
| `RenewMaxRefresh` | `int64` (seconds) | `1296000` | Auto-renew trigger threshold; renewal is considered when remaining TTL is less than or equal to this value |
| `RenewInterval` | `int64` (seconds) | `-1` | Minimum renewal interval for one Token; `-1` disables throttling |
| `ActiveTimeout` | `int64` (seconds) | `-1` | Global maximum inactive duration; `-1` disables the global limit, but dynamic policies may still enable checks |
| `DynamicActiveTimeout` | `bool` | `false` | Allow per-login inactivity overrides; nonzero overrides return `ErrInvalidParam` when disabled |
| `ConcurrencyScope` | `config.ConcurrencyScope` | `account` | Concurrency control scope: account or device |
| `IsConcurrent` | `bool` | `true` | Whether concurrent login is allowed for the same account |
| `IsShare` | `bool` | `true` | Whether concurrent login may reuse an existing Token |
| `MaxLoginCount` | `int64` (count) | `12` | Maximum online terminal count |
| `ReplacedLoginExitMode` | `config.ReplacedLoginExitMode` | `old_device` | Non-concurrent login strategy |
| `OverflowLogoutMode` | `config.LogoutMode` | `kickout` | How old Tokens are handled when max login count overflows |
| `TokenStyle` | `contract.TokenStyle` | `uuid` | Token generation style |
| `JwtSecretKey` | `string` | `dtoken-go` (placeholder) | JWT mode requires an explicitly configured secret; the default, empty, and whitespace-only keys are rejected |
| `IsReadHeader` | `bool` | `true` | Whether to read Token from headers |
| `IsReadCookie` | `bool` | `false` | Whether to read Token from cookies |
| `IsReadQuery` | `bool` | `false` | Whether to read Token from query parameters |
| `IsReadBody` | `bool` | `false` | Whether to read Token from request body |
| `AsyncEvent` | `bool` | `true` | Whether event listeners run asynchronously |
| `IsLog` | `bool` | `false` | Whether logging is enabled |
| `IsPrintBanner` | `bool` | `true` | Whether startup banner is printed |

## Namespace Rules

`AuthType` and `KeyPrefix` automatically receive a trailing `:`:

```go
dt.NewBuilder().
    AuthType("admin").
    KeyPrefix("dtoken")
```

This is equivalent to:

```text
AuthType  = "admin:"
KeyPrefix = "dtoken:"
```

Storage keys usually follow this structure:

```text
{encoded KeyPrefix}{encoded AuthType}v2:{business-prefix}{business-value}
```

For example:

```text
dtoken:admin:v2:token:xxx
dtoken:admin:v2:session:10001
```

Each namespace component is encoded independently: remove one trailing separator, escape internal `\` as `\\` and `:` as `\:`, then append `:`. For example, `AuthType = "admin:token:"` becomes the storage component `admin\:token:`, distinct from Token keys under `admin:`. A fixed `v2:` segment is then appended. Manager, Nonce, OAuth2, Ticket, and ShortKey share this rule. Applications must not add the version to KeyPrefix or AuthType; components handle namespace encoding internally.

Every unversioned deployment requires explicit migration, even with ordinary AuthType and KeyPrefix names. Stop old writers, then use [PrepareAuthUpgrade](../../design/namespace-copy.md) to convert records while preserving remaining TTLs; source and target may retain the same KeyPrefix. Historical keys that did not use the current component-boundary encoding require ownership verification and preparation first. The new runtime does not fall back to unversioned storage. Include sessions, disable markers, and refresh credentials alongside tokens; requiring fresh login does not remove the need to preserve restrictions.

Disable records store internal `loginId` and `kind` fields (`account`, `service`, or `device`), without changing public return types. Account disable keys also escape the account ID. Runtime checks use only canonical keys and require both fields. Missing loginId or kind returns ErrInvalidParam from error-returning APIs; legacy records must be converted offline even when their key suffix is unchanged. Backslash-containing ownerless records cannot distinguish raw and escaped account IDs reliably. Verify ownership against trusted data before migration; never infer it solely from an ambiguous key. Boolean queries retain their existing `false`-on-error convention; use the corresponding `Check` or `Get` method when errors must be handled.

`AuthType` and `KeyPrefix` are trimmed and receive a trailing `:` if missing. Each normalized value must contain at least one character other than `:` and no whitespace. `TokenName` is not trimmed and must be nonempty and free of whitespace. Each field is limited to `64` Unicode code points, including the trailing `:` for namespace fields.

When `IsReadHeader` or `IsReadCookie` is enabled, `TokenName` must also follow HTTP token syntax: ASCII letters, digits, and the punctuation `!#$%&'*+-.^_`, backtick, `|`, or `~`. Unicode names remain supported when only Query/Body sources are enabled.

## Numeric Validation

Time options use seconds and support `-1` as unlimited:

| Option | Allowed values |
| --- | --- |
| `Timeout` | `-1` or `> 0` |
| `RefreshTokenTimeout` | `-1` or `> 0` |
| `RenewMaxRefresh` | `-1` or `> 0` |
| `RenewInterval` | `-1` or `> 0` |
| `ActiveTimeout` | `-1` or `> 0` |

`MaxLoginCount` is a count rather than a duration; it accepts `-1` for unlimited or a value greater than `0`.

Positive time options cannot exceed `9223372036` seconds, the largest whole-second value representable by `time.Duration`. This bound does not apply to `MaxLoginCount`.

The `-1` meaning depends on the option:

- `Timeout` and `RefreshTokenTimeout`: no expiration.
- `RenewMaxRefresh`: no TTL threshold; any positive TTL can be considered for renewal.
- `RenewInterval`: no renewal throttling.
- `ActiveTimeout`: disable the global inactivity limit; dynamic per-token policies still apply when enabled.

`RenewMaxRefresh` starts at half the default 30-day lifetime (15 days). Changing `Timeout` or `TimeoutDuration` does not recalculate it. With auto-renew enabled, pair a two-hour lifetime with `RenewMaxRefresh(3600)`, for example. Keeping the default threshold in that case causes construction to fail.

Auto-renew has additional rules:

- `Timeout` cannot be `-1` when `AutoRenew(true)` is enabled.
- `RenewMaxRefresh` cannot be greater than `Timeout`.
- `RenewInterval` must be less than `Timeout`.
- If `ActiveTimeout` is enabled, `RenewInterval` must also be less than `ActiveTimeout`.

`TimeoutDuration` and `RefreshTokenTimeoutDuration` require positive durations and round fractional seconds up. For unlimited lifetimes use `Timeout(-1).AutoRenew(false)` or `RefreshTokenTimeout(-1)`.

```go
dt.NewBuilder().
    TimeoutDuration(2 * time.Hour).
    RenewMaxRefresh(3600).
    RefreshTokenTimeoutDuration(30 * 24 * time.Hour)
```

## Token Sources

Enabled sources are checked in this order: the header named by `TokenName`, `Authorization`, Cookie, Query, then form body. Headers accept raw tokens or a `Bearer` prefix. An empty or unparseable header is skipped, including when `TokenName` is `Authorization`. Once a token is extracted, authentication failure does not trigger fallback to another source.

DToken-Go must have at least one Token source enabled:

```go
dt.NewBuilder().
    IsReadHeader(true).
    IsReadCookie(false).
    IsReadQuery(false).
    IsReadBody(false)
```

Manager construction fails if all four sources are disabled.

## Optional Modules

Configure Nonce, OAuth2, Ticket, and ShortKey in their own packages and compose their Managers with NewService. The root builder configures authentication and basic components, with no capability switches. Services can reuse auth.Config(), auth.Storage(), and auth.Codec(), with auth as the event emitter. Inject HTTP services with WithCapabilities. See the [capability guide](../security/advanced-features.md).

## Cookie Configuration

When cookie reading is enabled, cookie attributes can be configured:

```go
auth, err := dt.NewBuilder().
    IsReadHeader(false).
    IsReadCookie(true).
    CookieDomain("example.com").
    CookiePath("/").
    CookieSecure(true).
    CookieHttpOnly(true).
    CookieSameSite(config.SameSiteNone).
    CookieMaxAge(7200).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

Cookie validation rules:

- `CookieConfig` cannot be `nil` when `IsReadCookie` is enabled.
- `CookieDomain` may be empty; otherwise it must be a valid cookie domain, without a scheme or port. A leading dot is allowed.
- `CookiePath` must not be empty, must start with `/`, and cannot contain control characters, semicolons, or non-ASCII characters. Use a percent-encoded path for Unicode characters.
- `CookieMaxAge` must be between `0` and the current platform's maximum `int` value (`2147483647` on 32-bit platforms, `9223372036854775807` on 64-bit platforms).
- `SameSiteNone` requires `CookieSecure(true)`.

Default cookie attributes are:

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `Domain` | `string` | `""` | Cookie applies to the current host |
| `Path` | `string` | `/` | Cookie path |
| `Secure` | `bool` | `false` | Cookie may be sent over HTTP |
| `HttpOnly` | `bool` | `true` | JavaScript cannot read the cookie |
| `SameSite` | `config.SameSiteMode` | `Lax` | SameSite policy |
| `MaxAge` | `int64` (seconds) | `0` | Session cookie; no explicit max age |

## Bundled logger and worker pool

`GetLoggerConfig()` and `GetRenewPoolConfig()` return mutable Builder settings. Change them before building. Passing `LoggerConfig(nil)` or `RenewPoolConfig(nil)` restores the respective defaults. Built instances keep their settings.

With `IsLog(true)`, the bundled logger defaults to Info and writes to both a file and stdout. Set the level and timestamp format with `LoggerLevel` and `LoggerTimeFormat`. Use `LoggerStdout(false)` for file output alone or `LoggerStdoutOnly(true)` for stdout alone. See [component settings](../integration/component-ecosystem.md) for rotation and retention.

| Builder methods | Defaults | Constraints |
| --- | --- | --- |
| `RenewPoolMinSize`, `RenewPoolMaxSize` | 20, 200 | Capacity starts at the minimum. Require `0 < MinSize <= MaxSize <= 2147483647` |
| `RenewPoolScaleDownRate`, `RenewPoolScaleUpRate` | 0.3, 0.8 | Scaling thresholds satisfy `0 <= Down < Up <= 1` |
| `RenewPoolCheckInterval`, `RenewPoolExpiry` | 30 seconds, 1 minute | Both the check interval and idle expiry require positive `time.Duration` values |
| `RenewPoolPreAlloc`, `RenewPoolNonBlocking` | `false`, `true` | The bundled pool requires these values for dynamic scaling and nonblocking submission |
| `RenewPoolPrintStatusInterval` | 0 | Negative values fail construction. Positive values enable periodic reports with logging enabled, including for custom pools |

Without a directly injected pool, the Builder calls the pool factory only with `AutoRenew(true)`. Activity tracking or asynchronous events alone do not create a pool. With no pool or a rejected task, activity updates and events can run on the caller's thread. Ordinary automatic renewal skips that attempt. See [background maintenance](../../design/auto-renew.md).

## Recommended Combinations

| Scenario | Suggested configuration |
| --- | --- |
| Admin system | `IsConcurrent(true)`, `IsShare(false)`, `MaxLoginCount(3~5)` |
| Reuse Token on the same terminal | `IsConcurrent(true)`, `IsShare(true)`, `ConcurrencyScope(device)` |
| Single-terminal login | `IsConcurrent(false)`, `ReplacedLoginExitMode(old_device)` |
| Keep old login and reject new login | `IsConcurrent(false)`, `ReplacedLoginExitMode(new_device)` |
| Multiple auth systems | Use one `AuthType` per system; choose shared or separate `KeyPrefix` by deployment strategy |
| Redis production deployment | Use Redis Storage and set a clear environment-specific `KeyPrefix` |

## Related Documentation

- [Multi-Auth Systems](../core/multi-auth.md)
- [Concurrent Login Policy](../core/concurrency-login.md)
- [Token Styles](../core/token-style.md)
- [Redis Storage](../integration/redis-storage.md)
