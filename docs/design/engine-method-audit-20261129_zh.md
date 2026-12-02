# Engine 逐方法测试审计

> 归档说明（2026-12-02）：保留本报告、函数覆盖 CSV 和全部测试源码；`.gotestcache-engine-audit/` 的本地日志与原始 profile 已清理。下文文件名记录历史产物位置，当前无法直接读取这些原始结果；重新采集前须创建输出目录。此次文档清理没有重新执行测试或更新覆盖率。

## 目标与当前状态

本轮是在已完成的非 SSO Memory 流程验收之外，进一步逐方法核对 engine 的测试与结果断言。完成标准是每个方法都有审计记录、关键行为有断言、未覆盖部分有具体解释，不要求机械地给每个私有方法单独写测试，也不把 100% 语句覆盖率等同于所有业务分支正确。

基于提交 `159b7c9` 开始审计。本文件记录第 1 批 Session 数据与终端查询、第 2 批登录、并发控制与下线、第 3 批登录校验、异步维护与刷新、第 4 批权限、角色、Provider 与封禁、第 5 批构造、生命周期、事件与策略、第 6 批内部 Session、终端处理与 Token 自省，以及第 7 批存储、Token 编解码与离线转换。**本轮 engine 逐方法代表性行为审计已完成；不代表穷尽全部输入、故障和并发组合。**

- 全部 355 个具名函数/方法已列入[覆盖清单](engine-method-coverage-20261129.csv)，与生产源文件中的 355 个函数声明数量一致。匿名函数不另计为方法。
- 第 1 批审计 26 个方法/辅助函数；第 2 批审计 45 个；第 3 批审计 52 个；第 4 批审计 100 个；第 5 批审计 32 个；第 6 批审计 33 个；第 7 批审计 67 个，累计 355 个，待审计为 0。已审计表示实现、代表性行为断言及剩余边界已核对。
- “已执行到”是覆盖工具的结果，“已审计”是人工核对实现、既有测试断言和缺口补充的结果，两者单独记录。
- 当前仅核对根模块测试对 engine 的执行覆盖，不把独立 Web 框架模块的覆盖率算入这些数字。

## 测量方式与基线

使用 Windows、Go 本机工具链、Memory 模式，清除 Redis 连接环境变量，关闭依赖下载。执行：

```powershell
New-Item -ItemType Directory -Force .gotestcache-engine-audit | Out-Null
go test -count=1 -timeout=5m '-coverprofile=.gotestcache-engine-audit/baseline.out' ./internal/engine
go test -count=1 -timeout=5m '-coverpkg=github.com/Zany2/dtoken-go/internal/engine' '-coverprofile=.gotestcache-engine-audit/root-baseline.out' ./...
go tool cover '-func=.gotestcache-engine-audit/root-baseline.out'
```

覆盖率参数整体加引号，避免 PowerShell 拆分带点号的输出路径。最初未加引号的采集命令失败，已修正并成功重新执行；不使用失败命令的结果作为验收结论。

| 测量范围 | 补充前 | 第 1 批补充后 | 第 2 批补充后 | 第 3 批补充后 | 第 4 批补充后 | 第 5 批补充后 | 第 6 批补充后 | 第 7 批补充后 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 仅 engine 包自身测试 | 90.6% | 未重复单独统计 | 未重复单独统计 | 未重复单独统计 | 未重复单独统计 | 未重复单独统计 | 未重复单独统计 | 未重复单独统计 |
| 根模块所有测试对 engine 的汇总语句覆盖 | 91.0% | 91.7% | 92.4% | 93.0% | 93.4% | 93.5% | 93.7% | 94.2% |
| 完全未执行的 engine 函数 | 根模块汇总为 0 | 0 | 0 | 0 | 0 | 0 | 0 | 0 |
| 达到 100% 的函数 | 以 CSV 基线列为准 | 194 | 206 | 209 | 215 | 218 | 221 | 226 |
| 部分语句覆盖的函数 | 以 CSV 基线列为准 | 161 | 149 | 146 | 140 | 137 | 134 | 129 |

仅 engine 自身测试未执行到的 5 个访问器，在根模块调用方测试中均得到执行。因此没有为它们重复添加仅调用一次的测试。

多测试包的 profile 会重复记录同一段 engine 代码，分析未覆盖语句时按相同区间聚合计数后再判断是否为零，避免把某个调用包未经过的语句误当作整个测试集未覆盖。`go tool cover -func` 的函数汇总用于 CSV 百分比；CSV 中记录的是语句覆盖率，不是分支覆盖率。

## 第 1 批：Session 与终端查询

新增 [session_method_audit_test.go](../../internal/engine/session_method_audit_test.go)，3 个顶层测试、61 个叶子场景，全部使用真实 Memory；读取故障通过既有 Memory 包装器定点注入。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineSessionRejectedInputNoIO | 18 | 空 Token、空账号、空白键及设备参数返回对应错误；读取次数为零；已有记录、键数量与 TTL 不变 |
| TestEngineSessionQueryStorageBoundaries | 40 | 缺失、空终端会话、损坏 JSON、null、读取失败分别作用于 8 种查询；空结果与具体错误语义正确，非法会话不执行回调，记录与 TTL 不变 |
| TestEngineLiveTerminalQueryReadFailure | 3 | 在线列表、在线数量、最新 Token 在凭据读取失败时返回存储错误，不返回部分结果，不裁剪原会话与凭据 |

TTL 检查同时拒绝延长与异常缩短，允许测试运行期间自然流逝以及 1 秒误差。注入失败前后直接读取 Memory 核对原始值；这些用例不通过长时间 Sleep 模拟过期。

### 方法与测试依据

| 方法/辅助函数 | 主要依据 | 本批结论 |
| --- | --- | --- |
| GetSession、GetSessionByToken | 既有 Session/关闭状态测试、Session 数据成本测试及认证上下文测试 | 成功、缺失、非法输入及关闭状态已有覆盖 |
| GetTokenValueListByLoginID、GetTokenValueListByDevice、GetTokenValueListByDeviceAndDeviceID | ScopedTerminalQueries、TerminalQueriesRejectStaleIdentity、本批参数及存储边界测试 | 原始/在线结果、作用域、旧终端归属与失败传播有断言 |
| GetOnlineTerminalCount、GetOnlineTerminalCountByDevice、GetOnlineTerminalCountByDeviceAndDeviceID | ScopedTerminalQueries、AggregateSessionQueryCachesDisableChecks、本批参数及查询失败测试 | 数量、过滤、读取复用与失败结果有断言 |
| GetTerminalListByLoginID、GetTerminalInfoByToken、GetTokenValueByLoginID | TerminalDetailQueryReadsCredentialOnce、TerminalDetailQueryRechecksTimeout、LatestTokenQueryStopsAtMatch、本批查询边界测试 | 详情归属、超时复核、最新结果及失败传播有断言 |
| SearchTokenValue、SearchSessionId、escapeSearchKeyword | SearchTreatsNamespacesAndKeywordsLiterally 及既有分页测试 | 命名空间与关键词按字面量处理，分页/错误路径已有覆盖 |
| ForEachTerminal、ForEachTerminalByDevice | TerminalQueriesRejectStaleIdentity、既有遍历测试、本批空账号/缺失/损坏/读取失败测试 | 范围、回调提前停止、缺失忽略、失败不回调有断言 |
| tokenValuesByLoginID、countAliveTokensByLoginID、filterTokens、countAliveTokens | 上述公开查询间接执行 | 缺失、过滤、错误传播与聚合路径已审计，防御分支见下文 |
| SetSessionValue、GetSessionValue、DeleteSessionValue | ManagerSessionDataCosts、SessionDataPreservesStoredStateOnEncodingFailure | 值与 nil 的区别、键规范化、数据保留、有限/永久 TTL、编码失败已有断言 |
| SetSessionValueByToken、GetSessionValueByToken、DeleteSessionValueByToken | 上述成本测试、SessionDataWritesValidateCurrentSession、本批参数拒绝测试 | Token 校验、锁内复核、读写失败、无维护任务及存储状态有断言 |

