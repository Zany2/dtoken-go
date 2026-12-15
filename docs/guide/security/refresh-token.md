English | [中文文档](../security/refresh-token_zh.md)

# Refresh Token Guide

Examples primarily use a root Auth instance; dt aliases the root package. Build auth with dt.NewBuilder().Build() and close it after use. Place operation fragments inside a function holding that instance and use the current request context as ctx.

## Overview

DToken-Go supports refresh tokens in two places:

- normal business login through `LoginWithRefreshToken(...)`
- OAuth2 token flow through `RefreshOAuth2AccessToken(...)`

This guide focuses on the normal business login flow.

## Login With Token Pair

```go
pair, err := auth.LoginWithRefreshTokenOptions(ctx, dt.RefreshTokenOptions{
    LoginOptions: dt.LoginOptions{LoginID: "user-1001", Device: "web", DeviceID: "browser-1"},
})
if err != nil {
	return err
}

fmt.Println(pair.ExpiresIn, pair.RefreshExpiresIn)
```

`AccessToken` is used to access protected APIs. `RefreshToken` is stored by the client and used only to request a fresh token pair.

After login callbacks complete, issuance checks the access credential under the account lock and matches the account, token, device, creation time and terminal sequence against the Session. It takes `TerminalExtra` from the stored terminal, so changes to the caller’s map during callbacks do not affect rotation. The engine rechecks the `AccessID` and revocation state before binding the refresh credential. A stale terminal or changed login causes issuance to fail. Cleanup targets only the original login.

## Login With Options

Use `LoginWithRefreshTokenOptions(...)` when a single login needs custom timeout, device, extra data, or concurrency behavior.

```go
pair, err := auth.LoginWithRefreshTokenOptions(ctx, dt.RefreshTokenOptions{
	LoginOptions: dt.LoginOptions{
		LoginID: "user-1001",
		Device:  "app",
		Extra: map[string]any{
			"tenant": "main",
		},
	},
	RefreshTimeout: 30 * 24 * time.Hour,
})
```

## Refresh Flow

Nonzero `LoginOptions.ActiveTimeout` requires `DynamicActiveTimeout(true)`. Rotation preserves the original override, including disabled `-1`, and creates an activity policy record for the new access token. If a refresh credential carries an override while dynamic configuration is disabled, `RefreshToken` returns `ErrInvalidParam` before consumption, retaining the credential. Keep configuration consistent across instances.

```go
nextPair, err := auth.RefreshToken(ctx, pair.RefreshToken)
if err != nil {
	return err
}
```

Refresh is a rotation operation:

1. validates the refresh token
2. rejects disabled accounts or devices; if the original access lifecycle has exceeded its inactivity timeout, retires it and revokes the refresh credential
3. consumes the old refresh token once and removes only its own reverse lookup
4. issues a fresh access token and refresh token, skipping duplicate concurrency eviction only when replacing the original attached terminal; otherwise applies the current account- or device-scoped login limit and non-concurrent policy
5. retires the old access token only if it still belongs to the original login lifecycle

If replacement issuance fails, the old refresh token has already been consumed, but the old access token is not proactively logged out.

The refresh token is independent from the old access token TTL. After natural access expiry, a valid refresh token can still rotate if the current disable and login policies permit it. If the original access record still exists and has exceeded its inactivity timeout, both direct refresh and authentication retire its credentials. Timeout events run after releasing the account lock.

If the access record contains a retirement marker and the reverse lookup still points to the supplied refresh credential, rotation consumes the credential, removes its lookup and returns `ErrInvalidRefreshToken` without issuing a new pair. Markers carry no lifecycle ID. Without a matching lookup, a later login’s marker does not block an independent older refresh credential. An unrecognized access record or missing or damaged details for the same lifecycle cause an error before consumption.

Rotation preserves the login-time `Extra` (token data) and `TerminalExtra` (terminal data) separately, including when the old access token and Session have expired. Terminal data is stored as an optional field in the internal refresh record; existing public types and storage keys are unchanged. Older records without this field remain usable, but rotate without terminal extension data.

New logins have a random lifecycle identity in the internal access record, also saved with the refresh record. Renewal and shared login preserve it. Reusing the same access-token text, even within one second, creates a different identity: rotating or revoking an old refresh token must not remove the new login, its metadata, or its refresh binding. Cleanup rechecks this identity under the account lock; if the access record is already absent or inactive, it skips access-side cleanup. Expired terminal entries remain subject to normal session expiration or pruning.

A fresh login that reuses expired access-token text detaches the old reverse index while preserving the old lifecycle's independently valid refresh credential. Issuing or logging out the new login cannot revoke that credential through the old index; later rotation of the old credential still follows the current login policy.

Legacy pairs must be converted with PrepareAuthUpgrade before switching to the versioned namespace. Offline conversion matches anonymous pairs by account, device, and creation time on a best-effort basis, then assigns lifecycle identities; it cannot reconstruct identities never stored by the old version. Runtime access records require a nonempty lifecycle identity and the current AuthType, and legacy Token payloads are rejected without Codec decoding. Refresh metadata still uses Codec. All writers sharing the logical authentication system must switch together. This does not introduce distributed transactions or require CAS support from custom storage.

