# Go / Sa-Token 分模块架构与性能复核

日期：2026-11-28。

阅读提示：第 1—13 节保留初始对比依据；实施记录见第 14 节，首批状态见第 15 节，最新补充与集中复检结论见第 16 节。

本报告按登录、登出、认证、续期、Session、设备、权限、封禁的顺序，对照本地源码，补充刷新凭据、HTTP、事件与存储层。目标是确定下一轮值得实施的改动，不直接修改运行时代码。

## 1. 对照基线与结论

- Go：`G:/code/go/my_project/dtoken-go` 当前工作树，包含尚未提交的改动；HEAD 为 `9b904d7`。**实际比较对象是工作树，不是仅比较这个提交。**
- Java：`G:/code/java/git_project/Sa-Token`，HEAD 为 `832b6517`，检查时工作树干净。本文结论只对应此本地版本，不泛指所有 Sa-Token 版本和插件。
- 不涉及 SSO；没有运行 Go/Java 测试、构建、基准或连接 Redis。
- 旧的 `performance-review_zh.md` 是更早阶段的分析，不能把其中“基础校验读取完整 Token”“登录无条件清理全部设备”等描述套用到当前代码。

**结论：当前总体分层可以保留。基础认证已经吸收 Java 的核心优化；下一阶段应以局部读写收敛为主，存储格式调整按收益选择，而不是再次整体推翻引擎。**

最值得推进的事项：

1. 修复一处下线分支遗漏删除 Token 详情键的问题。
2. 复用同一次只读操作已经取得的 Token 信息，减少重复读取。
3. 评估 Memory 对已有 `UpdateStorage` 的实现条件，减少保留 TTL 更新的回退操作；当前底层库存在截止时间限制，不能直接包装 Replace。
4. 活跃时间没有变化时不重复写入；共享登录仅调整未变化记录的 TTL。
5. 登录时复用已经编码好的 Token Extra。
6. 若在线设备查询确实是高频操作，再设计直接绑定生命周期的终端存储记录，减少逐终端读取详情。

下面的“次数”指逻辑存储调用，不等同于端到端网络往返或实测性能。后台任务、错误分支、事件监听器、自定义 Storage/Provider 的额外工作必须单独计算。

## 2. 当前存储布局：已经不再把完整 Token 放在主键

省略命名空间编码后的键前缀：

| 键 | 当前值 | 使用场景 |
| --- | --- | --- |
| `token:<token>` | `dtm:2:<AccessID>\n<LoginID>`，或撤销映射、失效标记 | 基础登录校验、身份定位 |
| `token-detail:<AccessID>` | `dtk:2:` 紧凑固定字段 | 设备信息、刷新、续期策略、完整上下文 |
| `token-extra:<AccessID>` | Codec 编码的 Extra | 获取完整信息、复制登录扩展数据 |
| `active:<token>` | 时间戳，或 `时间戳,覆盖时长` | 不活跃超时判断及更新 |
| `renew:<token>` | 带 TTL 的续期间隔标记 | 限制绝对有效期续期频率 |
| `session:<loginID>` | Codec 编码的 Session | 终端索引、账号数据、默认角色权限 |
| 刷新凭据键及反向索引 | 刷新对象、Access Token 到刷新凭据的关联 | 轮换、注销联动 |

源码：`internal/engine/internal_token_mapping.go:24`、`internal_token_record.go:19`、`internal_keys.go`。

主记录使用字符串前缀检查与一次分隔；详情使用固定字段编码，**也属于编码/解码，但不是 JSON 对象反序列化**；Session、Extra、刷新对象等仍通过可替换 Codec 处理。

当前 Redis 适配器 `storage/redis/storage.go:166` 返回的是 `string`，不是固定返回 `[]byte`。引擎也兼容自定义存储返回 `[]byte`。

Java 的普通 StpLogic 主记录是 Token → LoginID/异常标记，不存在与本项目完全对应的强制 `token-detail` 模型；其 Account-Session 与可选 Token-Session 也不是本项目的 TokenInfo/Extra 的直接对应物。不能把两边的键逐个视为同一种对象。

## 3. 登录与并发控制

### 当前方法与 Java 对照

Go：`auth_login.go:74 loginWithOptionsInternal`、`internal_concurrency.go:14 handleConcurrency`、`:252 getTokenAndShare`。

Java：`StpLogic.createLoginSession:488`、`distUsableToken:542`、`logoutByMaxLoginCount:1066`。

| 环节 | Go 当前实现 | Java 当前实现 | 判断 |
| --- | --- | --- | --- |
| 参数与限制 | 检查单次策略、动态活跃开关、账号/设备封禁、扩展可编码性 | 检查参数，按策略分配/共享 Token | Go 做了更多约束，不能直接比较总调用数 |
| 账号写协调 | 同一 Manager 按 LoginID 加锁 | 这些 StpLogic 方法主要顺序调用 DAO | Go 锁解决本实例读改写，值得保留 |
| 共享 Token | 从最新终端向前找，验证存活及生命周期 | 从 Session 设备列表取得末尾 Token | Go 不复活陈旧/错位 Token 的约定应保留 |
| 并发数量 | 接近上限或顶替时才做有作用域的清理 | 依据 Session 终端列表处理上限；拒绝新登录分支另查 Token 有效性 | Go 已取消无条件全量清理 |
| Session 保存 | 清理、追加合并到最终保存；共享且列表不变时不重写 | `addTerminal`、`removeTerminal` 各自调用 `update()` | Go 批量修改边界更适合远程存储 |
| Token 发布 | 详情/扩展先保存，主键优先 `SetIfAbsent` | 唯一性检查后保存 Token→ID | 不应删掉当前碰撞保护来减少一次访问 |

### 还可以做什么

**A. 复用 Token Extra 的预编码结果。**

`auth_login.go:135` 已对 `opts.Extra` 编码做预检查；之后 `prepareTokenRecord:108` 经 `saveToStorage` 再编码一次。大 Extra 会产生可避免的重复编码和缓冲分配。

