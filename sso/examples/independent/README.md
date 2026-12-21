# Three-site Gin demo for independent storage

Each site issues an independent UUID v4 in a host-only HttpOnly cookie. The center uses `NewIndependentAuthOptions`. Each application supplies its own Auth through `NewIndependentAuthBackend`. All three engines disable automatic renewal. Applications verify the local grant and engine login. Signed notifications target terminals by application and center login. Keep separate signing keys for temporary state and protocol requests. Only the center stores Tickets. Each application maintains independent sessions and receives signed logout notifications. Tickets are redeemed over HTTP with PKCE, signing and replay protection. One process runs three loopback-only Gin sites with in-memory data that resets on restart.

After login, follow the profile link. Each application's `/profile` shows its own local account alongside center account `demo-1001` and display name `Demo`. Only this page [requests a profile from the center](../../MESSAGES.md).

Add this line to the local hosts file.

```text
127.0.0.1 login.center.test app.alpha.test app.beta.test
```

From the repository root in Git Bash, set a temporary password and start the demo.

```bash
read -rs -p "Demo password " SSO_DEMO_PASSWORD
SSO_DEMO_PASSWORD="$SSO_DEMO_PASSWORD" go run ./sso/examples/independent
```

1. Open [Alpha](http://app.alpha.test:9281/?tab=orders) and sign in as `demo` with your temporary password. The 303 from `POST /login` goes straight to Alpha's `/sso/callback` with only `ticket` and `back`. Check that the original query is restored.
2. Visit [Beta](http://app.beta.test:9282/). It redirects through the center once without another password prompt. The sites map the same center account to `alpha-1001` and `beta-1001` and receive separate host-only cookies.
3. Sign out locally at Alpha. Beta stays active. Returning to Alpha reuses the center login and creates another terminal.
4. Sign in with the same account in a separate browser profile. In the first profile choose browser logout. The center shows a confirmation page and both applications remain active until confirmation. Only the first profile should need a new login afterwards.
5. Sign in again and confirm account logout. Both profiles should now require a new login.

For production use HTTPS, Secure cookies, a real identity provider, stable application-specific keys and independent persistent stores shared among replicas of each site.

[Source](main.go) · [Flow test](main_test.go) · [Deployment](../../DEPLOYMENT_MODES.md)