上述简写名称均为 engine 既有测试名中的唯一主体。主要文件：

- [manager_session_data_cost_test.go](../../internal/engine/manager_session_data_cost_test.go)
- [manager_session_review_test.go](../../internal/engine/manager_session_review_test.go)
- [manager_terminal_query_cost_test.go](../../internal/engine/manager_terminal_query_cost_test.go)
- [auth_session_query_test.go](../../internal/engine/auth_session_query_test.go)
- [auth_terminal_record_query_test.go](../../internal/engine/auth_terminal_record_query_test.go)
- [manager_closed_operations_test.go](../../internal/engine/manager_closed_operations_test.go)

### 剩余语句与限制

`auth_session_data.go` 的 6 个方法共 114/114 条语句执行到；`auth_session.go` 共 239/242 条语句执行到。

查询文件剩余 3 条位于 `GetTerminalListByLoginID`、`tokenValuesByLoginID` 和 `countAliveTokensByLoginID`：在 `getSession` 返回无错误后，再次检查 `sess == nil` 的返回语句。当前 `getSession` 对存储缺失返回 `ErrSessionNotFound`，对解码为 null 返回 `ErrInvalidToken`，不会返回 `nil, nil`。本批已验证这两种输入，不通过篡改生产函数强行进入防御分支，也不删除既有防御代码。

已覆盖语句仍可能包含未穷尽的条件组合。本批确认代表性业务行为，并不证明所有输入、后端故障窗口及并发交错正确。

## 第 2 批：登录、并发控制与下线

新增 [login_retirement_method_audit_test.go](../../internal/engine/login_retirement_method_audit_test.go)，6 个顶层测试、75 个叶子场景，使用真实 Memory。读取/写入失败沿用已有的 `retirementCostStorage` 包装器；该包装器只暴露基础 Storage 接口，所以故障用例同时经过普通存储回退路径，不声称验证 Redis 或原子扩展的所有故障窗口。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineLoginPreflightPreservesExistingLogin | 10 | 顶替/超限登录前遇到 Session 读取失败、损坏、生成器缺失/空白结果或空账号时，返回对应错误，不修改旧凭据、刷新绑定、Session、TTL 与键数量，不发事件 |
| TestEngineLoginMetadataFailureCleansCandidate | 6 | 新账号/已有账号遇到反向索引删除失败、续期标记写失败、活跃标记写失败时，候选主键、详情及 Extra 不残留；保留原账号终端与 Data、其他账号记录及 TTL，不发登录成功事件 |
| TestEngineRetirementReadFailurePreservesLifecycle | 33 | 注销/踢出/顶替，分别按账号、设备、具体设备、Token 操作；首个目标的主凭据、详情或活跃读取失败时保留完整记录与 TTL，无越界清理及虚假事件 |
| TestEngineExclusiveLoginOverrideIsPerCall | 4 | 账号/设备范围分别覆盖“顶替旧终端”和“拒绝新终端”；断言旧 Token 状态、保留终端、Session、具体事件及 Config 快照，下一次普通登录恢复全局并发策略 |
| TestEngineRetirementRejectedSelectorsNoIO | 18 | 三类下线入口拒绝空账号、空 Token、空白设备、仅设备 ID 等非法参数，零读取、零删除，无记录/TTL 改变及事件 |
| TestEngineSharedLoginFailureDoesNotPublishSuccess | 4 | 共享候选主凭据/活跃读取失败以及续期/活跃标记写失败均返回存储错误，不返回 Token、不发成功事件、不追加终端或删除已有凭据 |

范围注销（`LogoutByLoginID`、`LogoutByDevice`、`LogoutByDeviceAndDeviceID`）直接清理选中凭据，不需要先读取活跃时间。首次定向运行中的这 3 个预期被纠正，并从“活跃读取失败”组合中排除；最终 75 个场景均通过，未将测试预期错误当作业务缺陷。

候选发布失败后，历史终端序号允许被消耗，测试核对其余 Session 内容，避免把历史计数误当成当前在线数。共享登录的元数据写失败前可能已完成 TTL 延长；这里只要求错误传播、无虚假成功、保留原凭据，不要求回滚已经完成的续期。存储故障检查遵循顺序生命周期约定，没有引入事务或补偿实现。

### 方法与测试依据

| 文件与方法/辅助函数 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| auth_login.go：Login、LoginWithTimeout、LoginWithOptions、loginWithOptionsInternal | 4 | 既有参数、元数据、Session 身份、写入次数、生成器错误、碰撞及已完成淘汰落盘测试；本批补齐前置失败和单次策略覆盖。签发与副作用顺序有代表性断言 |
| auth_login.go：persistLoginToken、rollbackPersistedLoginToken | 2 | 既有 Extra 发布失败、Token 写入失败测试及本批元数据失败测试；确认候选清理及原账号数据保留，二次清理故障未穷尽 |
| auth_options.go：validateLoginPolicyOverrides、resolveLoginPolicy | 2 | 既有非法选项/覆盖矩阵、本批独占覆盖与下一次默认登录；配置不被单次覆盖污染，两方法语句覆盖均为 100% |
| internal_concurrency.go：handleConcurrency、enforceSharedLoginLimit、retireOverflowTerminals、concurrencyTerminalCount、cleanConcurrencyScope | 5 | 既有作用域、共享下调限额、保留中间共享终端、超限部分失败、Token 复用生命周期及临时封禁占位测试；核对终端顺序、保留范围、刷新清理和事件 |
| internal_concurrency.go：addTerminalLifecycleEvents、tokenStateFromLogoutMode、getTokenAndShare | 3 | 三种淘汰模式、共享事件身份、共享 TTL/缺键测试及本批共享失败；确认状态与事件映射，剩余防御和旧分支见下文 |
| auth_logout.go：Logout/Kickout/Replace 及各自 ByLoginID、ByDevice、ByDeviceAndDeviceID | 12 | 既有 RetirementCosts、RetirementStateBoundaries、DirectRetirementSessionBoundaries、ConcreteDeviceTerminationValidatesArguments；本批失败和空筛选补充。覆盖凭据/刷新清理、状态原因、幂等、作用域、TTL 和错误传播 |
| auth_logout.go：retireConcurrencyTerminal、removeTerminalInfosAndTokens | 2 | 既有超限、独占顶替、过期整理及复用生命周期测试；只处理实际归属的终端，保留 Session 账号数据 |
| auth_logout.go：logoutTerminals、logoutTerminalsIf、processTerminals、processTerminalsIf、retireTokenWithState | 5 | 上述公开接口间接验证，另有临时封禁下线、陈旧终端事件排除、部分存储失败后的再次清理；本批补充首次读取失败的完整隔离 |
| auth_logout.go：cleanTokenMetadata、cleanTokenActivityMetadata | 2 | 既有批量清理成本、失败重试、刷新归属和排队维护失效测试；两方法语句覆盖均为 100%，异步调度整体另批审计 |
| auth_logout.go：terminalInfoFromTokenRecord、terminalRemovalForTokenRecord、tokenRecordBindingCheck、resolveDetachedTerminals | 4 | 既有 detached Session、残余登录清理及同 Token 复用交错测试；公开下线路径保持归属复核，防御性过滤未全部构造 |
| auth_terminate.go：Terminate、terminateLogout、terminateKickout、terminateReplace | 4 | 既有空白筛选、残余登录重复下线和统一分发测试，本批补充缺少设备类型；四方法语句覆盖均为 100% |

