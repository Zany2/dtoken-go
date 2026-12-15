# Core Flow Testing Guide

[中文文档](../integration/core-flow-testing_zh.md) | English

## Overview

`tests/gin_core_flow` is a real HTTP flow test suite for core framework behavior. It builds a Gin demo app and starts an in-process temporary HTTP server through `httptest.NewServer`.

It does not start:

```text
tests/gin_core_app/cmd/server/main.go
```

Instead it calls:

```go
gincoreapp.NewApp(cfg)
httptest.NewServer(app.Router())
```

## Relationship To The Current Architecture

| Location | Verification responsibility |
| --- | --- |
| `tests/gin_core_app` | Independent application module: builds Auth through the root Builder, explicitly composes Nonce and OAuth2 services, and exposes HTTP routes |
| `tests/gin_core_flow` | Independent flow-test module: calls the test app and checks HTTP responses and stored lifecycle results |
| Package-local `*_test.go` files | Component, engine, and framework-adapter behavior |
| Root `architecture*_test.go` files | Package dependency rules and framework facade coverage |

Run the commands below from the repository root with `go.work` enabled; the workspace requires Go 1.27+. Running `go test ./...` in the root module does not recursively test every independent submodule. This suite primarily verifies the composed application; middleware and request-adapter behavior across all eight frameworks also needs the corresponding integration tests. The coverage list describes existing scenarios, not tests executed during this documentation revision.

## Running

Open a fresh PowerShell session at the repository root and select memory storage.

```powershell
$env:DTOKEN_REDIS_URL = ''
go test -count=1 -timeout=5m -v ./tests/gin_core_flow/...
```

For a Redis run, use a separate shell and a dedicated database. The address below is a local example.

```powershell
$env:DTOKEN_REDIS_URL = 'redis://127.0.0.1:6379/15'
go test -count=1 -timeout=5m -v ./tests/gin_core_flow/...
```

`-count=1` forces a fresh run. See [correctness and stability checks](validation.md) for the engine, adapters and storage contracts. The flow suite’s prefix cleanup does not apply to the Redis storage contract tests.

## Storage

The `gin_core_flow` suite uses Redis only when `DTOKEN_REDIS_URL` is explicitly set:

```text
redis://localhost:6379/0
```

Without this environment variable, the flow tests run with in-memory storage. When Redis is explicitly configured, initialization or application setup errors fail the test instead of skipping it.

Each test app gets a random isolated key prefix, including across independent test processes:

```text
dt-gcf-<32 hexadecimal characters>:
```

On cleanup, the test only removes keys under the current prefix:

```text
dt-gcf-<this fixture's 32 hexadecimal characters>:*
```

It does not clear the whole Redis DB.

## Coverage

The suite covers:

- login, logout, token status, and token metadata
- permissions, roles, wildcards, AND/OR logic, and AccessProvider
- manual renew, auto-renew, expiration, and active timeout
- session, terminals, multi-terminal login, terminal queries, and search
- logout, kickout, and replace
- concurrent login, token sharing, max login count, account scope, and device scope
- account, service, device, and concrete-device disable and untie
- nonce generation, verification, consumption, and expiration
- OAuth2 authorization code, password, client credentials, refresh, revoke, and client management
- multi-auth isolation
- core event dispatch
- all built-in TokenStyle values

## Common Questions

### Why are there still keys in Redis?

The test only deletes keys under its own randomly generated prefix. It does not delete other prefixes, for example:

```text
dtoken:gin-core-flow:v2:oauth2:client:demo-client
```

That kind of key usually comes from manually running the example server or from older test runs.

### Why does auto-renew TTL drift?

The Manager exposes whole-second TTL values, so observations can differ around second boundaries. Renewal tests read TTL directly through the Manager to avoid triggering authentication and renewal while measuring it. They use bounded polling for actual TTL growth and, where applicable, renewal events instead of a fixed worker delay.

### When should I start gin_core_app manually?

Only start it when you want to manually call APIs through Postman, a browser, or another client:

```powershell
go run ./tests/gin_core_app/cmd/server
```

Automated flow tests do not need a separately started server.

## Related Documentation

- [Non-SSO acceptance record and commands (Chinese)](../../design/performance-acceptance_zh.md)
- [Public Auth API benchmarks](../../../tests/gin_core_flow/README.md)
- [Redis Storage](../integration/redis-storage.md)
- [Authentication](../core/authentication.md)
- [Concurrent Login Policy](../core/concurrency-login.md)
- [Session And Terminal Management](../core/session-terminal.md)
