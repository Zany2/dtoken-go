# Shared-cookie Gin demo

One process runs a center and two sites on loopback. All sites share one in-memory Auth created with `BuildInstance()` and wired through `NewSharedCookieAuthOptions`. Each browser has its own UUID. Login and logout update the engine terminal list. `AutoRenew(false)` keeps the lifetime fixed. After login the center redirects directly to the original page with its query intact. Neither site needs a temporary cookie, browser state or a login callback. This HTTP demo is for local use only. Restarting discards sessions and rotates keys.

1. Add this line to your local hosts file or provide equivalent local DNS.

   ```text
   127.0.0.1 center.example.test alpha.example.test beta.example.test
   ```

2. From the repository root in Git Bash, enter a temporary demo password and run the example.

   ```bash
   read -rs -p "Demo password " SSO_DEMO_PASSWORD
   SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/sharedcookie
   ```

3. Open [Alpha](http://alpha.example.test:9081/?tab=orders). The center listens on port 9080. Sign in as `demo` with your temporary password. Verify that the original path and query are restored.
4. Follow the link to [Beta](http://beta.example.test:9082/). It should show `demo-1001` immediately. Sign in to the same account in another browser. Log out from Beta in the first browser and confirm at the center. Both applications require login again in the first browser. The second stays signed in.

For production, use HTTPS, Secure cookies, a real identity provider and shared persistent storage. Share a parent-domain cookie only across trusted sites. Applications enforce their own resource permissions. Shared cookies do not support signing out of just one subdomain. For plain login IDs, choose the lightweight backend described in the [cross-language protocol](../../CROSS_LANGUAGE_PROTOCOL.md).

[Source](main.go) · [In-process flow test](main_test.go) · [Deployment patterns](../../DEPLOYMENT_MODES.md)
