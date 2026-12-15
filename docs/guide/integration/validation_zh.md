# 逻辑正确性与稳定性验收

[English](validation.md) | 中文文档

从仓库根目录新开 PowerShell 会话，使用 Go 1.27+。本页覆盖非 SSO 模块。先用内存核对行为，再按部署环境补充并发、存储和负载验证。

## 先检查什么

点击场景可查看测试源码。排查失败时，请同时核对方法返回值、存储结果和后台任务完成后的状态。

| 场景 | 验收依据 |
| --- | --- |
| [配置默认值](../../../config/config_defaults_test.go)与[约束](../../../config/config_test.go) | 核对命名空间规范化、有效期、续期阈值和间隔的组合。 |
| [Builder](../../../builder_contract_test.go) 与[组件选择](../../../builder_selection_test.go) | 检查配置副本、显式组件优先级以及清空工厂后恢复默认实现的行为。 |
| [登录持久化](../../../memory_login_acceptance_test.go) | 核对实际写入的主记录、详情、Session 和各自 TTL，检查永久凭据。 |
| [基础校验](../../../memory_login_check_acceptance_test.go) | 分别断言返回值、前台读取次数和延后写入。按活跃策略区分一次和两次读取。 |
| [异步续期](../../../memory_maintenance_acceptance_test.go) | 等待真实工作线程完成后比较各键 TTL，检查更长或永久的 Session 未被缩短。 |
| [活跃策略](../../../internal/engine/dynamic_activity_test.go) | 核对继承、覆盖、单独禁用、刷新轮换和活跃记录缺失时的结果。 |
| [续期失败](../../../internal/engine/maintenance_method_audit_test.go) | 检查排队超时、活跃写入或策略延期失败时不发布 `EventRenew`，且维护任务已释放。 |
| [终端过期](../../../memory_terminal_acceptance_test.go) | 同一账号混合长短有效期，区分只读过滤和后续清理。 |
| [刷新与授权](../../../memory_refresh_access_acceptance_test.go) | 轮换后检查旧凭据失效、其他设备和 Session 中的权限、角色及数据保留。 |
| [多认证体系](../../../memory_namespace_acceptance_test.go) | 相同 Token 文本在不同体系中的维护互不影响。 |
| [并发登录](../../../internal/engine/manager_concurrent_login_test.go) | 按策略核对成功次数、签发次数和最终在线终端。 |
| [HTTP 绑定](../../../httpauth/context/binding_lifecycle_test.go) | 区分无效 Manager、缺少请求适配器和未携带 Token。 |
| [角色与权限](../../../default_memory_access_test.go) | 变更后核对按账号、按 Token 查询以及 AND、OR 判断。 |
| [授权数据来源](../../../internal/engine/manager_provider_cost_test.go) | 区分 Provider 接管和回退，核对组合校验的 Session 读取次数及失败结果。 |
| [封禁与解封](../../../default_memory_disable_test.go) | 分别核对账号、服务和设备的作用范围及有效期。 |
| [下线](../../../memory_retirement_acceptance_test.go) | 按下线范围核对目标凭据和其他终端的状态。 |
| [事件](../../../event/listener_pool_test.go)与[注册表](../../../registry_lifecycle_test.go) | 检查池拒绝时的回退、排队任务的完成和替换旧实例时的关闭行为。 |
| [离线升级](../../../migration/version_test.go) | 检查目标命名空间冲突、记录拆分和详情有效期。 |

独立能力的多实例测试分别见 [Nonce](../../../nonce/memory_multi_instance_test.go)、[OAuth2](../../../oauth2/memory_multi_instance_test.go)、[Ticket](../../../ticket/memory_multi_instance_test.go) 和 [ShortKey](../../../shortkey/memory_multi_instance_test.go)。这些测试在同一进程中共享内存存储。