建议在本次登录内部保存预编码字节，最终写入 Token Extra 时直接复用。不要把这个临时结果扩展成公开接口，也不要做跨请求缓存。必须保持编码失败发生在顶替旧登录之前。TerminalExtra 最终属于整个 Session，不能把它的独立预编码字节直接当作 Session 编码拼接；自定义 Codec 下尤其如此。

**B. 共享登录的固定元数据不变时只更新 TTL。**

`getTokenAndShare:305` 调用 `saveTokenRecord` 重写未改变的主记录与详情；可研究复用 `setStoredLifetime`，保留 Session 延期、活跃刷新、Extra 延期及事件。

收益主要是减少编码与发送值的字节量，**不保证减少命令数**。缺失键不能被悄悄重建；永久键的 `Persist` 在某些适配器上还会额外查询。有限 TTL 与永久 TTL 要分别评估。

**C. 不急于删掉登录前的 Exists。**

目前先检查候选冲突，再执行会淘汰旧登录的并发处理，最后用 `SetIfAbsent` 发布。两次检查位置不同。删前者可能造成“候选冲突，却已经踢掉旧登录”；删后者会削弱并发碰撞防护。

## 4. 登出、踢下线、顶替

Go：`auth_logout.go:16 Logout`、`:397 logoutTerminalsIf`、`:645 processTerminalsIf`。

Java：`StpLogic._logoutByTokenValue:785`、`_logout:968`、`_removeTerminal:1032`。

Go 已做到：按作用域选终端、核对 Token 归属、批量删除部分关联键、最后一次保存/删除 Session、锁外发事件。Java 的循环调用 `session.removeTerminal` 会触发多次 Session 更新；不建议照搬这一点。

### 必须修复：下线不可用终端时遗漏详情键

位置：`auth_logout.go:733` 的 `else if info.record != nil` 分支。

该分支删除 Token 主键与可选 Extra，**没有删除 `token-detail:<AccessID>`**。后续 `cleanTokenMetadata` 只清活跃、续期和刷新关联，不删除详情。

一个不依赖存储故障的触发路径：

1. 登录 Token 的绝对有效期为永久，启用有限不活跃超时，关闭自动绝对续期。
2. 该终端已经不活跃超时，但尚未经过认证入口的超时清理。
3. 调用 `KickoutByLoginID` 或对应设备范围操作。
4. 记录仍可加载；结构性存活检查判定已超时，因此走“删除不可用映射”分支。
5. 主键和 Session 条目被清理，详情永久保留且失去正常查询入口。

这是**源码可确定的清理遗漏，尚未运行复现测试**；有限 TTL 时只是延迟回收，永久 TTL 时会持续积累。修复应利用已经核对的 `info.record.AccessID` 把详情键纳入同次删除，不增加 Get，不改变原有事件判定。

### 读操作复用必须按锁边界区分

直接 Logout 会先捕获生命周期，再在账号锁内重新核对。锁前与锁后的读取不是全部冗余，不能简单删去；同一锁内已经核对的记录可以继续传给后续清理，避免再次沿主键读取详情。

## 5. IsLogin、CheckLogin、GetLoginID

Go：`internal_login_check.go:11 checkLogin`、`:38 checkLoginActivity`。

Java：`StpLogic.getLoginId:1126`、`getLoginIdDefaultNull:1197`、`getLoginIdNotHandle:1302`。

当前 Go 的成功路径：

```text
Get 主记录
  → 识别异常标记 / 撤销状态
  → 提取 LoginID、AccessID
  → Manager 配置决定是否读活跃记录
  → 如需，读取一次活跃记录并判断
  → 预留/提交可选维护任务
  → 返回 bool / error / LoginID
```

| 情况 | 判定本身的读取 | 是否读 Token 详情 / Session / Extra |
| --- | --- | --- |
| 不检查活跃 | 1 次 Get | 否 |
| 检查全局或动态活跃策略 | 主记录 1 次 + 活跃 1 次 | 否 |
| 主记录已失效 | 主记录 1 次后提前返回 | 否 |

这张表**不包含维护任务与池拒绝后的同步回退**。默认启用自动续期时，系统整体并不是每次请求只做一次存储操作。

Java 在无活跃检查时也是主记录读取与状态判断；动态活跃检查则不总是只多一次 Get：本地版本 `getTokenActiveTimeoutByToken` 先读最后活跃时间，再通过 `getTokenUseActiveTimeoutOrGlobalConfig` 读取同一键中的覆盖时长。Go 已把两者合并解析。

不要再把完整 TokenInfo 搬回主记录。也不建议对任意非空值直接放行：当前结构检查负责拒绝未知格式，AccessID 则保护异步任务不操作同值 Token 的下一次登录。

## 6. 活跃更新与绝对有效期续期

Go：`internal_maintenance.go:202 prepareLoginMaintenance`、`:244 runLoginMaintenance`、`:379 refreshLoginActivityLocked`；`auth_login.go:793 renewTokenAndSessionLocked`。

Java：`StpLogic.checkActiveTimeoutByConfig:1760`、`updateLastActiveToNow:1707`、`renewTimeout:2012`。

### 首先分清两种“续期”

- Java 这里的自动续签更新的是最后活跃时间；注释明确不是延长 Token 的绝对 timeout。`getLoginIdDefaultNull` 路径也不等同于会执行自动活跃更新的 `getLoginId` 路径。
- Go 会按自己的策略异步延长 Token 绝对有效期，还更新详情/Extra/Session 的生命周期；活跃更新是另一项工作。
- Java 的请求级标记减少同一请求中的重复活跃检查；它不是全局 Token 有效性缓存。

当前 Go 的异步任务会核对代次、账号锁和 Token 生命周期；未到续期条件时只做必要活跃更新。活跃时间使用请求时间，不能改用任务执行时间，否则积压任务会凭空延长在线时间。

### 推荐：相同活跃时间不重复写

`refreshLoginActivityLocked` 已取得 `storedAt`，`writeLoginActivityLocked:43` 仍执行更新。同一秒内多个先后完成的任务可能写入相同值；现有任务合并主要覆盖任务尚未完成时的并发请求。

