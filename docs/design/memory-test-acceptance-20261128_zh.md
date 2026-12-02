# 非 SSO 内存测试验收记录

> 归档说明（2026-12-02）：本文保留历史验收结果、测试依据和执行边界；下文提到的 `.gotestcache-memory-audit-20261128/` 本地日志与 `.gocache/` 已清理，不随仓库分发。日志路径仅记录当时的产物位置，复查原始运行结果需重新执行测试。后续 engine 逐方法核对见[审计报告](engine-method-audit-20261129_zh.md)。

## 范围与验收方式

按批次建立全部非 SSO 模块的现有测试基线，并补齐核心流程的代表性组合。第一批为“构建 → 登录落库 → 多认证体系隔离”，第二批为“登录校验 → 真实协程池续期 → 多端过期清理”，第三批为“下线 → 刷新轮换 → 权限与封禁生命周期”，第四批为“独立凭据服务 → 多实例消费 → 重放与撤销”，第五批为“多 Codec 认证生命周期 → 异常输入与解析 Fuzz”，第六批为“HTTP 绑定一致性 → 非 SSO 全模块回归”。沿用现有 Go 测试体系，不新增测试框架；六批测试补强均未修改业务实现。

**状态：2026-11-29 已完成本次约定的非 SSO Memory 测试补强及全模块收尾回归。** 不表示所有输入组合都被穷尽验证，也不包含 Redis 联机、race 或 SSO 验收。

验收同时检查返回值、实际存储内容、TTL、终端关联及操作对其他认证体系的影响。新增用例使用真实 `storage/memory`；异步执行时使用可控队列，明确区分任务执行前后的状态。已有真实协程池测试随应用测试模块执行。

现有测试包含真实 Memory 和测试替身；设置 `DTOKEN_MANAGER_TEST_STORAGE=memory` 会避免引擎测试选用 Redis，但不会把引擎原有 map 测试替身全部替换成 Memory。不能将本次基线表述为“所有方法均已通过真实 Memory 验收”。

## 第一批执行结果

- 环境：Windows，Go 1.27.0，2026-11-28。
- 根模块与 `go.work` 中其余 23 个非 SSO 模块均完成基线测试，各模块命令退出码为 0。
- 基线中 47 个有测试的包通过，1,153 个顶层 `Test` 用例通过；该数量不含子测试，不是覆盖率指标。
- 新增 3 个顶层测试，共 17 个场景：9 个配置落库场景、7 个登录策略场景、1 个多体系维护流程。
- 新增场景通过后，再次执行根模块全部测试，结果通过。
- 对新增 Go 文件执行了 `gofmt`。
- 未运行 SSO、race、基准测试、独立 `go vet`、迁移命令或 Redis 联机测试；未下载依赖。

基线命令在各模块目录内分别执行：

```powershell
$env:DTOKEN_MANAGER_TEST_STORAGE = 'memory'
Remove-Item Env:DTOKEN_REDIS_URL -ErrorAction SilentlyContinue
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
go test -json -count=1 -timeout=5m ./...
```

仅 `codec/jsonv2` 模块额外设置 `GOEXPERIMENT=jsonv2`，其他模块不启用该实验。实际运行将缓存与 JSON 测试日志写入仓库忽略目录 `.gocache/` 和 `.gotestcache-memory-audit-20261128/`，后者包含逐模块结果和 `root-final.jsonl`，不提交这些运行产物。

### 跳过项

- Memory 存储契约的 `optional_update_retaining_TTL` 子测试：当前 Memory 未实现可选 `UpdateStorage` 接口；引擎普通存储回退路径仍有既有测试。
- Redis 模块的 9 个测试/子测试因未设置 `DTOKEN_REDIS_URL` 跳过；该模块退出码为 0 只代表无需联机的测试通过。
- 仅声明契约、没有独立测试文件的包不计入通过包数量；它们的使用方及共享契约测试随相关包执行。

## 第一批新增验收

### 构建配置与实际落库

文件：[`memory_login_acceptance_test.go`](../../memory_login_acceptance_test.go)

`TestMemoryBuilderLoginPersistence` 覆盖：

1. 有限有效期与单次登录覆盖。
2. 永久有效，以及永久全局配置下的有限单次登录。
3. 全局活跃检查。
4. 动态活跃策略继承启用/禁用配置，单次启用、单次禁用。

