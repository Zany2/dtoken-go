# Correctness and stability checks

English | [中文文档](validation_zh.md)

Start a fresh PowerShell session at the repository root with Go 1.27 or later. This guide covers non-SSO modules. Check behavior with memory storage first, then verify concurrency, storage and load in the intended deployment environment.

## What to verify

Each scenario links to its tests. Compare the API result, the stored records and the state after background work finishes.

| Scenario | Evidence |
| --- | --- |
| [Configuration defaults](../../../config/config_defaults_test.go) and [constraints](../../../config/config_test.go) | Check namespace normalization and combinations of lifetime, renewal threshold and interval. |
| [Builder](../../../builder_contract_test.go) and [component selection](../../../builder_selection_test.go) | Verify configuration copies, precedence of explicit components and restoration of defaults when factories are cleared. |
| [Login persistence](../../../memory_login_acceptance_test.go) | Inspect the primary record, details, Session and their TTLs, including persistent credentials. |
| [Login checks](../../../memory_login_check_acceptance_test.go) | Assert the result, one or two foreground reads depending on activity policy, and deferred writes separately. |
| [Renewal](../../../memory_maintenance_acceptance_test.go) | Wait for a real worker, compare record TTLs and verify that longer or permanent Sessions retain their lifetime. |
| [Inactivity policy](../../../internal/engine/dynamic_activity_test.go) | Check inheritance, overrides, per-token opt-out, refresh rotation and missing activity records. |
| [Renewal failures](../../../internal/engine/maintenance_method_audit_test.go) | Verify that queue delays beyond the inactivity window, failed activity writes and policy expiry errors suppress `EventRenew` and release pending work. |
| [Terminal expiry](../../../memory_terminal_acceptance_test.go) | Use short and long lifetimes on one account. Distinguish filtering on read from later pruning. |
| [Refresh and access](../../../memory_refresh_access_acceptance_test.go) | Check invalidation of old credentials and preservation of other devices, roles, permissions and Session data. |
| [Namespaces](../../../memory_namespace_acceptance_test.go) | Verify independent maintenance of identical token strings in different namespaces. |
| [Concurrent login](../../../internal/engine/manager_concurrent_login_test.go) | Compare successful calls, issuance count and final online terminals with the configured policy. |
| [HTTP bindings](../../../httpauth/context/binding_lifecycle_test.go) | Distinguish an unavailable Manager, a missing request adapter and absent credentials. |
| [Roles and permissions](../../../default_memory_access_test.go) | Check account and token queries and AND/OR decisions after mutations. |
| [Access data sources](../../../internal/engine/manager_provider_cost_test.go) | Compare provider results and fallback, including Session read counts and errors in combined checks. |
| [Restrictions](../../../default_memory_disable_test.go) | Check account, service and device scope and expiration independently. |
| [Logout and retirement](../../../memory_retirement_acceptance_test.go) | Verify affected credentials and other terminals for each scope. |
| [Events](../../../event/listener_pool_test.go) and [registry](../../../registry_lifecycle_test.go) | Verify rejection fallback, queued task completion and closure of replaced instances. |
| [Offline upgrades](../../../migration/version_test.go) | Check destination conflicts, record splitting and detail expiration. |

The multi-instance suites for [Nonce](../../../nonce/memory_multi_instance_test.go), [OAuth2](../../../oauth2/memory_multi_instance_test.go), [Ticket](../../../ticket/memory_multi_instance_test.go) and [ShortKey](../../../shortkey/memory_multi_instance_test.go) use shared memory storage in a single process.

For automatic renewal, record the initial TTL and call `CheckLogin` once. Wait for the worker, then read `GetTokenTTL` or the storage adapter’s `TTL`. Repeated calls to `CheckLogin` can schedule more maintenance. Near a boundary, compare storage durations to avoid rounding to whole seconds. See the [worker pool tests](../../../tests/gin_core_flow/auth_maintenance_load_test.go) for saturation, recovery and shutdown.

## Memory regression

Running `go test ./...` at the repository root covers only the root module. The following commands iterate over `go.work` and enable the experiment only for `codec/jsonv2`. Live Redis checks skip when the Redis URL is unset.