可以在**没有 TTL 变更、策略未改变、存储时间不早于待写时间**时跳过写入。仍要完成代次记账，并处理期间合并进来的更新时刻。实际续期的分支即使时间相同也可能需要延长活跃键 TTL，不能一起跳过。

### 可后置：减少无须续期时的后台检查

当前 `isAutoRenewDue:312` 会查询 Token TTL，再按配置查续期间隔键。串行请求之间可能重复创建任务并做同样的 TTL 查询。将工作放到后台降低了前台等待，**没有自动降低存储总负载**。

可先量化任务数量与 TTL 查询次数，再决定是否保存短期的“下次维护检查时间”。这个提示只能跳过可选维护检查，不能跳过 Token 有效性校验；必须有容量边界，并说明人工改 TTL 后提示可能滞后的行为。不建议现在直接加一个长期本地 Token 缓存。

### 必须保留的边界

- 池不可用时，当前可能同步回退更新活跃；不能宣称所有维护必定发生在返回之后。
- 本地 pending activity 只对同一 Manager 可见，另一进程仍看到已持久化时间。异步更新的跨节点可见性需要测试和说明，Java 的当前同步更新路径没有同样的排队窗口。
- 跨实例时间写入的严格单调性属于可选并发增强，不能用引入全局分布式锁的方式默认解决。

## 7. Session 与设备索引

Go：`internal_session.go:16 getSession`、`:403 pruneExpiredTerminals`、`auth_session.go:177 GetTerminalListByLoginID`、`:460 filterTokens`、`:496 countAliveTokens`。

Java：`SaSession.getTerminalListByDeviceType:283`、`addTerminal:333`、`removeTerminal:351`、`update:411`；`StpLogic.getTerminalListByLoginId:2406`。

### Java 并没有免掉 Session 序列化

本地 RedisTemplate 实现继承 `SaTokenDaoByObjectFollowString`：

```text
Session get/update
  → getObject/updateObject
  → serializer.stringToObject/objectToString
  → Redis 字符串读写
```

使用 JSON serializer 时就是整对象 JSON 编解码。Java 默认内存 DAO 可直接保存对象，不能把这种成本拿来代表 Redis。

Go 的 Session 包含终端、Data、Roles、Permissions。读取一个 Data 字段或默认权限列表，仍需解码整个 Session；真实变更时重写整个对象。这个问题两边都可能存在。

### 快照与在线校验已经分开

- Go `GetTerminalListByLoginID` 返回记录快照，不逐个验证。
- `GetTokenValueListByLoginID` 等提供 `checkAlive` 参数；在线计数会验证存活。
- Java 上述列表方法主要筛选 Session 记录，Token 的自然到期不会自动更新嵌套数组。
- Go 普通基础校验也不扫描整个设备列表；登录只在必要作用域清理，显式登出会移除匹配条目，检测到不活跃超时可走清理流程。

因此，短寿命手机 Token 过期后，在长寿命 Session 中留下一个记录，属于当前允许的懒清理现象。不限并发且持续追加终端的长寿命 Session 可能积累历史条目；“采用懒清理”不等于“永远不需要回收策略”。

### 当前最有价值的架构候选：终端直接保存生命周期身份

现在每个待验证终端通常需要：

```text
Get 主记录 → Get 详情 → 比较账号/设备/创建时间/序号
                          → 按需检查封禁与活跃
```

原因是 Session 终端没有 AccessID，只能通过详情中的 TerminalIndex 等字段核对新旧生命周期。源码：`internal_token.go:200`、`internal_session.go:125`。

若将内部终端记录直接绑定 AccessID，可以考虑：

```text
Get 主记录 → 比较 Session 中的 AccessID 和账号
            → 按需检查封禁与活跃
```

对 N 个有效候选，理论上可消除 N 次详情 Get 和固定字段解码；仍有 Session 读取、主记录读取、按需活跃/封禁检查。不是把整个在线查询变成一次 Get。

这是**需要设计和迁移的候选，不是无条件等价替换**：

- 终端条目会多存一个生命周期 ID，空间换读取次数。
- 目前详情损坏或缺失会使严格存活检查失败；改成只信主记录与 Session 后，此行为会改变。
- 必须明确 Session 的设备信息是否可以直接用于封禁判断；不能忽略当前元数据不一致检查的约定。
- 不在公开返回类型中暴露内部身份也可以，但引入私有存储结构应有足够收益。
- 旧 Session 无 AccessID 时，使用离线迁移或明确的旧格式回退；新数据不能长期双份保存多套等价身份。
- Terminal Index 可继续作为显示/排序序号，不宜用账号内序号替代全生命周期随机身份。

建议在确认在线查询是实际热点后，作为一个完整大模块实施。

### 字段与拆分建议

| 字段/数据 | 建议 | 原因 |
| --- | --- | --- |
| `TerminalInfo.LoginID` | 可在未来内部存储格式中省略，对外返回时从 Session 补齐 | 所有终端共享账号；Java Terminal 不重复保存它，但当前 Go 归属检查使用了此字段 |
| Token 主记录 `AccessID` | 保留 | 防止同值 Token 的旧任务、旧索引影响新生命周期 |
| Token 详情 `Timeout` | 保留 | TTL 是剩余时间，不能反推登录时的原始续期周期 |
| Token 详情 `ActiveTimeout` | 暂保留 | 刷新、共享登录及信息返回仍会使用；不是基础校验重复读取 |
| 详情 `AuthType/LoginID/AccessID` | 暂保留；格式升级时一起评估 | 有重复但也承担归属检查，删除不能凭“键里已有”直接决定 |
| Session Data、Terminal Extra | 避免放大对象；暂不默认拆键 | 拆分可减少部分读写字节，也增加 TTL、清理、读取拼装和迁移成本 |
| Roles/Permissions | 高频复杂权限优先走已有 Provider | 无须为了每个业务都拆 Session 格式 |

`pruneExpiredTerminals` 即使最终无删除也会构建候选切片，可以在首次发现删除时才分配/复制。它是局部内存优化，优先级低于减少远程读取。

