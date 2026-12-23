# Cross-language SSO protocol

[中文](CROSS_LANGUAGE_PROTOCOL_zh.md) · [Gin example](examples/sharedcookie/main.go) · [Deployment](DEPLOYMENT_MODES.md)

## Independent applications in pattern three

Applications integrate with the center over HTTPS and choose their own local session format. Use the signing, timestamp and nonce rules under “Login navigation” below. Keep signing keys server-side and use a fresh nonce for each request.

1. Register the application `client`, exact login redirect `redirect` and logout receiver `callback`. Bind a random 26–128 character ASCII alphanumeric state to a temporary browser cookie. Store the original page and PKCE verifier server-side.
2. Redirect to `GET /sso/authorize`. Sign `client`, `deployment=http`, `mode=ticket`, `redirect`, `callback`, `back=state`, `code_challenge`, `code_challenge_method=S256`, `action=sso.authorize`, `timestamp` and `nonce`. Append `sign`. The challenge is the unpadded Base64URL encoding of the SHA-256 digest of the verifier.
3. The login POST redirects directly to the application with 303. An authorized GET uses 302. Accept only `ticket` and `back` on the callback. Validate browser binding, consume state once and clear the temporary cookie.
4. From the application backend send `POST /sso/token` with an `application/x-www-form-urlencoded` body containing `client`, `mode=ticket`, `ticket`, `redirect`, `callback`, `code_verifier`, `action=sso.token`, `timestamp`, `nonce` and `sign`. Include `clientSecret` in the signed form when configured. Restart login on exchange failure.
5. Require a successful response with `code=0`. In `data`, check `clientId`, identical nonempty `loginId` and `centerId`, nonempty `centerSessionId` and an explicit `grantExpiresAt`. Reject nonempty `tokenValue`. Zero time indicates no fixed center deadline. Generate a local token, retain the original center identity and link, and cap the session and host-only HttpOnly cookie at the earliest grant or local deadline. Normal checks use only local storage.
6. Verify signed logout form POSTs containing `client`, `loginId`, `sessionId` (the original `centerSessionId`), `grantExpiresAt`, `logoutScope` (`browser` or `account`), `action=sso.logout_callback`, `timestamp`, `nonce` and `sign`. Reject replay. Idempotently revoke by client, center subject and login link, blocking late exchange results too. Return HTTP 200 with `{"code":0}` only after persistence. Account logout can send multiple notifications to one application.

To initiate logout use the proof under “Browser logout” below with the center ID as `subject`, `centerSessionId` as `link` and matching scopes in both signatures. Local logout revokes only the local token. See the [independent example](examples/independent/README.md).

## Shared cookies in pattern one

Trusted subdomains using `NewSharedCookieBackend` can implement this protocol without a Go SDK. Agree on the parent domain, cookie name and path, Redis database and namespace. Register each application's `client`, server-side signing key and exact `Origin`. Mixed deployments use a separate signed cookie and session format.

### Protected requests

1. Require exactly one cookie named `dtoken_sso` by default. The center generates a canonical lowercase UUID v4. Match the entire value against `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`. Treat missing, duplicate or malformed cookies as unauthenticated.
2. Compute `digest = hex_lower(SHA256(UTF8(token)))`. Hash all 36 characters of the UUID text, including its four hyphens. Do not decode the UUID to binary. The result has 64 lowercase hexadecimal characters.
3. Issue one Redis GET for `dtoken:sso:shared:v1:{namespace}:token:{digest}`. Replace the placeholders including braces. The namespace defaults to `default`. Match any additional prefix applied by the storage adapter.
4. A miss means unauthenticated. Read a hit as a nonempty UTF-8 login ID, preserving leading zeros and skipping JSON decoding. Deny access and report storage failures or corrupt values without redirecting. Enforce resource permissions in the application.

Use the UUID below only to check interoperability. The center generates a fresh random UUID for each login.

```text
Namespace = company
Token     = 550e8400-e29b-41d4-a716-446655440000
Key       = dtoken:sso:shared:v1:company:token:a3a9e1ed9732cab28868127be00f1ce921acaefdd5c3b23a6e9e0072bd9c1a34
Value     = 001:张三
```

The shorter of the cookie and backend lifetimes applies, defaulting to two hours. The store must hide expired keys. Resolution leaves `ExpiresAt` zero and neither reads nor extends the TTL. Each login is independent, with no account device list. Applications only need read access to session keys. Replay records can use a separate writable store. Use HTTPS, Secure, HttpOnly and a path covering the center and applications. Trust every site that receives the parent-domain cookie.

### Login navigation

Combine the configured `Origin` and original path and query as `redirect`. Send the browser to `GET /sso/authorize` at the center. Automatic navigation uses the following default parameters.

`client`, `deployment=shared-cookie`, `redirect`, `sharedCookieMiss=1`, `action=sso.authorize`, `timestamp`, `nonce`, `sign`

- Include `sharedCookieMiss=1` only for automatic redirects. A second automatic return for the same active session, application and URL within five seconds returns 409. Check cookie and storage configuration.
- Use a UTC RFC3339Nano timestamp and a fresh cryptographically random nonce of 16 to 128 characters from `[A-Za-z0-9_-]`. The default clock window is five minutes.
- Exclude `sign`, sort raw parameter names by ascending UTF-8 bytes and preserve value order for repeated names. Encode names and values separately with Go `url.QueryEscape` rules. Keep ASCII letters, digits and `-_.~`, use `+` for space and uppercase percent encoding for other bytes. Join `name=value` pairs with `&`. Set `sign` to the lowercase hex HMAC-SHA256 of that string with the application key. Keep the key server-side.
- The center validates the request and shows the custom login page when needed. The login POST authenticates and authorizes the user. On success, a 303 response sets the shared cookie and returns the browser directly to the original page. The application verifies the session with one Redis GET. No temporary cookie, Ticket or application callback is required. Keep sensitive data out of URLs.

### Browser logout

1. Accept a same-origin POST at the application, validate its origin and resolve the current login ID and digest. Set `back` to the signature of the following fields using the same algorithm. Construct them server-side. Keep the login ID, token and digest out of the URL.

   `purpose=sso.logout.link.v1`, `client`, `scope=browser`, `subject=LoginID`, `link=digest`
2. Send a 303 redirect to the center's `GET /sso/logout` with `client`, `logoutScope=browser`, `back`, `action=sso.logout.start`, `timestamp`, `nonce`, `sign`. For an optional return page include `redirect` matching the registered `LogoutRedirectURI` exactly before signing the outer request.
3. The center checks its own cookie and displays a confirmation page. After a successful same-origin confirmation POST, it deletes the mapping and clears the cookie. Applications sharing this cookie lose access on the next lookup. Other browsers stay signed in. This is the only supported scope in pattern one.