每个场景检查主记录、详情、Extra、Session，以及按需存在的活跃记录；直接读取真实 Memory 验证各键的 TTL。独立 JSON 解码检查持久化 Session、终端及 Extra，公开 API 检查返回的身份与策略。构建后修改 Builder 不改变已构建实例行为。主记录经存储适配器立即过期后，即使详情仍存在也不能通过登录校验。

立即过期用于确定性验证失效路径；真实时间流逝的自然过期由既有 Memory 契约及生命周期测试覆盖。

`TestMemoryBuilderLoginPolicies` 覆盖共享登录、独立登录、顶替旧登录、拒绝新登录、超限注销，以及单次覆盖共享与并发配置。检查新旧 Token 状态、实际 Session 终端成员和 TTL；拒绝新登录时核对原命名空间的值与有效期没有被改写。

### 同值 Token 的多认证体系维护

文件：[`memory_namespace_acceptance_test.go`](../../memory_namespace_acceptance_test.go)

`TestMemorySameTokenNamespaceMaintenance` 通过注册式 Builder、根包默认函数及 `AuthType("admin")` 执行：

1. 两个体系共享真实 Memory，使用相同账号、Token、设备及设备 ID，分别设置 5 分钟和 10 分钟有效期。
2. 默认体系开启活跃检查，管理员体系允许单次禁用活跃检查。
3. 两个体系都排入维护任务，只执行默认体系任务，确认管理员全部键值及 TTL 未被改写。
4. 检查默认体系主记录、详情、Extra、活跃记录均续期，较长 Session 未缩短，节流标记和续期事件正确。
5. 默认体系再次排队后注销并关闭，检查旧任务不重建已注销数据、不额外报告成功，也不取消管理员任务。
6. 执行管理员任务，检查关联键续期、永久 Session 保持永久、禁用活跃策略的值保持不变，以及注册表仍能路由至管理员体系。

共享存储显式保持调用方所有权，各体系分别持有自己的测试任务池。该测试验证进程内的多体系组合，不表示 Redis 跨进程行为已验收。

## 第二批：校验、真实异步续期与终端清理

新增 3 个顶层测试、23 个场景，全部通过。根模块完整回归和 `tests/gin_core_flow` 完整回归均通过；本批没有再次执行其他未受影响的独立模块。仍不连接 Redis，不执行 SSO、race 或性能基准。

### 登录校验的返回值、读取成本与写入边界

[`memory_login_check_acceptance_test.go`](../../memory_login_check_acceptance_test.go) 中的 `TestMemoryLoginCheckAdmission` 包含 13 个场景：有效、禁用活跃检查、空 Token、主键过期、踢出标记、顶替标记、损坏主记录、缺失/损坏活跃记录、不活跃超时、缺失详情、损坏 Session、损坏 Extra。

- 直接调用公开 `CheckLogin` 和 `IsLogin`，检查精确错误与布尔结果一致。
- 用真实 Memory 外层观察器检查前台只读取主键及按需读取活跃键，不读取详情、Session、Extra。
- 用可控队列确认校验返回前键值和 TTL 未被改写，重复校验合并维护任务。
- 不活跃超时先返回错误，任务执行后清理关联记录，仅保留失效原因标记。
- 缺失详情、损坏 Session/Extra 不影响轻量准入，是当前登录校验契约；不代表完整详情或会话操作也能接受这些数据。

### 真实工作线程的关联 TTL 验收

[`memory_maintenance_acceptance_test.go`](../../memory_maintenance_acceptance_test.go) 中的 `TestMemoryRealPoolMaintenance` 使用真实 ants 单工作线程和真实 Memory，覆盖 8 个场景：短 Session、长 Session、永久 Session、单次禁用活跃、未达到续期阈值、续期间隔阻止、详情缺失、任务排队后主键过期。

工作线程由通道暂缓。校验返回后先验证没有提前写入，再放行线程并等待任务返回。成功续期检查主键、详情、Extra、活跃键、Session 和节流标记的有效期，核对原始内容以及续期事件次数。较长和永久 Session 不缩短；禁用活跃策略的值保持不变。

未达到阈值、间隔阻止或详情缺失时，接受的活跃时间仍更新，但不会扩展原有效期或报告续期成功。主键在排队期间过期时，任务不会重建凭据或改写剩余记录。该批没有新增存储故障补偿逻辑。