## 8. 权限、角色与 HTTP 组合校验

Go：`auth_access.go:28 loadPermissions`、`:53 loadRoles`、`internal_access_check.go:11 CheckTokenAccess`、`auth_permission.go:475`、`auth_role.go`。

Java：`StpInterface`，`StpLogic.getPermissionList:2207`、`getRoleList:2069`、`checkPermissionAnd:2282`。

Java 主要把权限数据交给应用的 `StpInterface`；接口文档明确框架不默认缓存这些数据。Go 已有对应的 AccessProvider，并增加 Session 回退；Provider 返回 nil 与空列表的含义不同，必须保留。

当前 Go HTTP 组合检查一次解析主体，权限和角色共享懒加载 Session，并保留权限优先短路；新增/移除权限没有实际变化时不写回。这些优化不需要再做一遍。

仍有两个边界：

1. 带权限的 Token 检查会读详情，为 Provider 和事件提供 Device/DeviceID；Java 的基础权限接口只需要账号与登录体系。这不是简单删除一个 Get 就能保持所有接口行为。
2. 在一个请求里分别调用多个独立 API，仍可能重复读取。优先使用已有组合入口。若以后加入请求级复用，缓存必须绑定 Manager、Token、生命周期、检查范围，并考虑本请求的注销/权限修改失效；不能只放一个全请求通用的“已校验”布尔值。

默认匹配算法已用 `strings.Cut` 避免通配符逐段 Split；多个需求仍可能是 O(已有权限数 × 需求数)。Java 的列表匹配也不天然提供更优复杂度。

大量精确权限可考虑一次调用内构造集合，但自定义 Matcher 可能有不同语义，不能统一用 map 替换。默认小列表不值得无条件建集合；先用数据规模与分配基准决定阈值。

## 9. 封禁与设备限制

Go：`auth_disable.go:17 Disable`、`:457 loadDisableMarker`、`:960 checkAccountDisableState`；`internal_disable.go:13 retireDisabledTerminals`。

Java：`StpLogic.disableLevel:2736`、`getDisableLevel:2833`、`checkDisableLevel:2802`。

Java 的标准封禁键保存等级字符串；读取不到时还可以询问 StpInterface。Go 封禁记录带时间、原因、归属和作用域，命中时需要 Codec 解码。

但**未封禁的常见路径是 Get 返回 nil，Go 不会继续解码**。将封禁对象改为轻量格式，主要减少命中、封禁管理和大原因文本的成本，并不会让普通未封禁登录少一次 Get。

可选方案是单键紧凑记录：头部保存版本/作用域身份/等级，尾部保存原因等详情，检查只解析必要字段。先不拆成“每个封禁两三个键”，以免新增生命周期维护超过收益；详情查询仍应保留时间与原因。

另一个重要语义差异：Java 的 `disableLevel` 主要写限制标记，不自动完成 Go `Disable` 的全账号凭据废弃与 Session 删除。Go 较贵是因为同时做了更多生命周期工作。改为账号版本号统一失效会给每次认证增加账号版本检查或缓存一致性要求，不能同时声称保持当前一读认证和即时全账号撤销。

## 10. 刷新凭据及独立能力

### 引擎 RefreshToken

Go：`auth_refresh.go:163 RefreshToken`、`:480 consumeRefreshToken`。

当前顺序包括：读取刷新对象确定账号、锁内重新读取、检查配置和封禁、检查原访问生命周期、消费刷新凭据、发新凭据并下线旧凭据。普通 Storage 复用锁内对象；AtomicStorage 校验实际 GetAndDelete 返回值。

Java 普通 StpLogic 不提供与此完全相同的流程；应对比 OAuth2 模块，而不能拿 Token→ID 的基础校验成本来比较刷新。

Java `SaOAuth2DataGenerateDefaultImpl.refreshAccessToken:122` 读取刷新对象，根据客户端策略发新凭据；`SaOAuth2Dao.getRefreshToken` 同样走对象读取。其轮换/旧凭据保留策略与 Go 不同，不能据此删除 Go 的消费保护。

刷新对象保存 Extra、TerminalExtra 和原始时长，是为了访问 Token、Session 已自然到期后仍能重建登录。只让刷新对象引用已经可能过期的详情，会破坏这个正常场景。

优先保留现有设计；真有大扩展刷新热点时再研究独立长寿命扩展存储，或复用完全一致的原始编码，不能不核对 GetAndDelete 返回值就复用旧对象。

### OAuth2 / Ticket / ShortKey / Nonce

这些模块本轮补充检查了主要校验/消费存储路径，并非逐项协议合规审计。

| 模块 | 当前观察 | 建议 |
| --- | --- | --- |
| OAuth2 | `ValidateAccessToken:584` 调用完整信息读取；仍有 Codec 解码；生成时同一对象编码一次写访问和刷新两个键 | 这是潜在的另一处轻量校验候选，但校验完整性、scope 信息和撤销联动要一并设计；Java OAuth2 DAO 也读取对象，并非天然免解码 |
| Ticket | Validate 要检查状态及约束；Consume 先校验，再原子消费并检查实际载荷，保留已消费状态 | 不能直接改为 Exists 或盲目先删除；错误约束不得耗掉别人的有效凭据 |
| ShortKey | 还有 pending/confirmed/consumed 状态，通常本身就需要载荷 | 不应强行复用登录 Token 的布尔快路径 |
| Nonce | `VerifyAndConsume` 已直接调用 AtomicStorage.GetAndDelete，不经过 Codec；IsValid 使用 Exists | 已经足够短；其公开契约明确要求原子能力，应保留 |

Java `SaTempTemplate` 是临时 Token→value 的类似能力，不等同于本项目 Ticket/ShortKey 状态机；不能拿它的简单读取当作完全等价实现。这里没有借用 SSO Ticket 作为比较对象。

## 11. 存储、事件和架构边界

### 存储