第 2 批只将 `auth_login.go` 的签发部分 6 个方法标为已审计；`LoginByToken`、`IsLogin`、`CheckLogin`、元数据查询及续期方法在第 3 批单独核对，不按整文件提前标记。

主要复用的既有测试文件：

- `auth_login_arguments_test.go`、`manager_options_test.go`、`manager_robustness_test.go`
- `manager_login_review_test.go`、`manager_login_session_write_test.go`、`manager_login_extra_encoding_test.go`
- `manager_concurrency_review_test.go`、`manager_concurrency_scan_test.go`、`manager_shared_limit_test.go`、`manager_shared_lifetime_test.go`
- `manager_retirement_cost_test.go`、`auth_termination_state_test.go`、`manager_termination_review_test.go`、`auth_terminal_lifecycle_test.go`

这些文件均位于 `internal/engine/`。根模块 Memory 登录和下线验收测试也参加本批回归。

### 剩余语句与限制

- **当前公开调用链不进入的旧共享分支**：`handleConcurrency` 中的 `policy.isShare` 分支，以及 `loginWithOptionsInternal` 中处理 `result.reuseToken` 的分支。生产代码仅有一处调用 `handleConcurrency`，调用前已尝试共享并设置 `policy.isShare = false`。这是可单独评估的冗余代码，本批只记录，未删除，也不人为传入生产调用不会使用的策略来增加覆盖率。
- **防御分支**：空 record/空 LoginID、空状态或无效淘汰模式；`enforceSharedLoginLimit` 未找到共享 Token、整理后共享 Token 消失；`retireOverflowTerminals` 数量不足等。已验证正常调用约束，尚未逐一构造内部非法参数。
- **脱离 Session 的过滤与交错**：`resolveDetachedTerminals` 的空 Token、失效 Token、错误账号及旧终端身份过滤，以及其再次读取失败分支，部分仍未执行。公开路径已有 detached 清理和生命周期复核，但不代表穷尽所有外部存储并发变更。
- **后续存储故障**：登录清理落盘失败、刷新轮换入锁后读取失败、候选发布竞争失败、候选回滚再次失败、并发淘汰中读取/写入/元数据清理失败，以及下线已变更凭据后的 Session 保存/删除失败，仍有未执行语句。现有部分失败测试验证错误传播和再次清理；本批不增加多键事务，不声称覆盖全部连续故障组合。刷新轮换另批审计。
- **旧状态分发**：`processTerminalsIf` 中 `TokenStateActiveTimeout` 的事件分支未执行。当前生产调用者传入 KickOut 或 Replaced，不活跃超时由独立超时清理路径处理；该路径留给下一批审计。

本批未发现必须修改业务实现的普通流程缺陷。上述剩余项分别属于未穷尽的故障/并发组合、防御代码和旧分支，不能用 92.4% 语句覆盖率推导出“所有逻辑已验证”。

## 第 3 批：登录校验、异步维护与刷新

新增 [maintenance_method_audit_test.go](../../internal/engine/maintenance_method_audit_test.go) 和 [refresh_method_audit_test.go](../../internal/engine/refresh_method_audit_test.go)，7 个顶层测试、46 个叶子场景，全部使用真实 Memory。异步场景沿用可控排队池：先调用公开 API、核对返回时的存储，再明确执行已排队任务并检查结果，无需等待真实超时或依赖任务调度时序。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineRenewalWorkerFailureAllowsRetry | 12 | 自动/显式续期任务遇到详情读取、主键/详情/Extra/Session 延期或续期标记写入失败时，不发布续期成功，不泄漏占位；保留已接受的活跃更新且不延长活跃 TTL；恢复存储后再次提交，所有关联 TTL 达到配置时长，Extra 保留且只发一次续期事件 |
| TestEngineActivityWorkerFailureReleasesReservation | 2 | 仅活跃任务读取/写入失败后，原始值与 TTL 不变，任务占位释放；后续请求真正写入新活跃时间，不延长 TTL、不发续期事件 |
| TestEngineInactiveCleanupFailureAllowsRetry | 12 | IsLogin、CheckLogin、GetLoginID 遇到不活跃超时均立即拒绝；Session 读取/状态写入失败或线程池缺失/拒绝不发布下线事件、不泄漏占位；重试后删除详情、Session、刷新绑定及活跃/续期键，保留明确超时状态并核对事件 |
| TestEngineRefreshLockedReadFailurePreservesPair | 7 | 普通/原子存储的刷新、撤销在首次或锁内快照读取失败时返回错误，不消费原凭据、不产生新令牌对、不修改原始记录与 TTL；原子撤销没有第二次普通 GET，不构造该组合 |
| TestEngineRefreshLockedSnapshotRejectsChangedOwner | 3 | 首次读取后模拟外部替换刷新记录的账号身份，锁内复核拒绝消费，不清理原访问凭据，不发布事件；原子撤销的消费阶段身份核对由既有测试覆盖 |
| TestEngineRefreshReverseFailureAfterConsumption | 8 | 普通/原子存储的刷新、撤销已消费刷新令牌后，反向索引读取/删除失败返回存储错误；原访问凭据、Session、无关账号及 TTL 保留，无成功事件；已消费凭据不能重用，显式 Logout 可完成目标清理 |
| TestEngineCredentialTTLReadFailurePreservesStorage | 2 | 访问/刷新 TTL 查询失败返回 0 与存储错误，不读取凭据内容、不改变记录或 TTL、不发布事件 |

续期不是多键事务。任务中途失败前，已完成的主凭据或详情延期允许保留；测试检查错误后不发布整体续期成功，并验证下一次任务可完成续期。刷新令牌已经消费后，不因后续故障恢复一次性凭据；本批测试将这一顺序边界明确记录，没有新增事务、回滚或分布式锁。

### 方法与测试依据

