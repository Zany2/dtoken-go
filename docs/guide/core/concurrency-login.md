# Concurrent Login Policy

Import aliases for code fragments: dt = github.com/Zany2/dtoken-go.

[中文文档](../core/concurrency-login_zh.md) | English

config names github.com/Zany2/dtoken-go/config. These settings apply when building Auth.

## Account write lock scope

Each `Manager` serializes writes by login ID. Login, terminal removal, Session data changes, permission and role updates, and background renewal share the same account lock. For example, when a role addition and a Session data update run concurrently for one account, the second writer reads the Session saved by the first. Different accounts can proceed in parallel.

Waiting writers keep a reference to the lock entry. The engine removes the entry when the last user leaves. It releases the lock before dispatching change events and submitting maintenance reserved by token-based permission or role updates. Synchronous listeners and inline tasks can then operate on the same account.

The lock applies only within one `Manager`. Instances using the same Redis server have independent locks. Atomic operations on individual keys cannot make the entire read-modify-write sequence atomic across instances.

## Overview

DToken-Go concurrent login behavior is controlled by these configuration fields:

- `IsConcurrent`
- `IsShare`
- `MaxLoginCount`
- `ConcurrencyScope`
- `OverflowLogoutMode`
- `ReplacedLoginExitMode`

Together they decide whether one account can stay online from multiple terminals, whether repeated login can reuse an existing token, how overflow is handled, and whether non-concurrent login replaces the old terminal or rejects the new one.

## IsConcurrent

`IsConcurrent(true)` allows multiple online terminals for the same account.

```go
auth, err := dt.NewBuilder().
    IsConcurrent(true).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

`IsConcurrent(false)` means the same scope cannot have concurrent logins. New login is handled according to `ReplacedLoginExitMode`.

## IsShare

`IsShare(true)` allows repeated login to reuse an existing token when concurrent login is enabled.

When a login sets `Token`, `Timeout`, `ActiveTimeout`, `Extra`, or `TerminalExtra`, it creates an independent token so those per-login options cannot be ignored by reusing an old token.

Reuse depends on the device dimension:

- When both device type and device ID are provided, reuse requires both to match
- When only one field is provided, reuse is filtered by that field, including device ID alone
- When neither field is provided, an existing account token may be reused
- `IsShare(false)` creates a new token for each login

## MaxLoginCount

`MaxLoginCount` limits how many terminals may remain online in the selected scope.

```go
auth, err := dt.NewBuilder().
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(2).
    Build()
if err != nil {
    panic(err)
}
defer auth.Close()
```

A new login needs one free slot. A shared login reuses an existing slot. For example, with a limit of two and two active terminals, adding a terminal evicts the oldest one, while reusing either terminal requires no eviction. If a login lowers the limit, the engine protects the reused token and evicts other terminals in order from oldest to newest.

The engine prunes inactive entries for the limit check only when the recorded count in the selected scope could cause overflow. The remaining count determines how many terminals to evict.

## ConcurrencyScope

`ConcurrencyScope` selects the dimension used by concurrency policies.

### Account Scope

```go
builder.ConcurrencyScope(config.ConcurrencyScopeAccount)
```

All devices under the same account are counted together. With `MaxLoginCount(2)`, web, mobile, and desktop can have only two terminals in total.

### Device Scope

```go
builder.ConcurrencyScope(config.ConcurrencyScopeDevice)
```

Each device type is counted separately. Web may have two terminals while mobile may also have two.

## OverflowLogoutMode

When `MaxLoginCount` is exceeded, old tokens are handled by `OverflowLogoutMode`:

| Mode | Behavior |
|------|----------|
| `config.LogoutModeLogout` | delete old token mapping |
| `config.LogoutModeKickout` | mark old token as kickout |
| `config.LogoutModeReplaced` | mark old token as replaced |

## ReplacedLoginExitMode

When `IsConcurrent(false)`, non-concurrent login is handled by `ReplacedLoginExitMode`:

| Mode | Behavior |
|------|----------|
| `config.ReplacedLoginExitModeOldDevice` | allow new login and mark old terminals as replaced |
| `config.ReplacedLoginExitModeNewDevice` | keep old terminals and reject the new login |

Temporarily disabling a device does not release its login slot: its original token can become usable again after the disable is lifted. The slot is released when the login ends, such as through logout or expiration. This also applies to `MaxLoginCount` accounting.

When rejecting a new login, the engine stops at the first occupied slot and leaves stale session entries untouched.

## Login and Retirement Events

Shared login events use the device type and device ID of the reused terminal, even when the login request omits those fields.

For replacement and overflow eviction, the engine emits the corresponding retirement event once storage confirms the change or deletion of the old token's primary record. If subsequent cleanup fails, the login returns an error, retains the affected terminal entry, and emits no successful login event. Changes across multiple storage keys may persist after a failure.

## Recommended Combinations

### Common Multi-Terminal Login

```go
dt.NewBuilder().
    IsConcurrent(true).
    IsShare(false).
    MaxLoginCount(5).
    ConcurrencyScope(config.ConcurrencyScopeAccount)
```

Good for common web and app scenarios.

### Token Reuse On Same Device

```go
dt.NewBuilder().
    IsConcurrent(true).
    IsShare(true).
    ConcurrencyScope(config.ConcurrencyScopeDevice)
```

Useful when repeated login from the same device should not create many tokens.

### New Login Replaces Old Login

```go
dt.NewBuilder().
    IsConcurrent(false).
    ReplacedLoginExitMode(config.ReplacedLoginExitModeOldDevice)
```

Good for admin systems that allow only one active terminal.

### Keep Old Login And Reject New Login

```go
dt.NewBuilder().
    IsConcurrent(false).
    ReplacedLoginExitMode(config.ReplacedLoginExitModeNewDevice)
```

Good for stricter security scenarios.

## Test Coverage

`TestConcurrencyPolicyFlow` in `tests/gin_core_flow` covers:

- same-device token sharing
- different device ID creating a new token
- account-scope max login overflow
- device-scope max login overflow
- logout, kickout, and replaced overflow modes
- non-concurrent login replacing old terminals
- non-concurrent login rejecting new terminals

## Related Documentation

- [Authentication](../core/authentication.md)
- [Session And Terminal Management](../core/session-terminal.md)
- [Core Flow Testing](../integration/core-flow-testing.md)