- Redis 已支持 `SET XX KEEPTTL`、PEXPIRE、PERSIST、GETDEL/SETNX 等已有扩展；Java RedisTemplate 本地版本也用 `SET XX KEEPTTL`。没有必要为同一种能力再造接口。
- **Memory 尚未实现 `UpdateStorage`**：`storage/memory/storage.go` 的接口声明及方法中均无 Update。引擎 `internal_storage.go:204` 因此走 TTL + Set 回退。
- Memory.Update 是候选：要求在同一存储写锁内验证存在，保留原绝对截止时间并更新值；过期/缺失返回 ErrKeyNotFound，不复活旧键。实现后可减少调用与重复加锁。
- **依赖限制已核对：当前 go-cache v2.1.0 的 Replace 经内部 set 用 `time.Now().Add(d)` 重算截止时间，没有直接保留原截止时间的公开更新方法。** 简单 GetWithExpiration + Replace 仍有时间偏移，不能宣称严格满足 UpdateStorage 契约。应先评估能否以小改动实现；若要改造整个缓存数据模型，先保留当前明确的普通存储回退，不为这一个优化重写存储或引入新依赖。
- Memory 外层写锁用于复合原子操作；不能因底层 go-cache 线程安全就直接移除。锁分片应在并发基准证实瓶颈后考虑。
- 大量终端远程读取可考虑可选批量 Get/pipeline；普通 Storage 保留循环回退。当前接口尚无此能力，不能假设已存在，也不能为了批量化无条件读取所有本可短路的项。
- 搜索是扫描后分页，不是索引分页；管理功能可接受，不能用于高频在线人数统计。Java Redis 搜索也会扫描收集再分页。

### 事件

Go 已有无观察需求时提前返回、不可变监听器列表、异步池和锁外分发。Java `SaTokenEventCenter.doLogin/doLogout` 主要同步遍历监听器。

Go 事件的快照复制与任务管理提供了不同保证，不是照搬同步循环就能无损加速。权限校验等入口在 `NeedsDispatch` 检查前仍可能构造 Extra map；可在测出分配成本后做很小的懒构造优化，优先级低。

### 架构本身

继续保留：

- 根包门面/注册表负责选择认证体系；engine 负责认证生命周期。
- 内部 Builder 负责装配，contract 负责扩展边界。
- HTTP 依赖共享检查与能力契约；独立能力不回灌 engine。
- 同一 Manager 的账号写锁与异步任务代次，分别处理账号读改写和旧任务。
- 存储多键操作按顺序完成，适合处用可选原子能力，不强制自定义存储支持事务/Lua/分布式锁。

Java 的 StpLogic 多键流程也不能据此认定是事务。使用线程安全 Map、单条 Redis 原子命令或本地锁，都不等于整个账号生命周期跨节点线性一致。对同账号跨节点并发的严格要求应单独选择方案，不把这种增强混入每个普通认证请求。

## 12. 建议实施顺序与验收

优先级是实施顺序，不是安全漏洞分级；只有第一项是本报告确认的必要正确性修复。

| 顺序 | 改动 | 范围 | 预期收益 | 验收重点 |
| --- | --- | --- | --- | --- |
| 1 | 删除不可用终端时清掉详情键 | 下线分支 | 避免永久详情泄漏 | 永久 Token + 不活跃超时 + 账号/设备 Kickout、Replace；详情/Extra 清理、事件不变 |
| 2 | Memory.Update 可行性验证 | 存储模块 | 若满足契约，可减少 TTL+Set 回退 | 先解决 go-cache 重算截止时间的限制；缺失不创建、永久不变、并发语义；无法小改则后置 |
| 3 | 同次只读操作复用 Token 记录 | 终端详情等查询 | 减少主键/详情重复 Get | 数据错误、活动超时、生命周期替换仍正确；成本计数下降 |
| 4 | 相同活跃值跳过更新 | 后台维护 | 减少高频同秒写 | 新时间不能丢；代次与合并正确；TTL 续期分支不漏更新；池回退保持行为 |
| 5 | Token Extra 预编码复用 | 登录 | 减少大 Extra 编码和分配 | 不可编码输入不顶替旧登录；自定义 Codec；nil 与空 map |
| 6 | 共享登录只调未变化记录 TTL | 登录共享 | 减少重写字节和固定字段编码 | 缺失键、永久 TTL、Session 较长 TTL、Extra、活跃覆盖、事件 |
| 7 | 终端绑定 AccessID 的存储设计 | Session/设备/清理/迁移 | 候选逐项少读一次详情 | 先确定严格存活语义；旧格式、Token 同值复用、刷新、懒删除、禁用策略 |
| 8 | 封禁紧凑格式、OAuth2 轻量验证 | 两个独立模块 | 减少命中路径对象解码 | 先证明热点；保留原因/等级/归属/撤销语义；明确格式升级 |
| 9 | Session 拆分、批量读取、维护提示缓存 | 按基准选择 | 大对象/大账号的潜在收益 | 同时计量读取数、写入数、字节、内存、失效与迁移成本 |

第 3 项的明确入口示例：`GetTerminalInfoByToken:237` 先 `getTokenRecord`，随后 `checkLoginAndGetContextWithOptions` → `inspectLoginToken:324` 再读一次主键及详情。没有账号写锁边界的正常只读路径，可围绕已存在的 `inspectLoginTokenRecord` 收敛。不能把这个结论机械套到锁内重新验证、消费或下线流程。

第一轮建议实施 1、3—6，不更改主存储布局；第 2 项先做可行性验证。第 7 项单独作为可评审的大模块；8—9 根据实际负载决定。无需同时引入所有候选优化。

### 验证方案

在取得执行授权后的实现阶段：

1. 先加必要回归断言，再改实现；用存储计数确认收益，不仅看方法返回值。
2. 保留基础校验成本约定：无活跃 1 个主记录读取，有活跃再读 1 个活跃记录，不因 Extra/设备数量变大而增加详情读取。
3. 保留现有动态活跃、任务代次、共享登录、Session 写次数、终端查询和下线成本测试。
4. Memory 基准按设备数、Extra 大小、活跃/自动续期配置、池拒绝/积压分组。前台校验与后台维护分开计量，并记录整个请求生命周期的总操作数。
5. Redis 另测真实命令数、字节量与往返耗时；Memory 更快不能直接证明远程存储更快。
6. 涉及异步和并发修改时，在具备 CGO/C 编译器的环境执行 race；不将缺少 race 结果写成已通过。