### 多端过期、只读查询与作用域整理

[`memory_terminal_acceptance_test.go`](../../memory_terminal_acceptance_test.go) 中的 `TestMemoryMixedTerminalExpiry` 分别覆盖账号和设备作用域。一个账号包含已过期手机、不活跃手机、已过期电脑、有效电脑，账号 Session 由长有效期终端保留。

检查只读列表和在线计数正确过滤失效终端，但不改写原 Session、不提交维护任务。新手机登录触发并发名额整理后，账号作用域移除所有匹配失效条目，设备作用域只整理手机条目；两者均保留有效电脑、账号 Data、历史序号及较长 Session TTL。不活跃手机的详情、Extra 与活跃等元数据被清除，错误原因保留。

测试通过 `Expire(..., 0)` 确定性模拟凭据到期，不用长时间休眠模拟不同终端的有效期。

### 测试稳定性与回归记录

将 `internal/engine/manager_flow_extra_test.go` 中自动续期阈值/间隔测试的标记轮询及固定 `Sleep(50ms)` 改为等待该 Manager 的已接收任务完成，再检查标记和 TTL，避免上一任务未完成就修改下一阶段的测试数据。

日志保存在 `.gotestcache-memory-audit-20261128/root-stage2.jsonl` 和 `gin-core-flow-stage2.jsonl`。Memory 可选 `UpdateStorage` 契约子测试继续按能力声明跳过；跳过项不是失败，也不计为该能力已验证。

## 第三批：下线、刷新与权限生命周期（2026-11-29）

新增 3 个顶层测试、19 个场景，全部通过。根模块完整回归与 `tests/gin_core_flow` 完整回归通过；补强最后的数据断言后，三个新增测试再次通过。累计三批新增 9 个顶层测试、59 个场景，这些数量不代表方法覆盖率。

### 各范围下线与旧任务隔离

[`memory_retirement_acceptance_test.go`](../../memory_retirement_acceptance_test.go) 的 `TestMemoryScopedRetirement` 覆盖注销、踢出、顶替 × 单 Token、具体终端、设备类型、整个账号，共 12 个场景。

- 每个终端签发 Access/Refresh 凭据，记录主键、详情、Extra、活跃、续期间隔、刷新凭据和反向索引。
- 下线前排入满足续期条件的维护任务，下线后执行旧任务，核对其不能重建记录、改写状态或报告续期成功。
- 注销移除凭据；踢出与顶替仅保留对应原因标记及原剩余有效期。目标刷新凭据与索引被撤销，重放失败。
- 未命中终端的全部凭据值与 TTL 不变；其他账号 Session 不被改写。局部下线保留账号 Data、权限与剩余终端，整个账号下线删除 Session。

### 刷新轮换连接权限变更

[`memory_refresh_access_acceptance_test.go`](../../memory_refresh_access_acceptance_test.go) 的 `TestMemoryRefreshAccessLifecycle` 覆盖访问凭据仍有效/已过期 × 单次禁用/启用活跃检查，共 4 个场景。

轮换前保留一台电脑终端，同时将旧手机的维护任务排队。轮换后检查旧凭据全部清理，新凭据的 2 分钟 Access TTL、15 分钟 Refresh TTL、动态活跃策略、Token Extra、Terminal Extra 正确，较长 Session 及电脑记录不受影响。旧维护任务无副作用，旧刷新凭据不可重放，旧 Access Token 不能修改权限。

在新手机上移除权限、在电脑上移除角色，两端访问检查立即反映变更，并直接解码持久化 Session 核对变更确实保存。撤销新刷新凭据时，关联 Access 数据同时清理，电脑仍能使用保留权限。

### 封禁、解封与刷新

同文件中的 `TestMemoryRestrictionRefreshLifecycle` 覆盖账号、设备类型、具体设备 3 个场景，组合公开登录/刷新 API 与共享 HTTP 权限、角色和封禁检查。

设备限制阻止新登录、刷新及显式访问检查，但不改变纯登录校验的约定；拒绝请求不消费刷新凭据、不改写原记录。解封后可成功轮换并保留原权限、角色和正确终端。账号封禁会使原凭据失效并撤销刷新凭据、删除 Session；解封不能恢复旧登录，新登录不会继承已删除 Session 的权限和角色。