| 文件与方法/辅助函数 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| auth_login.go：IsLogin、CheckLogin、GetLoginID；internal_login_check.go：checkLogin、checkLoginActivity | 5 | 既有 BasicChecksNeverLoadTokenDetails、MappingStatesAndReservedLoginIDs、DynamicActivityPolicyMatrix、LoginCheckSeparatesValidationAndMaintenance；验证轻量读取、失效原因、动态活跃配置与维护分离，本批补不活跃清理失败/拒绝后重试 |
| auth_login.go：GetTokenInfo、GetDevice、GetDeviceID、GetDeviceAndDeviceID、GetTokenCreateTime、GetTokenTTL、normalizeTTLSeconds | 7 | 既有 AuthenticationQueryBoundaries、关闭状态、Token 元数据与完整鉴权上下文测试；元数据读取与有效性查询语义保持区分，本批补 TTL 读取故障 |
| auth_login.go：LoginByToken、RenewTimeout、renewFunc、renewTokenAndSessionLocked | 4 | 既有 ForcedMaintenanceFallbackKeepsRenewalEvent、ManualRenewalActivityTTL/Failure、RenewalUsesSessionTTLOnly、RenewalDoesNotReportExpiredToken；本批补显式/自动任务失败与恢复后的真实 TTL |
| internal_maintenance.go：loginIdentity、matches、pendingLoginActiveAt、beginLoginMaintenance、isLoginMaintenanceCurrent、getLoginMaintenanceActiveAt、finishLoginMaintenanceActiveWrite、finishLoginMaintenance、cancelLoginMaintenance | 9 | 既有任务合并、排队活跃、同值 Token 复用、共享登录取消旧任务、写入期间接受新请求测试；本批核对成功及失败均释放占位 |
| internal_maintenance.go：writeLoginActivityLocked、setRenewMarker、submitLoginMaintenance、prepareLoginMaintenance、runLoginMaintenance、isAutoRenewDue、submitInactiveCleanup、refreshLoginActivityLocked | 8 | 既有活跃去重、动态禁用策略续期、节流边界、精确 TTL、线程池拒绝及维护开关矩阵；本批补实际工作失败、可重试性和延迟下线 |
| auth_refresh.go：LoginWithRefreshToken、LoginWithRefreshTokenOptions、loginWithRefreshTokenOptions、loginWithRefreshTokenOptionsInternal、issueRefreshToken | 5 | 既有独立访问 Token 签发、回调替换身份/删除 Session、TerminalExtra 保留、签发中途过期及候选失败清理；核对调用方不会收到残缺令牌对 |
| auth_refresh.go：RefreshToken、RevokeRefreshToken、GetRefreshTokenTTL、getRefreshTokenInfo、consumeRefreshToken、decodeRefreshTokenInfo | 6 | 既有一次性消费、普通/原子路径、自然过期可刷新、不活跃超时拒绝、策略继承、畸形记录和消费阶段身份校验；本批补锁内读取失败、账号变化及消费后故障 |
| auth_refresh.go：cleanRefreshTokenByAccessToken、removeRefreshTokenReverseLookup、refreshMatchesAccessRecord、removeRefreshAccessToken、logoutRotatedAccessToken | 5 | 既有反向索引归属、续期后刷新绑定、旧刷新不能撤销复用 Token、轮换清理失败只影响原替代生命周期；本批补反向索引失败边界 |
| auth_refresh.go：resolveRefreshTokenExpiration、generateRefreshToken、triggerRefreshTokenEvent | 3 | 既有指定/默认/永久有效期及刷新事件断言，成功凭据为非空随机值；随机源灾难性故障与 nil 事件入参仍有防御语句未覆盖 |

以上共 52 个函数。本批不提前标记其调用的其他文件为已审计；`internal_session.go` 的完整上下文、存储/解析辅助等仍按清单另批核对。

主要复用的测试位于 `internal/engine/`：

- `token_mapping_test.go`、`dynamic_activity_test.go`、`login_check_maintenance_test.go`、`manager_login_validation_test.go`
- `manager_pending_activity_test.go`、`manager_activity_write_test.go`、`manager_maintenance_admission_test.go`、`manager_renew_interval_test.go`
- `manager_manual_activity_ttl_test.go`、`manager_renewal_cost_test.go`、`manager_renewal_review_test.go`、`manager_public_edge_test.go`
- `auth_refresh_test.go`、`auth_refresh_lifecycle_test.go`、`auth_refresh_policy_test.go`、`auth_refresh_terminal_extra_test.go`、`auth_refresh_issuance_test.go`
- `manager_refresh_cost_test.go`、`manager_refresh_review_test.go`、`manager_memory_failure_paths_test.go`

### 剩余语句与限制

- **防御性输入及内部调用约束**：空/撤销 record 转换身份、缺失身份提交任务、空 Token 取消、失效代次写入，以及显式续期校验成功却返回空 TokenInfo 等分支，部分未构造。关闭入口和旧 Token 任务已验证，不代表每个私有方法的非法入参都单独测试。
- **并发窗口**：任务入账号锁后代次再次变化、不活跃清理复核到别的生命周期、`RenewTimeout` 最后一次读取后身份变化等，仍有未执行语句。现有可控交错证明若干关键身份隔离场景，没有运行 race，也不声称穷尽所有调度。
- **续期后续失败**：本批补齐自动续期主键、详情、Extra、Session 和节流失败，但手动续期保存记录失败、手动节流写入失败、续期成功后活跃写入/策略 TTL 更新失败，以及内部 renewFunc 的部分保护分支仍未全部执行。
- **刷新签发与清理错误**：签发过程中读取详情/Extra、验证结构、旧绑定清理、主凭据 TTL 读取、刷新碰撞、反向索引写入、最终 TTL 读取失败；不活跃刷新清理后删除刷新键失败；消费后的旧访问清理错误，以及损坏/空反向索引清理再次失败等，仍存在未覆盖语句。已有代表性签发失败和轮换清理测试，本批不穷尽连续故障，也不增加补偿系统。
- **随机源错误**：`generateRefreshToken` 的随机读取错误分支未注入；不替换全局随机源或修改生产 API 来追求覆盖率。正常凭据生成及消费流程有测试。

本批未发现需要修改业务代码的普通流程缺陷，新增内容仅为测试与审计记录。已审计状态表示实现、代表性断言和剩余边界均已核对，不是全部条件组合均通过。

## 第 4 批：权限、角色、Provider 与封禁

新增 [access_method_audit_test.go](../../internal/engine/access_method_audit_test.go) 和 [disable_method_audit_test.go](../../internal/engine/disable_method_audit_test.go)，6 个顶层测试、138 个叶子场景。全部使用真实 Memory，通过已有存储包装器注入故障；测试同时核对返回值、原始存储、TTL、无关账号及事件，不只判断方法是否返回成功。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineAccessQueryFailuresPreserveState | 56 | 权限/角色、账号/Token、Get/Has/AND/OR/Check 的 Provider 错误与 Session 回退读取失败；Provider 即使同时返回允许的数据也不能忽略错误；完整 AccessSubject、一次正确类别查询、Session 读取次数、无校验事件及数据/TTL 不变 |
| TestEngineAccessListRequirements | 24 | 空要求、空字符串、空字符串与有效值混合、有效值、缺失值及有效/缺失混合；Has 与 Check 的 AND/OR 结果一致，错误类型正确，事件包含要求列表、逻辑、结果和身份，存储与 TTL 不变 |
| TestEngineAccessMutationFailureAllowsRetry | 16 | 权限/角色、账号/Token、添加/删除、Session 读/写故障；失败不改变数据及 TTL、不发变更事件；重试只更新目标列表，保留另一列表及无关账号，只发布实际增量，再次调用不重复发事件 |
| TestEngineDisableReadFailuresPreserveScopes | 26 | 账号、服务、设备类型、具体设备的查询、TTL、封禁、解封及服务等级查询遇到读取错误；错误/布尔返回符合接口约定，不覆盖原标记、不发事件，保留无关范围及 TTL |
| TestEngineDisableWriteAndTTLFailuresPreserveLogin | 8 | 四种范围的标记写入失败与 TTL 查询失败；失败的首次标记写入不能撤销已有访问/刷新凭据，也不能发布标记或事件；TTL 查询返回 0 与错误，全部原记录、TTL 和键数量不变 |
| TestEngineUntieFailureAllowsScopedRetry | 8 | 四种范围在普通 Delete 与原子 GetAndDelete 失败后保留标记及其他限制，不发事件；恢复后只删除目标标记，事件身份正确，重复解封不再次删除或发事件 |

