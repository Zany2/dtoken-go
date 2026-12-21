# Three-site Gin demo for shared storage

Three mutually trusted sites store the same UUID in their own host-only cookies. The center uses `NewSharedStoreAuthOptions` with a dedicated Auth. Applications reuse `opts.Sessions`. With automatic renewal and inactivity checks disabled, identity checks read the application login ID with one GET. Browser logout revokes the shared engine terminal. Authentication and protocol stores are shared. Tickets are redeemed locally with PKCE, signing and replay protection. One process runs three loopback-only Gin sites with in-memory data that resets on restart.

Add this line to the local hosts file.

```text
127.0.0.1 login.center.test app.alpha.test app.beta.test
```

From the repository root in Git Bash, set a temporary password and start the demo.

```bash
read -rs -p "Demo password " SSO_DEMO_PASSWORD
SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/sharedstore
```

1. Open [Alpha](http://app.alpha.test:9181/?tab=orders), sign in as `demo` with your temporary password and check that the login POST redirects directly to the Alpha callback and restores the original query.
2. Visit [Beta](http://app.beta.test:9182/). It redirects through the center once without another password prompt. Both host cookies should have the same value as the center cookie.
3. Clear the Alpha host cookie. Beta stays active. Returning to Alpha reuses the same center login.
4. Choose browser logout and confirm at the center. Both applications should require a new login. Other browsers on the same account stay signed in.

For production use HTTPS, Secure cookies, a real identity provider, stable application-specific keys and shared persistent storage.

[Source](main.go) · [Flow test](main_test.go) · [Deployment](../../DEPLOYMENT_MODES.md)