本批使用真实 Memory 与可控队列，不涉及 Redis、SSO、race、性能基准或新增事务保证。运行日志为 `.gotestcache-memory-audit-20261128/root-stage3.jsonl` 与 `gin-core-flow-stage3.jsonl`，沿用原忽略目录保存。

## 第四批：独立凭据服务多实例消费（2026-11-29）

新增 4 个顶层测试、12 个场景，使用两个独立服务实例共享同一个真实 Memory，配合内置 JSON Codec。新增测试与根模块完整回归通过；补强最终记录字段及 TTL 断言后，四个新增测试再次通过。累计四批新增 13 个顶层测试、71 个场景，数量不代表方法覆盖率。本批未修改业务实现，也未重复运行未受影响的独立模块。

| 模块 | 新增场景 | 存储及行为断言 |
| --- | --- | --- |
| [Nonce](../../nonce/memory_multi_instance_test.go) | 消费、过期，共 2 个 | 不同命名空间不能消费；有效 Nonce 在 32 个并发请求中仅成功一次，过期时全部失败；最终键不存在，TTL 为不存在哨兵值，重放失败 |
| [Ticket](../../ticket/memory_multi_instance_test.go) | 消费、撤销、过期，共 3 个 | 不匹配请求不修改记录；跨实例并发消费仅成功一次；最终状态、账号、目标应用、Extra、截止时间和剩余 TTL 正确 |
| [ShortKey](../../shortkey/memory_multi_instance_test.go) | 消费、撤销、过期，共 3 个 | 未确认不能消费；另一实例确认后可消费，重复确认被拒绝；并发消费仅成功一次；账号、设备、Extra、状态和原截止时间保留 |
| [OAuth2](../../oauth2/memory_multi_instance_test.go) | 授权码兑换、刷新轮换、授权码过期、刷新凭据过期，共 4 个 | 错误客户端凭据不消费授权；32 个并发兑换/刷新请求仅成功一次；存储只剩一对有效凭据，没有失败请求遗留的预生成凭据；轮换删除旧凭据，撤销删除整对凭据 |

OAuth2 同时核对实际落库的身份、授权范围、Access/Refresh TTL、授权码已使用标记及原截止时间。两个实例均拒绝重放并接受成功签发的访问凭据；刷新凭据单独过期不应使仍有效的访问凭据失效。过期场景通过 `Expire(key, 0)` 确定性模拟，不依赖长时间休眠。

### 保证范围

- 这些并发结果依赖真实 Memory 的原子 `GetAndDelete` 能力，不表示所有普通 Storage 实现都保证跨实例一次性消费，也不表示 Redis 跨进程行为已经验收。
- ShortKey 的确认操作目前使用实例内锁。本批验证跨实例顺序确认和原子消费，不声称多实例同时确认具备互斥保证；没有为此新增分布式锁或事务。
- 授权码、Ticket、ShortKey 的消费包含短暂取走记录再写入终态的阶段，并发失败请求允许收到“无效”或“已消费/已使用”；全部请求结束后的重放必须得到保留的终态错误。
- 不涉及 SSO、Redis 联机、race 或性能基准。根模块日志为 `.gotestcache-memory-audit-20261128/root-stage4.jsonl`，Memory 可选 `UpdateStorage` 契约子测试仍按能力声明跳过。

## 第五批：Codec 兼容与解析边界（2026-11-29）

新增 3 个顶层 Test、4 个 Codec 场景及 4 个 Fuzz 目标。根模块、MsgPack、JSONv2 完整回归通过；JSONv2 单独启用 `GOEXPERIMENT=jsonv2`。累计五批新增 16 个顶层 Test、75 个场景及 4 个 Fuzz 目标，不将随机输入次数计为独立业务场景或方法覆盖率。

### 四种 Codec 的真实 Memory 生命周期

- [JSON、Base64](../../memory_codec_acceptance_test.go)
- [MsgPack](../../codec/msgpack/memory_lifecycle_test.go)
- [JSONv2](../../codec/jsonv2/memory_lifecycle_test.go)

四种 Codec 使用各自独立的 Memory 和未注册 Auth，执行构建、携带 Token/Terminal Extra 登录、写 Session 数据、刷新轮换、重放拒绝、撤销刷新凭据的完整流程。直接读取落库的 Extra 字节，通过所选 Codec 解码并检查中文、换行和布尔数据；轮换后检查两类 Extra、Session 数据，以及 Access/Refresh 的 2 分钟/5 分钟 TTL。旧凭据不可继续使用，最终撤销清理凭据及扩展记录。