`IsDisable*` 在读取失败时返回 `false`，`CheckDisable*` 则传播存储错误。因此不能将 `IsDisable* == false` 理解成“已经成功确认未封禁”；需要识别读取故障时应使用返回 error 的接口。本批保留该既有 API 语义。

单独调用权限/角色 AND/OR 时，空要求返回拒绝；AND 遇到空字符串拒绝，OR 跳过空字符串继续匹配。组合入口 `CheckTokenAccess` 中的空权限/角色列表表示不执行该类别检查，是另一种调用语义。Provider 返回 nil 才回退 Session，非 nil 空列表表示明确不给权限；错误不能被回退或允许的数据掩盖。

### 方法与测试依据

| 文件与方法组 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| auth_access.go：按账号加载、Provider 加载、Session 回退与返回值规范化 | 6 | TokenAuthorizationSkipsSession、CombinedProviderFallbackCosts、ProviderFallbackPreservesSessionFailures 及本批失败矩阵；Provider 可跳过 Session，回退只在本次组合查询内复用，nil/空/错误语义及身份正确 |
| auth_permission.go：权限增删、查询、Has/Check 单项与 AND/OR、匹配辅助 | 21 | 既有正常授权、通配符、关闭状态、变更事件、重复增删测试；本批补各查询故障、写入失败恢复及空要求，检查实际数据和事件 |
| auth_role.go：角色增删、查询、Has/Check 单项与 AND/OR、匹配辅助 | 21 | 与权限对称核对，使用 RoleMatcher；本批覆盖相同公开入口矩阵及真实角色列表隔离 |
| internal_access_check.go：CheckTokenAccess、checkPermissionList、checkRoleList | 3 | 既有组合查询成本和错误测试；单次验证、权限优先短路、Session 只读一次；凭据错误与后续 Provider/Session 错误通过返回账号区分 |
| internal_access_mutation.go：mutateAccessByLoginID、mutateAccessByToken | 2 | 既有 Token 锁内重检、锁外维护与实际增量测试；本批补读/写失败及幂等重试。账号空变更与 Token 空变更的验证顺序不同，保留现有语义 |
| internal_access_values.go：四个 Session 增删适配及 removeAccessValues | 5 | access_algorithms_test.go 的输入组合、重复值、超长删除列表、原数组保留及事件增量顺序；与公开变更测试共同验证 |
| auth_disable.go：四类封禁/解封/查询、服务等级、TTL 和检查辅助 | 34 | 既有命名空间与范围隔离、缺失/损坏/错误归属、关闭状态、服务等级及设备继承测试；本批补读取/写入/TTL 故障及普通/原子解封恢复 |
| internal_disable.go：账号凭据清理、标记身份、保存/加载/删除及三类范围加载 | 8 | 既有账号封禁同步撤销、刷新清理、过期访问凭据、外来终端保留、清理失败重试；本批验证标记失败与解封范围隔离 |

以上共 100 个函数。封禁的离线转换 `disable_migration.go` 未在本批提前标记。

主要复用的测试位于 `internal/engine/`：

- `manager_provider_cost_test.go`、`auth_access_provider_test.go`、`auth_access_mutation_test.go`、`auth_access_lock_test.go`
- `manager_access_review_test.go`、`access_event_admission_test.go`、`access_algorithms_test.go`、`manager_auth_test.go`、`manager_closed_operations_test.go`
- `auth_disable_boundaries_test.go`、`auth_disable_compatibility_test.go`、`auth_disable_mutation_test.go`、`manager_disable_cost_test.go`、`manager_disable_review_test.go`

### 剩余语句与限制

- **公开入口参数与短路的重复分支**：部分账号空值、空白设备/服务、负时长/等级，以及权限/角色 Token 入口认证失败分支仍未各自执行。既有共用校验与正常拒绝行为已核对，但不把共用底层覆盖等同于每个公开入口的所有非法参数均已测试。
- **空变更与内部防御**：账号变更的空账号和规范化后空列表返回、组合入口关闭判断、Provider 规范化结果为 nil 的保护，以及内部封禁辅助的空身份/设备，仍有未执行语句。已核对这些分支的实现与调用约束，未修改生产 API 或构造无意义调用来提高覆盖率。
- **账号封禁后续失败**：标记已写入后，终端凭据读取、TTL 查询、撤销保存以及最终 Session 删除失败等语句未全部执行。既有清理故障测试验证标记与重试索引保留；本批验证首次标记写入失败无副作用。这不是多键事务，不承诺后续故障时恢复已撤销的凭据。
- **原子操作与外部并发**：本批普通/原子解封故障均发生在目标删除之前；不穷尽外部进程在标记检查与删除之间替换数据等窗口。遵守存储一致性策略，不为可选并发强化增加事务或回滚。

本批未发现需要修改业务代码的普通流程缺陷。新增内容为测试与审计记录；剩余限制持续保留，不把覆盖率或“已审计”表述为全部输入和调度组合正确。

## 第 5 批：构造、生命周期、事件与策略

新增 [lifecycle_method_audit_test.go](../../internal/engine/lifecycle_method_audit_test.go)，4 个顶层测试、24 个场景。登录、命名空间、TTL 与关闭前后数据断言使用真实 Memory；关闭顺序通过测试包装器记录，事件通过可控队列执行。无须启动外部服务。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineOwnershipCloseOrder | 16 | Storage/Logger/Pool 的 8 种所有权组合分别测试正常关闭与存储 Close 返回错误；BeginClose 只改变接收状态，正式关闭仅处理自有组件且顺序为 Pool、Storage、错误报告、Flush、Logger；重复关闭不重复处理，业务入口拒绝，原始数据与 TTL 保留 |
| TestEngineConstructorSnapshotControlsStoredLogin | 1 | 核对注入组件身份、默认日志器/事件管理器及配置隔离；修改构造输入和 GetConfig 快照后，真实登录仍写入原命名空间，TokenInfo 与 Memory TTL 保留原策略，Cookie 配置不被污染 |
| TestEngineEventFallbackPreservesPayload | 6 | 无池/池拒绝/排队池 × 同步/异步监听器配置；无池与拒绝时同步回退一次，排队时执行前不通知；完整身份、时间戳、标量及字符串切片快照正确，nil/空切片保持区别，关闭后拒绝新事件 |
| TestEngineAccountLocksSeparateManagersAndAccounts | 1 | 持有一个账号锁时，同 Manager 的另一账号及另一 Manager 的同名账号均可完成操作；释放后的对应锁条目回收，不影响仍持有的锁引用 |