可复用的现有测试入口：`TestLoginCheckSeparatesValidationAndMaintenance`、`TestDynamicActivityPolicyMatrix`、`TestManagerLoginConsolidatesSessionWrites`、`TestManagerSharedLoginLeavesUnchangedSessionUnwritten`、`TestManagerScopedTerminalQueries`、`TestManagerRetirementCosts`、`TestCheckReusesValidatedIdentity`。

## 13. 初始对比阶段完成范围

已完成所列核心模块主要调用链与存储实现的静态对照，并补充独立能力的关键验证/消费路径；不是所有公开 API 的逐方法正确性证明，也不是性能测量或 OAuth2 协议合规审计。

初始对比阶段仅新增这份报告，当时未修改现有未提交代码；没有运行测试、构建、基准、Redis 操作或迁移。后续实现应以当前工作树再次核对方法位置和已有改动。

## 14. 后续实施记录

### 第一部分：批量下线的详情清理（2026-11-28）

- 已修改 `processTerminalsIf`：不可用凭据的删除分支复用 `applyLogoutModeToToken(..., LogoutModeLogout)`，同次删除主键、详情和可选 Extra。使用已经核对的 AccessID，不新增存储读取，也不增加删除调用。
- 新增 `auth_inactive_retirement_test.go`：覆盖 Kickout/Replace、账号/设备类型/具体设备、带/不带 Extra 共 12 个场景。使用永久 Token 与回拨活跃时间构造问题，检查详情、刷新关联及活跃元数据清理，保留范围外终端，保持事件及重复调用语义，并断言主记录/详情各读一次、不读取 Extra。
- 本部分已做格式化与静态复检；未执行测试、构建或性能基准。原报告第 4 节保留为修复前的问题依据，不代表该分支仍未修改。
- 下一部分优先收敛同一次只读查询的重复 Token 读取；Memory.Update 仍先保留为可行性评估，不直接包装 go-cache.Replace。

### 第二部分：终端详情查询复用校验记录（2026-11-28）

- 内部共用校验抽出 `checkLoginAndGetRecordContext`，返回已校验的 `tokenRecord`；原 `checkLoginAndGetContextWithOptions` 保留 TokenInfo 返回形式，作为兼容内部调用方的薄包装。
- `GetTerminalInfoByToken` 直接使用同次校验返回的记录匹配终端，不再先行加载一次凭据。正常路径主记录/详情读取由各 2 次减少为各 1 次，Session 仍 1 次，不读取 Token Extra；启用活跃检测时仍读取活跃记录。
- 超时清理仍在账号锁内重新加载并比较生命周期。复核发现活跃已恢复时使用最新记录与 Session；发现同值 Token 已被新登录复用时拒绝旧查询，不清理新凭据。没有引入跨请求缓存，没有减少写操作入口的锁内复核。
- 新增 `auth_terminal_record_query_test.go`：6 个读取成本/错误场景，以及确认超时、活跃恢复、同值 Token 新生命周期 3 个复核场景。原有终端归属、动态活跃、超时复核测试继续适用。
- 本部分已做格式化和静态复检；未执行测试、构建或性能基准。上述次数为调用链预期，并由新增测试断言，尚未获得本轮运行结果。
- 下一部分可处理相同活跃时间的重复写入，保留任务代次、合并和 TTL 续期行为。

### 第三部分：跳过已覆盖请求的活跃写入（2026-11-28）

- `refreshLoginActivityLocked` 在读取并验证主映射和活跃记录后，复用 `finishLoginMaintenanceActiveWrite` 判断存储时间是否已覆盖最新待处理请求；覆盖时原子结束任务，不编码活跃值、不调用 Update，也不执行普通存储的 TTL + Set 回退。
- 不增加存储读取、配置或缓存。同秒请求和较旧排队请求均可省去重复写入；有更新的合并请求时继续原有写入循环，完成后的新请求可登记新任务。成功续期分支不走此跳过逻辑，仍更新活跃记录 TTL。
- 新增 `manager_activity_write_test.go`：排队/拒绝/无池、全局/动态策略、时间相同/存储更晚/存储更早，共 18 个组合；另覆盖写入期间合并新请求、时间不变仍续期和原生 Update 零调用。已有并发合并测试先设置较早活跃时间，让阻塞写入确定发生，不再依赖登录与校验跨秒。
- 已同步中英文自动续期设计文档。本部分仅格式化和静态复检，未执行测试、构建、race 或性能基准；前面文档保留的既往测试结果不涵盖本部分新增改动。
- 下一部分可复用登录时 Token Extra 的预编码结果，减少重复编码，同时保留无效输入在顶替旧登录前报错的顺序。

### 第四部分：登录复用 Token Extra 编码结果（2026-11-28）

- `loginWithOptionsInternal` 保留 Token Extra 的预检编码字节，经过 `persistLoginToken`、`createTokenRecord` 传给 `prepareTokenRecord` 直接写入。非 nil Token Extra 的独立编码由 2 次减少到 1 次；不改变主映射、详情、Extra、Session 的保存顺序及错误分类。
- 临时结果仅属于本次调用，不加入公共选项或持久化结构。预检后复制字节，避免自定义 Codec 后续编码复用缓冲区造成覆盖；省去重复遍历和编码，但不能据此声称已测得总分配量下降。未传预编码结果的内部保存仍通过原 Codec 编码。
- nil Extra 仍不创建扩展键，空 map 仍创建；显式传入空编码字节不等同于省略预编码参数。TerminalExtra 保留提前校验及完整 Session 编码。刷新签发/轮换复用登录优化，完整刷新记录仍需单独编码。
- 新增 `manager_login_extra_encoding_test.go`，覆盖 nil/空/非空 Extra、终端扩展、共享策略、自定义格式与缓冲复用、刷新轮换、空编码结果以及 Extra/详情/主键写入失败清理。既有冲突清理测试增加预编码分支；无效终端扩展测试增加先成功编码 Token Extra 的情形，继续验证旧登录与事件不受影响。
- 中英文认证指南已同步；本部分完成 gofmt 和静态复检，未运行测试、构建、race 或基准，编码次数由调用链及新增断言说明，尚无本轮执行结果。
- 下一部分可优化共享登录：固定元数据未变化时只调整 TTL，核对有限/永久有效期、Extra 延期、活跃策略及缺失键行为。