在轮换前分别注入损坏和缺失的 Extra，确认 `CheckLogin` 继续遵守轻量准入约定，而 `GetTokenInfo` 分别返回 `ErrSerializeFailed`、`ErrKeyNotFound`。恢复原数据后流程能够继续。这验证的是不同 Codec 下相同业务语义，不表示可以直接用一种 Codec 读取另一种 Codec 已写入的记录。

### 解析与离线转换 Fuzz

[credential_parsing_fuzz_test.go](../../internal/engine/credential_parsing_fuzz_test.go) 的目标及本次运行结果：

| 目标 | 检查性质 | 输入执行次数 |
| --- | --- | ---: |
| FuzzTokenMapping | 字符串/字节结果与错误一致；失败不返回身份；成功保留完整身份及撤销状态 | 210,961 |
| FuzzTokenRecord | 截断、异常长度与数字不会绕过元数据约束；成功解析的记录可无损重新编码解析 | 237,917 |
| FuzzActiveValue | 字符串/字节结果一致；时间戳和覆盖值边界正确；成功解析的值可往返转换 | 132,631 |
| FuzzTokenSnapshotInput | 原始快照字节不被修改；错误不返回部分计划；成功转换保持身份归属和有效 TTL 来源 | 164,920 |

每个目标设置 `-fuzztime=10s -parallel=2`，全部通过，累计 746,429 次输入执行。Fuzz 不替代长期运行、race 或所有组合的证明。快照用例只调用无存储访问的转换函数，不执行实际迁移，不连接外部服务。

本批没有修改业务实现或新增依赖。运行日志为 `.gotestcache-memory-audit-20261128/root-msgpack-stage5.jsonl`、`jsonv2-stage5.jsonl` 和四个 `stage5-Fuzz*.log`。根模块的 Memory 可选 `UpdateStorage` 契约子测试仍按能力声明跳过；未运行 SSO、Redis 联机、race、性能基准、独立 go vet 或实际迁移。

## 第六批：HTTP 绑定一致性与收尾回归（2026-11-29）

八种框架各新增 `TestMemoryCapabilityRebinding`，每个测试包含保留同 Manager 能力、切换 Manager 清除能力、切换后显式替换能力、显式清空能力 4 个场景，共 8 个顶层 Test、32 个场景。

测试文件为各 `integrations/{beego,chi,echo,fiber,gf,gin,hertz,kratos}/binding_lifecycle_test.go`；共用 [internal/httpbindingtest/binding.go](../../internal/httpbindingtest/binding.go) 的断言，避免八份相同逻辑分化。该内部包只由框架测试引用，不参与业务运行时调用。

- 使用框架原生请求对象，调用中间件实际使用的上下文绑定函数。Chi 额外替换请求适配器，Kratos 保留派生上下文。完整中间件链路仍由各框架既有测试覆盖。
- 两个未注册 Auth 共享真实 Memory，在不同认证体系下使用相同 Token、不同账号，确认切换前后读取到各自身份。
- 用真实 Nonce 服务验证能力保留、清除、替换，核对生成凭据归属、正 TTL、消费后不可再用，以及不同命名空间之间不可互认。
- 切换保留请求数据和显式 Manager resolver，不修改原上下文的 Manager 与能力服务。
- 非 Nonce 能力的方法契约和关闭边界继续由共享 `httpauth/context` 既有测试覆盖；不把这 32 个绑定场景表述为四种能力的全部 HTTP 流程验收。

首次定向运行时，测试将账号 ID 与已规范化的 AuthType 比较，导致断言失败；已改为比较预期账号 ID。修正后的 32 个场景及随后完整回归均通过，没有因该失败修改业务实现。

### 最终执行结果

逐个执行 `go.work` 中 24 个非 SSO 模块的 `go test -json -count=1 -timeout=5m ./...`，全部退出码为 0：