关闭测试的 Memory 包装器只记录 Close 调用及错误，保留底层内存便于检查；它证明引擎的关闭调度及组件所有权，不代表验证真实外部组件关闭资源的实现。存储 Close 返回错误时，Manager 仍保持关闭且继续释放其他自有组件，不会因再次 Close 自动重试失败的组件。

### 方法与测试依据

| 文件与方法组 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| constructor.go：NewManager、WithStrategy、WithComponentOwnership | 3 | ConstructorDefaults、StrategyOptionSnapshotsInput、构造工厂隔离及本批真实登录/所有权矩阵；默认配置与钩子补齐，输入快照隔离，组件保留注入身份 |
| manager.go：GetConfig、RuntimeConfig、IsClosed、组件访问器、GetStrategy、GetEventManager | 11 | 根模块 builder_selection_test.go、facade_coverage_test.go，engine 配置/策略快照及本批构造测试；GetConfig/GetStrategy 返回快照，RuntimeConfig 只借用内部只读配置，访问器按契约返回组件 |
| strategy.go：DefaultStrategy、normalize、defaultCreateSession、defaultPermissionMatcher、defaultRoleMatcher | 5 | StrategyDefaultsAndMatchers、StrategySnapshotPreservesHooks、PermissionSegmentCompatibility、创建 Session 身份验证及正常登录；默认与自定义策略生效，分段通配与精确角色匹配语义保持 |
| internal_account_lock.go：lockLoginWrite | 1 | LoginWriteLockSerializesAndCleans、TokenWritesRejectLifecycleSwap、锁外事件/维护测试及本批作用域隔离；同账号串行，不同账号/Manager 独立，最后持有者和等待者离开后回收条目 |
| internal_lifecycle.go：StartRenewPoolStatusLogger、stopBackgroundTasks、BeginClose、CloseManager、submitAsync | 5 | BackgroundIsolation、BeginCloseStopsAdmissionBeforeCleanup、CloseManagerWaitsForTasksWithCallerOwnedPool、CloseDrainsRenewalEvents、CloseKeepsPoolAliveForListeners、AsyncTaskPanicIsContained、SubmitAsyncFallbacks 及本批所有权矩阵；等待已接收工作后释放自有依赖，启动/关闭边界与回退任务计数正确 |
| internal_events.go：triggerActiveTimeoutEvents、triggerEvent、triggerEventWithDispatch、triggerSharedLoginEvent、cloneEventExtra、triggerTerminalLifecycleEvents、Emit | 7 | EventPayloadsForCoreFlows、SharedLoginEventUsesTerminalIdentity、ActiveTimeoutEmitsDedicatedEvent、ConcurrencyLifecycleEvents、事件观察需求/快照/关闭测试及本批回退矩阵；事件身份与生命周期原因保持，未观察事件不入队，已接受事件可完成 |

以上共 32 个函数。策略兼容 fuzz 测试仅执行常规 go test 包含的种子，不执行持续 fuzz。

主要复用的测试位于 `internal/engine/`：

- `config_snapshot_test.go`、`manager_internal_test.go`、`manager_options_test.go`、`manager_login_review_test.go`、`access_algorithms_test.go`
- `manager_async_lifecycle_test.go`、`manager_background_lifecycle_test.go`、`manager_shutdown_review_test.go`、`manager_closed_operations_test.go`
- `internal_events_test.go`、`access_event_admission_test.go`、`manager_flow_extra_test.go`、`manager_concurrency_review_test.go`、`manager_robustness_test.go`
- 根模块 `builder_selection_test.go`、`builder_contract_test.go`、`facade_coverage_test.go`、`lifecycle_test.go` 提供注入组件与共享资源所有权的调用方断言。

### 剩余语句与限制

- **防御性空值与无效状态**：生命周期 nil Manager 早返回、内部事件无 eventManager 返回、终端事件未知状态跳过仍有未执行语句。已核对实现；没有为了提升覆盖率逐一构造全部内部非法状态。
- **后台依赖消失的保护分支**：状态日志循环发现 pool/logger 为 nil 时跳过未执行。正常 Close 先停后台任务并等待，再清理依赖，不人为并发修改私有字段来触发该分支。
- **配置和策略借用边界**：RuntimeConfig 供内部只读使用，不能修改；策略回调的闭包状态仍由调用方负责，本批不宣称任意自定义闭包线程安全。
- **事件载荷复制边界**：引擎复制顶层 Extra map 和内置 `[]string`，不递归复制任意自定义对象。自定义嵌套 map、指针等需要调用方管理可变状态，测试不承诺任意对象深复制。
- **关闭约束及调度**：须先排空应用请求，且不得从自身任务或监听器调用 CloseManager 等待自身。本批不制造这种不符合契约的死锁，也未运行 race。所有权测试覆盖返回 error 的关闭失败，不覆盖自定义 Stop/Close/日志器主动 panic 或永不返回。

本批未发现需改动业务实现的普通流程缺陷，仅增加测试和审计记录。

## 第 6 批：内部 Session、终端处理与 Token 自省

新增 [context_method_audit_test.go](../../internal/engine/context_method_audit_test.go)，4 个顶层测试、32 个叶子场景。使用真实 Memory 和可控队列，核对存储原始值、TTL、调用顺序、返回身份、错误以及事件。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineIntrospectionFailurePreservesState | 12 | 正常自省及主映射、详情、Session、Extra、账号/设备/具体设备限制、活跃记录、TTL、权限/角色 Provider 故障；返回完整结果或明确错误，不返回部分成功结果；Provider 权限优先短路，复用已加载 Session，开启自动续期时也不排队、不更新活跃时间，不改原数据/TTL、不发布事件 |
| TestEngineSessionIdentityReadBoundary | 4 | Session 缺少旧命名空间、当前命名空间、外来命名空间及错误存储类型；返回身份以请求的账号键为准，保留账号数据及终端字段；不接受外来命名空间，不回写解析后的身份，不改变 TTL |
| TestEngineInactiveCleanupChecksRefreshOwnership | 14 | 下线归属检查/终端整理 × 反向索引读取失败、刷新读取失败、反向索引类型错误、刷新内容损坏、刷新缺失、其他账号、其他访问 Token；无法确认归属时不清理刷新凭据，失败不改变候选列表；非错误的归属不匹配只移除本地陈旧条目，不落盘、不发事件 |
| TestEngineTimeoutSessionPersistenceFailure | 2 | 最后一个终端删除 Session 失败，以及保留其他终端时保存 Session 失败；此前已完成的超时标记与详情/活跃/刷新清理保留，原 Session 和其他凭据数据/TTL 不变；失败不发成功事件，后续自省仍返回不活跃，不恢复已失效凭据 |

**自省的无续期约定不等于完全只读。** 有效 Token 自省不会自动续期或刷新活跃时间；确认不活跃超时后，共用上下文校验会同步标记超时、清理凭据并更新 Session。清理是顺序操作：最后一步 Session 持久化失败时，Token 已经失效、刷新凭据已经清理，而存储中的 Session 可能保留陈旧终端记录。再次自省会直接读取失效标记，不自动补做该次 Session 写入；本批记录这一边界，不增加回滚或恢复已撤销凭据。

### 方法与测试依据

