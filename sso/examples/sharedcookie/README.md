# Shared-cookie Gin demo

One process runs a center and two sites on loopback. They share in-memory sessions and use separate browser state stores. This HTTP demo is for local use only. Restarting discards sessions and rotates keys.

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
4. Follow the link to [Beta](http://beta.example.test:9082/). It should show `demo-1001` immediately. Choose browser or account logout and confirm at the center. Both applications should require login again.

For production, use HTTPS, Secure cookies, a real identity provider and shared persistent storage. Share a parent-domain cookie only across trusted sites. Applications enforce their own resource permissions. Shared cookies do not support signing out of just one subdomain.

[Source](main.go) · [In-process flow test](main_test.go) · [Deployment patterns](../../DEPLOYMENT_MODES.md)