## Revoke Flow

```go
err := auth.RevokeRefreshToken(ctx, nextPair.RefreshToken)
```

Revoking a refresh token also logs out its original access token when the lifecycle binding still matches. A later login that reuses the same token value is left untouched.

## Storage Cost and Consumption Boundaries

Refresh metadata contains its independent lifetime, device, and extension data and still uses Codec decoding. This table counts only reads, consumption, and decoding of the **old refresh-token primary key** on successful paths. Restrictions, access tokens, Session, reverse indexes, and replacement issuance have additional costs.

| Operation | Basic Storage | With AtomicStorage | Refresh record decodes (basic / atomic) |
| --- | --- | --- | --- |
| Rotate | 2 GET + 1 Delete | 2 GET + 1 GetAndDelete | 1 / 1 |
| Revoke | 2 GET + 1 Delete | 1 GET + 1 GetAndDelete | 1 / 1 |

The first read decodes the refresh record once to identify the account lock and retains a snapshot of its original bytes. Rotation and basic-storage revocation read it again under the lock and compare the entire payload. Any byte change, including a different encoding order or changes to device, lifetime, activity policy or extension data, returns `ErrInvalidRefreshToken` before consumption.

Atomic revocation skips the intermediate read. Atomic consumption compares the bytes returned by `GetAndDelete` with the initial snapshot. If they differ, the key has already been deleted. Processing stops without issuing another pair or cleaning up the associated access credential. Rotation returns `ErrInvalidRefreshToken` and revocation retains its idempotent response.

Reuse is limited to one operation: there is no cross-request authentication cache, and issuance still rechecks state after login callbacks. Basic storage relies on the account lock within one Manager and cannot guarantee strict single consumption across Managers or processes; use AtomicStorage when that guarantee is required. Subsequent updates across multiple keys remain sequential and do not form a distributed transaction.

## TTL

```go
ttl, err := auth.GetRefreshTokenTTL(ctx, nextPair.RefreshToken)
```

`GetRefreshTokenTTL` reads only the refresh credential key’s lifetime. `-2` means absent, `-1` means persistent, and nonnegative values give whole seconds remaining (`0` is possible below one second). A remaining TTL does not guarantee successful rotation.

The default refresh-token TTL is `30` days. Configure it globally:

```go
auth, err := dt.NewBuilder().
	RefreshTokenTimeout(30 * 24 * 60 * 60).
	Build()
```

Or use duration:

```go
auth, err := dt.NewBuilder().
	RefreshTokenTimeoutDuration(30 * 24 * time.Hour).
	Build()
```

## Global And Framework Access

Build registers automatically. Select the namespace through the root; auth below is the built instance:

```go
selected := dt.AuthType(auth.Config().AuthType)
pair, err := selected.LoginWithRefreshTokenOptions(ctx, dt.RefreshTokenOptions{LoginOptions: dt.LoginOptions{LoginID: "user-1001"}})
if err != nil {
	return err
}

nextPair, err := selected.RefreshToken(ctx, pair.RefreshToken)
if err != nil {
	return err
}

ttl, err := selected.GetRefreshTokenTTL(ctx, nextPair.RefreshToken)
if err != nil {
	return err
}
fmt.Println(ttl)

if err := selected.RevokeRefreshToken(ctx, nextPair.RefreshToken); err != nil {
	return err
}
```

In GoFrame, first bind Auth through WithAuth(auth), then use the request helpers from gfdt (integrations/gf). They use the request instance:

```go
func (c *AuthController) Login(r *ghttp.Request) {
	pair, err := gfdt.LoginWithRefreshTokenByCtx(r.Context(), "user-1001", "web", "browser-1")
	if err != nil {
		r.Response.WriteJsonExit(g.Map{"code": 401, "message": err.Error()})
	}
	r.Response.WriteJsonExit(pair)
}

func (c *AuthController) Refresh(r *ghttp.Request) {
	pair, err := gfdt.RefreshTokenByCtx(r.Context(), r.Get("refreshToken").String())
	if err != nil {
		r.Response.WriteJsonExit(g.Map{"code": 401, "message": err.Error()})
	}
	r.Response.WriteJsonExit(pair)
}
```

## OAuth2 Refresh Token

OAuth2 refresh uses an independent service created with oauth2.NewService(server, auth). See the OAuth2 guide for initialization; this is a capability service method:

```go
newToken, err := service.RefreshOAuth2AccessToken(
	ctx,
	"web-app",
	oldToken.RefreshToken,
	"secret",
)
```

See [OAuth2 Guide](../security/oauth2.md) for OAuth2-specific behavior.

## Related Documentation

- [OAuth2 Guide](../security/oauth2.md)
- [Authentication Guide](../core/authentication.md)
- [Advanced Features](../security/advanced-features.md)