| 文件与方法组 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| auth_introspection.go：IntrospectToken、isTokenInactiveError | 2 | 既有 IntrospectionFullContract、IntrospectToken、IntrospectionInactiveBoundaries、校验后 TTL 读取前过期/外来体系测试；本批补全部主要依赖读取故障、角色 Provider 错误和正常无维护副作用 |
| internal_session.go：getSession、getTokenInfo、getTokenRecord、decodeStoredTokenRecord | 4 | 第 1 批 Session 查询边界、Token 映射/紧凑详情/Extra 测试及本批 Session 身份与自省矩阵；错误传播、命名空间、详情与映射身份一致性及按需加载 Extra 已核对 |
| internal_session.go：terminalMatchesTokenRecord、tokenRecordsMatchLifecycle、tokenRecordStillMatches | 3 | TerminalQueriesRejectStaleIdentity、TerminalIndexProtectsSameMetadataReuse、TokenWritesRejectLifecycleSwap、AccountCleanupPreservesReusedToken；终端索引及 AccessID 区分复用生命周期，旧记录保留兼容匹配，晚到操作不能处理替代凭据 |
| internal_session.go：loadTerminalCleanupRecord、inactiveTerminalCleanupAllowed | 2 | 既有自然过期、失效标记、外来凭据与刷新归属测试；本批补故障、错误类型、损坏与缺失刷新索引，未经确认不执行元数据清理 |
| internal_session.go：四个 checkLoginAndGetContext/TokenInfo 包装入口、checkLoginAndGetRecordContext、inspectLoginToken、inspectLoginTokenRecord | 7 | 第 3 批校验/维护、TokenWritesRejectLifecycleSwap、TimeoutRecheckPreservesCompletedActivityRefresh、TimeoutRecheckPropagatesCurrentState 及本批自省；仅按需求加载 Session/Extra，锁内重新检查超时及身份，维护在成功验证后且锁外提交 |
| internal_session.go：markActiveTimeoutLocked、pruneExpiredTerminals | 2 | ConfirmedTimeoutRetiresOnlyItsTerminal、DetachedTokenActiveTimeoutPersistsState、ScopedPruningCosts、PruningFailuresRetainIndex、PruningCopiesOnlyAfterRemoval 及本批后续写入故障；过期与主动下线区分刷新生命周期，维护终端顺序与归属，整理只形成候选 Session，由调用方保存 |
| internal_terminal.go：终端过滤、移除、查询、存在性及字符串集合辅助 | 13 | SessionCollectionHelpers、ScopedTerminalQueries、公开终端下线、权限变更及算法兼容测试；设备/具体设备范围正确，删除保留相对顺序，最新/最老基于列表顺序，字符串集合保持首次出现顺序及 nil/空列表语义 |

以上共 33 个函数。内部 Token 编解码、存储键、读写及 TTL 辅助在第 7 批单独审计，未因本批调用到它们就提前完成标记。

主要复用的测试位于 `internal/engine/`：

- `auth_introspection_validation_test.go`、`auth_refresh_test.go`、`manager_public_edge_test.go`、`manager_flow_extra_test.go`
- `auth_account_lock_test.go`、`auth_terminal_lifecycle_test.go`、`manager_session_review_test.go`、`manager_login_validation_test.go`、`session_timeout_recheck_test.go`
- `manager_pruning_cost_test.go`、`manager_pruning_copy_test.go`、`manager_login_cost_test.go`、`manager_memory_failure_paths_test.go`
- `manager_internal_test.go`、`manager_terminal_query_cost_test.go`、`auth_terminal_record_query_test.go`，以及前几批的测试补充。

### 剩余语句与限制

- **防御及空集合**：空生命周期记录、空终端 Token、锁内入口缺少预期身份、getSession 成功但返回 nil、空 Session 整理、未找到待删除 Token、空 Token 删除最新条目、空列表删除最老条目及无新增字符串，部分早返回未分别执行。公开路径和已有集合测试覆盖代表性语义，不宣称所有私有方法的非法输入均已验证。
- **再次读取的交错**：tokenRecordStillMatches 的读取错误/失效分支、markActiveTimeoutLocked 最后复核发现凭据已失效或已替换，以及未发生实际转换时的返回仍有未执行语句。已有跨账号、同值 Token 复用和超时后活跃刷新的可控交错测试，不等于覆盖所有外部进程调度。
- **详情解析及整理故障**：详情存储类型不兼容；整理中自然过期活跃元数据删除失败、失效标记完整元数据删除失败、部分非失效类解码错误、活跃异常下线/清理失败等仍有未执行语句。已验证主要读写失败与列表保持，本批不穷尽连续多故障。
- **部分清理与陈旧列表**：整理保留候选切片直到成功，但此前完成的存储清理不会回滚；超时 Session 写入失败的结果如上。不能把“候选列表没变”解读成“全部存储都没有变化”。
- **终端对象复制范围**：集合辅助主要复制终端值和切片结构，TerminalInfo 内的自定义嵌套对象不承诺递归深复制。顺序以持久化列表为准，不按调用方改写的 CreateTime 重新排序。

本批未发现需要修改业务实现的普通流程缺陷，仅补充测试和记录行为边界。

## 第 7 批：存储、Token 编解码与离线转换

新增 [storage_method_audit_test.go](../../internal/engine/storage_method_audit_test.go) 和 [migration_method_audit_test.go](../../internal/engine/migration_method_audit_test.go)，5 个顶层测试、37 个叶子场景。存储测试使用真实 Memory；转换测试只处理内存快照，不执行实际存储迁移。

| 测试 | 场景数 | 主要断言 |
| --- | ---: | --- |
| TestEngineOrdinaryStorageWrites | 13 | 隐藏可选能力后，更新保持原 TTL，持久化保留原始字节并取消过期，条件插入保留已有值或创建带 TTL 的新值；读取/写入失败及键缺失不改变原记录，不重建缺失键 |
| TestEngineMalformedStoredTypesKeepBasicChecksLean | 3 | 主映射、详情、Extra 分别存入不兼容类型；关闭活跃检查时 IsLogin 只读一次主映射、不调用 Codec，详情/Extra 损坏不影响基础准入；GetTokenInfo 返回类型错误且不读 Session，原数据与 TTL 不变 |
| TestEngineCredentialBatchDeleteFailure | 4 | 两个凭据的映射预读取、读取失败、删除失败及重试；读取失败前不删除，成功只删除对应的映射/详情/Extra 六个键，保留 Session 与无关凭据，无解码及事件 |
| TestEngineSnapshotConversionFailuresPreserveInput | 5 | Token Extra、刷新、封禁转换在第二次编码失败，以及 Token/封禁解码后取消；返回对应错误且不返回部分变更，输入 map 和字节内容不变 |
| TestEngineTokenSnapshotRejectsMalformedBoundaries | 12 | 空 Token 后缀、错误类型、损坏刷新/Session/活跃记录、被占用的详情/Extra 目标、无效反向索引和旧模式格式；拒绝转换，不返回部分变更、不改输入 |

### 方法与测试依据