### 第五部分：共享登录只调整未变化凭据的有效期（2026-11-28）

- `getTokenAndShare` 不再调用 `saveTokenRecord` 重写主映射和详情，改为复用 `setStoredLifetime` 分别调整详情及主键有效期，再复用 `renewTokenExtra` 调整扩展有效期。原 Token 的身份、创建时间、终端索引、超时及活跃策略不变。
- 有限期使用 Expire；永久有效期优先使用 Persist。普通存储永久化仍以原值 Get + Set(0) 回退，不解码或重新编码，也不提供跨操作原子性。主要收益是减少值重写与固定字段编码，不宣称存储命令数或总耗时一定下降。
- 保留先延长 Session、再维护凭据、取消旧维护任务、刷新节流及活跃标记、最后发布共享登录事件的顺序。Session 不缩短已有更长或永久 TTL；活跃记录保留原登录覆盖策略。操作发现缺失键时返回错误，不用已读取的旧凭据重建该键；多键中先完成的 TTL 修改不回滚。
- 新增 `manager_shared_lifetime_test.go`：12 个原值/有效期/操作计数场景，覆盖原 Token 时长、短/长/永久 Session、启用/禁用动态活跃策略及普通/原生永久化；另有 12 个校验后主键、详情、Extra、Session 消失的场景，检查不重建、不发布成功事件。现有旧任务取消、终端归属及共享超限清理测试继续适用。
- 已同步中英文认证指南。本部分完成 gofmt、差异检查与调用链静态复检；未执行测试、构建、race 或基准。
- 首批计划中的详情清理、查询去重、活跃写入去重、Extra 编码复用及共享登录延期已完成代码调整。Memory.Update 仍因依赖的截止时间语义后置；终端直接绑定 AccessID、存储格式变化及其他候选优化尚未实施，需要单独评估兼容与实际收益。

### 第六部分：按需构建终端清理列表（2026-11-28）

- 再次核对终端绑定 AccessID 的候选后，保留其独立评估状态：仅凭主映射和 Session 判断存活会改变详情缺失/损坏时的现有行为，并涉及旧 Session 兼容。当前未修改该存储结构或减少严格校验所需的详情读取。
- 实施第 7 节的局部内存优化：`pruneExpiredTerminals` 不再边检查边无条件构建候选切片。首次确定删除时复制已保留的前缀，之后只追加保留条目；没有删除则不构建候选列表。使用独立切片，避免原地压缩在后续错误时破坏原内存列表。
- 保留全部七类删除分支、作用域过滤、原条目顺序、自然过期与刷新凭据的区别、不活跃超时事件及最终由登录入口保存 Session 的顺序。此前已完成的存储清理仍不回滚；此改动不是跨键事务增强。
- 新增 `manager_pruning_copy_test.go`：10 个首/中/尾删除、连续/全部删除、作用域外保留、删除前后读取失败等场景；另用分配断言隔离存储成本，要求无匹配作用域时不分配候选列表。已有多状态清理成本测试继续适用。
- 已同步中英文 Session/终端指南，完成 gofmt 与静态复检；未执行测试、分配断言、构建或性能基准。此项减少临时切片分配，不宣称降低 Redis 请求数。

### 第七部分：并发控制直接筛选与维护剩余计数（2026-11-28）

- `handleConcurrency` 的拒绝新登录分支不再先复制指定设备的终端列表；`hasActiveTerminal` 复用原列表反向遍历，按可选的精确设备类型过滤。省略筛选与显式空设备类型保持区别，仍在第一个占用名额的终端处短路，读取错误仍返回。
- 设备范围超限淘汰在 `cleanConcurrencyScope` 后统计一次剩余名额；每次 `removeOldestTerminalInfoAndToken` 成功移除一个条目后递减，不再为下一轮条件判断重新扫描整份 Session。账号范围原有 O(1) 长度判断不变。
- 保留最旧终端优先、逐项生命周期复核、下线完成后移除索引、部分失败时保存此前完成的移除及原事件顺序。这不是将整个淘汰流程改成单次遍历；查找最旧条目和切片移除仍有原有开销，也不减少存储校验次数。
- 新增 `manager_concurrency_scan_test.go`：8 个普通/空设备范围的反向短路、自然过期及读取错误场景；1 个候选列表分配断言；6 个三种下线模式成功/中途失败的公开登录场景，检查保留范围外终端、事件顺序及 Session 单次写入。
- 已同步中英文 Session/终端文档；仅完成格式化与静态复检，未执行测试、分配断言、构建或性能基准。

### 集中收尾：普通与共享超限淘汰合并（2026-11-28）

- `handleConcurrency` 与 `enforceSharedLoginLimit` 共用 `retireOverflowTerminals`。普通登录按「当前数量 − 上限 + 1」腾出新名额；共享登录按「当前数量 − 上限」淘汰，并跳过当前复用 Token。不增加公开 API、配置或存储字段。
- 淘汰按旧到新逐项调用原 `retireConcurrencyTerminal`，保留生命周期归属检查和原下线模式。普通设备淘汰不再反复查找最旧条目、移动切片；共享淘汰不再复制作用域候选列表、逐项搜索 Token 后移除。移除交错条目时列表压缩为一次线性处理；账号范围仅移除前缀时仍直接截取切片，不新增尾部复制。存储操作仍按候选逐项进行，不能据此称整个登录只有 O(N) 或减少 Redis 请求。
- 中途失败保留失败条目与未处理尾部，仅移除此前成功处理的索引，沿用调用方的 Session 保存及锁外事件发布。发现 Token 已属于另一生命周期时仅移除旧索引，不清理新凭据或发布旧终端事件。移除后释放切片中废弃位置的引用。
- 删除因合并而不再使用的 `removeOldestTerminalInfoAndToken`。保留其他已有终端工具，不扩展为无关代码清理。
- 补充 18 个公开共享登录场景：账号/设备范围、三种下线模式、成功/首项失败/后续失败，验证中间共享终端、保留顺序、历史计数、Session 写次数与事件顺序。另补充 3 个同值 Token 生命周期已变化的场景，验证旧索引清理不破坏新凭据。既有普通超限、批量下线、Session 合并保存与成本测试继续适用。
- 已同步中英文 Session/终端指南；完成触及 Go 文件的 gofmt 和静态调用链、差异检查。未执行新增或既有测试、构建、race、Memory 基准、Redis 操作及迁移，不能将本节作为运行通过或性能测量结果。