- 47 个有测试的包通过，1,174 个顶层 Test 通过，失败事件为 0；不含子测试数量与 Fuzz 随机执行次数。
- 六批累计新增 24 个顶层 Test、107 个场景、4 个 Fuzz 目标。第一批基线已经包含当批新增测试，不能简单将累计新增数量加到基线总数上。
- 根模块、两种独立 Codec、九个非 SSO 示例、八种框架集成、logging/gf、storage/redis 离线部分及两个应用测试模块均完成回归。
- JSONv2 单独启用 `GOEXPERIMENT=jsonv2`；其余模块未启用该实验。强制 Memory 模式、清除 `DTOKEN_REDIS_URL`、关闭依赖代理与校验和服务访问。
- Memory 可选 `UpdateStorage` 子测试仍跳过。Redis 模块有 9 个测试/子测试因未配置连接而跳过，该模块通过不等于联机行为已验证。
- 未执行 Redis 联机、SSO、race、性能基准、独立 go vet、实际迁移，也未安装软件或修改依赖。

最终模块退出码保存于 `.gotestcache-memory-audit-20261128/final-modules.json`，各模块日志保存于同目录的 `final-*.jsonl`。日志与测试缓存均不提交。

## 模块清单与验收状态

下面是方法族级别的验收清单。计划内的代表性组合及全模块回归已完成；测试通过不等于所有公开方法的所有输入和并发交错均已逐项验证。

| 模块/方法族 | 已执行的主要测试依据 | 本次状态与边界 |
| --- | --- | --- |
| Config、Builder、注册表 | 配置矩阵、构建契约、注册表生命周期；本轮新增 Memory 构建行为矩阵 | 代表性构建及落库组合、最终回归通过 |
| Login、LoginWithTimeout、LoginWithOptions、Session/终端 | 引擎登录/终端测试、默认 Memory 生命周期；新增共享/并发策略和两个作用域的混合过期流程 | 登录、注销、刷新关联验收与最终回归通过 |
| IsLogin、CheckLogin、身份读取 | 动态活跃矩阵、轻量映射、读取成本、HTTP 身份复用；新增 13 个 Memory 校验场景 | 轻量准入、轮换及 HTTP 身份切换验收通过 |
| 续期、活跃维护、任务关闭 | 引擎维护测试、应用真实池负载测试；新增同值 Token 隔离及 8 个真实池关联 TTL 场景 | 与刷新、注销交错的代表性生命周期验收通过；race 由用户执行 |
| 注销、踢出、顶替、RefreshToken | 引擎生命周期测试；新增 12 个范围下线及 4 个刷新/旧任务交错场景 | 主要 Memory 联合链路及最终回归通过 |
| 角色、权限、封禁 | 引擎访问测试、默认 Memory 访问测试；新增轮换后权限变更及 3 个封禁/解封场景 | 主要生命周期联合验收及适配器既有访问测试通过 |
| Nonce、OAuth2、Ticket、ShortKey | 各能力包既有测试；新增真实 Memory 多实例消费、重放、撤销、过期及 OAuth2 轮换记录检查 | 代表性多实例消费与最终回归通过；并发保证受存储能力限制 |
| Event、Pool | 事件测试、ants 测试、应用真实池负载与关闭测试 | 关联业务结果及最终回归通过；race 仍由用户执行 |
| Memory、Redis | Memory 完整既有契约，Redis 无需联机的测试 | Redis 实际存储行为另行联机验收 |
| Codec、Generator | 四种 Codec 与生成器既有测试；新增真实 Memory 认证生命周期及 4 个解析/转换 Fuzz 目标 | 代表性兼容、限时 Fuzz 与最终回归通过 |
| HTTP、八种框架适配 | 共享 HTTP/context、各独立集成模块、非 SSO 示例测试；新增 32 个原生请求绑定场景 | 同 Manager 保留、切换清除、显式替换/清空及最终回归通过 |
| Migration、Logging、工具 | 迁移、dlog、nop、gf、内部工具既有测试，补充离线转换输入 Fuzz | 既有测试与最终回归通过；未执行实际迁移 |

已测试的独立模块分组：`codec/{jsonv2,msgpack}`，九个非 SSO 示例，八种 `integrations`，`logging/gf`，`storage/redis`，`tests/{gin_core_app,gin_core_flow}`。根模块同时覆盖引擎、默认组件、独立能力、共享 HTTP 与迁移等包。

本次约定的非 SSO Memory 测试补强计划已完成，没有遗留的计划内修改。Redis 联机验证和用户自行执行的 race 检查仍未完成，SSO 由独立任务维护；这些边界不计入本次完成范围。后续应依据实际失败、业务场景或新需求补充测试，不继续为凑覆盖数量重复增加用例。