| 文件与方法组 | 数量 | 审计依据与结论 |
| --- | ---: | --- |
| internal_keys.go：命名空间与各类存储键 | 14 | manager_namespace_cost_test.go、manager_foundation_review_test.go、查询转义测试和真实登录存储断言；默认/特殊字符命名空间、构建后的命名空间稳定性、账号/服务/设备键隔离 |
| internal_storage.go：序列化保存、条件插入、值更新、TTL、搜索及分页 | 17 | internal_storage_ttl_test.go、manager_internal_test.go、manager_shared_lifetime_test.go、manager_renewal_cost_test.go、manager_manual_activity_ttl_test.go 及本批普通存储矩阵；有限/永久/缺失语义、原子能力优先及普通回退、错误传播、不复活已消失键的代表性场景 |
| internal_token_mapping.go：身份映射与失效标记 | 7 | token_mapping_test.go、dynamic_activity_test.go 及本批类型检查；字符串/字节、状态标记、旧格式拒绝、特殊账号身份以及基础校验读取成本 |
| internal_token_record.go：紧凑详情、Extra、创建/保存/删除 | 8 | internal_token_record_test.go 及本批批量删除；截断/溢出/非法版本、按需读取 Extra、生命周期身份、候选碰撞清理、原始值续期与精确删除范围 |
| internal_token.go：状态、有效期、活跃策略、终端存活及封禁查询缓存 | 15 | dynamic_activity_test.go、auth_session_query_test.go、manager_terminal_query_cost_test.go、manager_session_review_test.go、manager_concurrency_review_test.go 及前几批下线/维护断言；Manager 与动态覆盖策略、终端归属、临时封禁与并发占位的区别、聚合读取复用 |
| token_migration.go：Token 快照升级及格式辅助 | 4 | token_migration_test.go 及本批转换失败矩阵；旧模式转换、身份/Extra/刷新绑定、重复执行、TTLSource、目标冲突和无部分结果 |
| disable_migration.go：封禁快照升级及键解析 | 2 | disable_migration_test.go 及本批编码/取消故障；账号/服务/设备/具体设备作用域、保留字转义、歧义拒绝、重复执行和输入保持 |

以上共 67 个函数。与前 6 批合计 355 个；没有仅因覆盖率达到 100% 就省略行为审计。

### 剩余语句与限制

- **普通存储回退**：更新、持久化及条件插入的多步回退不承诺跨进程事务性；本批验证顺序执行结果，不保证所有并发过期窗口。批量 Delete 故障夹具在调用底层删除前返回错误，不能据此推断任意后端的批量删除原子性。
- **存储辅助防御**：正数时长向上取整后仍小于等于零的保护、无限时长进入有限 Token 续期的早返回、searchValues 直接传播搜索错误仍有未执行语句；底层搜索错误和实际公开查询的代表性路径已有测试。
- **详情写入与状态清理故障**：prepareTokenRecord 自行编码 Extra 失败、saveTokenRecord 详情/主映射 Set 失败、空批量删除、保存失效标记后删除详情失败，部分分支未单独执行。已有登录预编码失败、凭据创建/碰撞及顺序清理失败测试，但不穷尽每一个写入位置的故障组合，也不承诺自动回滚。
- **内部终端边界**：状态 TTL 回退时未传入已知详情后的再次读取、空账号详情、外来 Session、Session 读取失败、聚合缓存的账号/设备错误短路仍有未执行语句。身份解析和公开查询已有代表性拒绝与错误断言，不逐一构造全部私有非法状态。
- **转换边界**：Token 转换后续阶段的取消检查、decodeMigrationValue 的不兼容类型、设备封禁携带非零级别仍有未执行语句；随机新身份反复碰撞未强制注入。输入保持仅针对支持的原始字符串/字节快照，不扩展为任意自定义对象深复制保证。
- **转换与实际迁移的区别**：本批验证内存转换结果与 TTLSource 引用，实际读取源库、保存目标库和沿用截止时间由 migration 模块负责；根模块回归包含该包测试，但没有执行外部数据迁移。

本批未发现需修改业务实现的普通流程缺陷，仅增加测试和审计记录。

## 执行记录与完成范围

新增定向测试通过后，根模块 `go test ./...` 连同 engine 覆盖采集通过；随后补强 TTL 不缩短的断言，3 个新增测试再次通过。代码仅增加测试，未修改业务实现。日志、原始 profile 和函数统计保存在被忽略的 `.gotestcache-engine-audit/`。

第 2 批完成后，6 个新增测试定向通过；最终根模块回归有 23 个含测试的包通过，engine 汇总语句覆盖为 92.4%。原始结果为 `login-retirement-final.log`、`login-retirement-final.out`、`login-retirement-functions.txt`。一次函数覆盖报告命令因遗漏本地 GOCACHE 配置无法读取默认缓存，设置仓库内 `.gocache` 后已成功生成；不使用失败命令的输出。CSV 保留前两次基线及 Session 批次数据，新增 `AfterLoginRetirementAudit` 列。

第 3 批定向测试通过后再次执行根模块回归，23 个含测试的包通过，engine 汇总语句覆盖为 93.0%。原始结果为 `maintenance-refresh-final.log`、`maintenance-refresh-final.out`、`maintenance-refresh-functions.txt`，CSV 新增 `AfterMaintenanceRefreshAudit` 列。编写时曾误用 Memory 未提供的可选 Update 方法，首次刷新定向测试编译失败；已改为保留 TTL 的 TTL/Set 测试夹具，之后定向和最终回归均通过。生产代码未改动。

第 4 批新增定向测试通过后，根模块回归有 23 个含测试的包通过，engine 汇总语句覆盖为 93.4%。原始结果为 `access-disable-final.log`、`access-disable-final.out`、`access-disable-functions.txt`，CSV 新增 `AfterAccessDisableAudit` 列。新增列表边界测试初次编译时误从基础 Storage 接口调用可选 Keys 方法，已改为通过 Memory 实例获取键；随后定向测试和最终回归均通过。生产代码未改动。

第 5 批新增定向测试及最终根模块回归均通过，23 个含测试的包通过，engine 汇总语句覆盖为 93.5%。原始结果为 `lifecycle-final.log`、`lifecycle-final.out`、`lifecycle-functions.txt`，CSV 新增 `AfterLifecycleAudit` 列。生产代码未改动。

第 6 批新增定向测试及最终根模块回归均通过，23 个含测试的包通过，engine 汇总语句覆盖为 93.7%。原始结果为 `context-final.log`、`context-final.out`、`context-functions.txt`，CSV 新增 `AfterContextAudit` 列。生产代码未改动。

本轮未执行独立框架模块、Redis 联机、race、SSO、性能基准或实际迁移；未安装软件或增加依赖。

第 7 批新增定向测试及最终根模块回归均通过，23 个含测试的包通过，engine 汇总语句覆盖为 94.2%。原始结果为 `final.log`、`final.out`、`final-functions.txt`，CSV 新增 `AfterStorageMigrationAudit` 列。生产代码未改动。

本轮逐方法审计完成：355 个具名函数/方法均有审计状态，226 个语句覆盖达到 100%，129 个为部分覆盖，无完全未执行函数。7 批共新增 35 个顶层测试、413 个叶子场景，覆盖代表性结果、持久化内容、TTL、调用成本、维护调度及事件，而非只断言调用成功。

这表示当前约定范围内的逐方法核对及 Memory 回归已完成，不表示所有方法的每一个条件组合已测试。未执行的防御分支、故障位置和并发边界按批次记录；Redis、race、独立框架模块与 SSO 不纳入本轮完成声明。后续根据实际变更或缺陷补充对应回归，无需为了达到 100% 语句覆盖率修改业务实现。