## 15. 当前实施状态与收尾边界

本节是当前状态；前面的代码行号、成本和问题描述以初始对比时的源码为背景，具体改动见第 14 节。

| 类别 | 当前状态 | 后续要求 |
| --- | --- | --- |
| 已确认的详情残留问题 | 已修改批量下线删除路径，补充回归测试 | 执行相关回归 |
| 终端详情查询、活跃写入、Extra 编码、共享 TTL | 首批局部优化已实施，保留生命周期与可插拔组件语义 | 执行功能及操作计数断言 |
| 终端懒清理与并发控制 | 按需分配清理列表、直接筛选、统一批量超限淘汰已实施 | 执行部分失败、事件、生命周期保护和分配断言 |
| Memory.Update | 暂缓：现有 go-cache 公共接口无法直接保证原绝对截止时间不变 | 不以近似 TTL 实现冒充契约；无需为了本轮重写 Memory |
| 终端 AccessID、OAuth2 轻量记录、封禁格式、Session 拆分及批量读取 | 保留为候选，未作为本轮必改项 | 有实际负载证据后单独设计兼容与迁移 |
| 执行验收 | 待执行 | 经授权执行非 SSO 回归及成本断言，再根据环境进行 race 和基准；历史测试结果不覆盖本批未提交改动 |

本批实现阶段可以转入验证，不应为了增加优化项继续改动存储格式。静态检查不能证明所有方法正确，也不能替代实际性能测量；SSO 始终不在本次范围内。

## 16. 权限事件补充优化及集中静态复检

### 最后一项不涉及存储升级的局部优化

- `auth_permission.go`、`auth_role.go` 及 `internal_access_check.go` 的 18 处校验事件参数构造前复用现有 `event.Manager.NeedsDispatch`。无事件管理器、事件被禁用或无观察需求时，不再构造 Extra map 或装箱权限/角色列表。
- 判定仍使用已有事件契约：专用/通配监听器、过滤器、统计、非空日志均会保留事件。权限匹配、Provider 调用、Session 回退、错误返回以及组合校验的权限优先短路顺序均未修改。实际投递仍走原有快照与调度，不缓存观察状态，不引入事件构建器或新的公共接口。
- 这是第 11 节低优先级候选的局部实施。源码可以确认无人观察时跳过参数构造，但未测量整体分配量或耗时；有观察需求时会多一次前置状态检查，实际收益应分别测量启用和禁用观察的场景，不宣称普遍提速。
- 新增 `access_event_admission_test.go`：权限/角色 × LoginID/Token × 8 种观察状态，共 32 个子场景，每个调用 6 种公开 Has/Check 入口。断言允许/拒绝结果、排队数、过滤器/监听器收到的身份与参数、统计，以及输入列表后续变更不影响异步快照。原有 Provider 错误、HTTP 组合读取成本与短路测试继续适用。
- 已同步中英文权限指南。以上测试尚未执行；仅完成触及 Go 文件的格式化和静态差异检查。

### 集中复检范围与结论

| 模块 | 静态核对重点 | 本次结论 |
| --- | --- | --- |
| 登录与超限 | 预检 Extra、共享 TTL、普通/共享淘汰、部分失败保存及锁外事件 | 保留此前优化；没有进一步改写存储布局 |
| 基础校验与维护 | 轻量主映射、可选活跃记录、任务代次、同值 Token 复用、续期与活跃的区别 | 基础路径仍不加载完整详情/Session；不能把后台操作计入一次 Get 的承诺 |
| 下线与 Session | 详情/Extra 清理、终端归属、懒清理列表、详情查询复用 | 保留归属复核与既定错误行为；不因减少读取而省略详情完整性检查 |
| 权限与 HTTP | Provider nil/空值差异、共享 Session、权限优先短路、请求 Manager 解析 | 仅前移事件参数构造条件，未改权限算法或新增请求缓存 |
| 刷新凭据 | 锁内复核、动态策略校验先于消费、原子返回值再验证、旧生命周期清理 | 保留消费与生命周期保护，未因去重而删除锁边界上的重读 |
| Nonce/Ticket/ShortKey/OAuth2 | 原子消费、约束检查、实际消费载荷、有效性与撤销 | 关键验证/消费路径未发现本轮必须另改的确定问题；不等于完整协议审计 |
| 存储与注册表 | TTL 保持、缺失键、普通存储回退、命名空间解析及关闭边界 | 保留可选能力与本地生命周期协调，不增加强制事务或分布式锁 |

**本报告中已选定、无需存储格式升级的实现项已完成代码与文档收尾。** 未发现需要继续拆成多轮实施的确定遗漏。Memory.Update、终端 AccessID、封禁/OAuth2 紧凑记录、Session 拆分/批量读取、维护提示缓存及权限集合阈值仍是有条件候选，不应标记为“已实现”或“永远无需优化”。

尚未完成的是执行验收：本次未运行项目测试、构建、race、性能基准或 Redis 操作。静态复检不保证每一种方法或所有并发时序正确；取得执行授权后，先运行新增及既有非 SSO 回归与操作计数断言，再根据失败结果修复，根据基准结果决定是否启动候选结构改造。SSO 不在本次范围。