```powershell
$env:GOWORK = (Resolve-Path ./go.work).Path
$env:DTOKEN_REDIS_URL = ''
$env:DTOKEN_MANAGER_TEST_STORAGE = ''
$env:DTOKEN_BENCH_STORAGE = 'memory'
$workspace = go work edit -json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or !$workspace.Use) { throw 'Cannot read go.work' }

$previousExperiment = $env:GOEXPERIMENT
try {
    foreach ($entry in $workspace.Use) {
        $dir = $entry.DiskPath.Replace('\', '/') -replace '^\./', ''
        if ($dir -match '^(sso(/|$)|examples/sso_)') { continue }
        $env:GOEXPERIMENT = if ($dir -eq 'codec/jsonv2') { 'jsonv2' } else { '' }
        $target = if ($dir -eq '.') { './...' } else { "./$dir/..." }
        Write-Output $target
        go vet $target
        if ($LASTEXITCODE -ne 0) { throw "vet failed for $dir" }
        go test -count=1 -timeout=5m -cover $target
        if ($LASTEXITCODE -ne 0) { throw "tests failed for $dir" }
    }
} finally {
    $env:GOEXPERIMENT = $previousExperiment
}
```

Run these checks individually in the same memory environment to isolate core behavior or intermittent failures. Record the seed printed as `-test.shuffle` and rerun the same packages and count with `-shuffle=<seed>` to reproduce test order. This does not fix goroutine scheduling.

```powershell
go test -count=1 -v -run '^TestMemory' .
go test -count=3 -shuffle=on -timeout=5m . ./internal/engine ./event ./httpauth/... ./storage/memory ./migration
go test -count=1 -v -run '^TestAuthRealPool' ./tests/gin_core_flow
```

## Concurrency and deployment

For race detection, use a supported platform with CGO enabled and a C compiler. This command covers the root module and Gin flows. Include the corresponding adapter module when validating a separate integration release.

```powershell
go test -race -count=1 -timeout=10m ./... ./tests/gin_core_flow/...
```

Before deployment, run sustained load with representative terminal counts, permission sources and request mixes. Record throughput, error rate, P95/P99 latency, rejected pool submissions and memory use. Check whether tasks drain and instances close after load subsides. See [public API benchmarks](../../../tests/gin_core_flow/README.md) for the measured operations. Verify cross-process concurrency and [offline migration](../../design/namespace-copy.md) separately.

## Redis test scope

Use a dedicated test database in a separate shell. The local address is an example. Engine tests using the Redis test adapter clean up the configured namespace. [Gin flows](core-flow-testing.md) clean up a random prefix. Run the two suites sequentially.

```powershell
$env:DTOKEN_REDIS_URL = 'redis://127.0.0.1:6379/15'
$env:DTOKEN_MANAGER_TEST_STORAGE = 'redis'
go test -count=1 -timeout=5m -v ./internal/engine
go test -count=1 -timeout=5m -v ./tests/gin_core_flow/...
```

**Run `go test -count=1 -v ./storage/redis/...` in that shell only if the entire database can be erased.** The [storage contract](../../../contract/storagetest/storage_contract.go) calls `Clear`. The Redis adapter runs `FLUSHDB` regardless of `KeyPrefix`. Review each `SKIP`. Public API benchmarks also require `DTOKEN_BENCH_STORAGE=redis`. Close the shell afterward to keep subsequent tests from inheriting the Redis settings.

## Local results on 2026-12-15

Go 1.27.0 on Windows amd64, development working tree. The first run found a direct HTTP dependency on `internal/utils`. The results below follow the fix.

- All 24 non-SSO modules passed `go vet` and tests. Across 47 packages with tests, 1,283 top-level tests and 4,490 subtests passed, excluding repeated runs. Nine live Redis checks and one optional memory `UpdateStorage` check skipped.
- The engine package reached 95.5% statement coverage. Core packages passed three additional shuffled runs. The root module passed with `GOWORK=off`, and framework export consistency checks passed.
- Memory benchmarks sampled basic login checks, activity maintenance and renewal with one terminal and 0 or 64 KiB of Extra data. Live Redis, race detection, sustained load and deployment migration remain unverified.

See the [November 2026 performance record](../../design/performance-acceptance_zh.md) and [engine method review](../../design/engine-method-audit-20261129_zh.md) for historical data in Chinese. For future runs, record the revision, uncommitted changes, toolchain, backend, skip reasons and failure seeds. Keep coverage results for different revisions separate.