以自动续期为例，先记录初始 TTL，触发一次 `CheckLogin`，等任务完成后用 `GetTokenTTL` 或存储的 `TTL` 读取结果。不要用反复调用 `CheckLogin` 的方式等待续期，这会再次触发维护。检查临界值时优先比较存储返回的时长，避免整秒取整掩盖变化。池饱和、恢复和关闭等待见[真实池测试](../../../tests/gin_core_flow/auth_maintenance_load_test.go)。

## 内存回归

根目录的 `go test ./...` 只覆盖根模块。以下命令按 `go.work` 遍历模块，仅对 `codec/jsonv2` 启用实验特性。未设置 Redis 地址时，Redis 联机用例会跳过。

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

定位核心逻辑或偶发失败时，可在同一内存环境中分别执行以下命令。记录失败输出中的 `-test.shuffle` 种子，使用相同包、次数和 `-shuffle=<种子>` 复现执行顺序。乱序测试无法固定协程调度。

```powershell
go test -count=1 -v -run '^TestMemory' .
go test -count=3 -shuffle=on -timeout=5m . ./internal/engine ./event ./httpauth/... ./storage/memory ./migration
go test -count=1 -v -run '^TestAuthRealPool' ./tests/gin_core_flow
```

## 并发与部署验证

在支持竞态检测的平台上准备 C 编译器并启用 CGO。以下检查覆盖根模块和 Gin 流程。单独发布适配器时，还应对相应模块执行竞态检查。

```powershell
go test -race -count=1 -timeout=10m ./... ./tests/gin_core_flow/...
```

部署前按实际终端数量、权限来源和请求比例做持续压测。记录吞吐、错误率、P95/P99 延迟、池拒绝次数和内存变化。重点检查负载回落后任务能否排空、实例能否关闭。基准场景与计时范围见[公开 API 基准](../../../tests/gin_core_flow/README_zh.md)。跨进程并发和[离线迁移](../../design/namespace-copy_zh.md)需另行验证。

## Redis 验收边界

在单独的会话中使用专用测试库。本地示例地址仅用于说明。引擎中使用 Redis 测试适配器的用例按配置的命名空间清理，[Gin 流程](core-flow-testing_zh.md)按随机前缀清理。两个测试进程应依次运行。

```powershell
$env:DTOKEN_REDIS_URL = 'redis://127.0.0.1:6379/15'
$env:DTOKEN_MANAGER_TEST_STORAGE = 'redis'
go test -count=1 -timeout=5m -v ./internal/engine
go test -count=1 -timeout=5m -v ./tests/gin_core_flow/...
```

**仅当整个测试库均可清空时，才在该会话中运行 `go test -count=1 -v ./storage/redis/...`。** [存储契约](../../../contract/storagetest/storage_contract.go)调用 `Clear`，Redis 适配器执行 `FLUSHDB`，不受 `KeyPrefix` 限制。逐项核对 `SKIP`。公开 API 基准另需 `DTOKEN_BENCH_STORAGE=redis`。完成后关闭该会话，避免后续测试沿用 Redis 设置。

## 2026-12-15 本地验收记录

Go 1.27.0，Windows amd64，开发工作区。首次回归发现 HTTP 层直接依赖 `internal/utils`，修正后重新验收。

- 24 个非 SSO 模块的 `go vet` 和测试通过。包含测试的 47 个包中，1,283 个顶层测试和 4,490 个子测试通过，计数不含重复轮次。9 个真实 Redis 检查和 1 个内存可选 `UpdateStorage` 检查跳过。
- 引擎包语句覆盖率为 95.5%。核心包额外完成三轮乱序回归，根模块在 `GOWORK=off` 下复测通过，框架导出一致性检查通过。
- 内存基准抽测单终端、0 和 64 KiB Extra 的基础校验、活跃维护与续期。真实 Redis、竞态检测、持续负载和实际迁移尚未验收。

历史数据见 [2026-11 性能记录](../../design/performance-acceptance_zh.md)和[引擎逐方法审查](../../design/engine-method-audit-20261129_zh.md)。复验时记录提交号、未提交改动、工具链、存储类型、跳过原因和失败种子，避免把不同版本的覆盖率合并。
