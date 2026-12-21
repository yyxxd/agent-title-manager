# 会话登记和记录页接口

记录列表使用 `records.sessions.list`。它展示已登记的会话，也把旧命名事件和收件箱投影到同一个列表。各动作使用 `actions` 对应项的 `eventId` 访问现有入口。会话详情中的 `changes` 复用已有的改名历史，历史扫描本身不会生成改名事件。

## 列表范围

桌面默认选择 `conversations`，展示有命名记录、锁、真实失败或已核对的实时有效回合。剩余记录按是否来自历史扫描分到 `history`（历史补采）和 `observations`（临时观察）。这三组互斥。最近改名、需关注和已锁定是独立筛选。接口不传 `view` 或传入 `all` 时仍返回全部。视图只影响读取，不会把旧会话加入命名队列。

只有同 Agent、同原生 ID、同账户范围、当前绑定均已验证且唯一的原生记录和 Orca 或 Bot 记录才可合并。独立失败和冲突仍单列。合并后以宿主键为准，兼容原生详情键、来源筛选、会话 ID 和两个版本号的搜索。标题和操作仍须有同账户事件依据。收件箱只说明本账户收到过通知，不能单凭它关联同名会话的历史、模型调用、锁或操作。换绑后，详情只显示当前账户的绑定与历史。跨账户的旧锁独立保留。列表、读取解锁目标和解锁提交都核对当前绑定，解锁只清退本账户的待处理通知。

数据库版本 29 新增 `session_registry.manual_title`。可信扫描核验宿主手动来源和账户后才记入标题，历史手动锁也能在对话和已锁定中查到。旧库迁移时该列为空，等待后续核验。扫描不改写宿主标题。版本 30 记录可信 Pi 扫描核验过的账户目录摘要。同账户不同文件可展示旧绑定和锁。文件身份和写入授权仍逐个验证，缺失账户依据时不跨文件关联。

Orca 条件改名须有目标、版本、写入回执和独立回读。AGY 仅写 Orca，标记 `nativeStatus=not_synced`，主标题使用 `orcaTitle`，保留原生标题。已经确认成功的同一轮重复通知如果仅因写入保护而被跳过，不覆盖成功结果。失败和手动锁仍会展示。下一轮聊天保留同账户、同宿主、同代次的已提交回执及最近改名。当前轮没有同步证据时仍显示 `unobserved`。AGY 保留原生标题的改名记录使用 `side=orca`。

当另一轮因无法核实写入条件被拦截时，可选字段 `priorOrcaWrite=true` 表示同一有效绑定的上次 Orca 改名有提交回执和回读。它只解释历史，当前轮仍为 `protected` 和 `unobserved`，不能用于授权、重试或推断模型决定保留标题。

## 桌面调用

方法通过现有桌面 `Service.Call(method, JSON.stringify(params))` 调用。带 `At` 的数字时间字段是 Unix 毫秒，`0` 表示尚无时间证据。字符串字段若可空且标记为可选，则序列化时省略。API 返回的 ID 是不透明令牌。

| 方法 | 请求 | 返回 |
|---|---|---|
| `records.sessions.list` | `{limit?, agent?, entry?, sourceId?, state?, query?, view?, before?}` | `{items, total, attentionCount, next?}`。默认每页 50，允许 1–100。过滤条件取交集，支持大小写不敏感地搜索安全会话 ID、Agent、标题、版本、请求模型和实际模型。按 `(firstSeenAt, sessionKey)` 倒序，原样回传 `next` 为下一页的 `before`。更换筛选时清空游标。`total` 是筛选后的总数。`view` 支持 `conversations`、`changes`、`attention`、`locked`、`history`、`observations` 和 `all`。`attentionCount` 保留 Agent、入口、来源、状态和搜索筛选，在应用 view 与游标之前计算。 |
| `records.sessions.detail` | `{sessionKey}` | `{session, bindings, changes, attempts}`，`session` 与列表行结构相同。`attempts` 同时保留在 `session` 上供兼容使用。绑定按代次倒序，最多 100 项，`endedAt: null` 表示活跃。找不到会话返回调用错误。曾投影为旧 ID 的会话在有可信关联后，详情会解析到当前登记键。 |
| `records.sources.health` | `{}` | 源对象数组，包含 `sourceId, agent, entry, status, checkpointVersion, lastSuccessAt, lastFailureAt, consecutiveFailures, reason, nextRetryAt, alertKey, pending, oldestPendingAt`。尚未被观察或配置的源没有条目。 |
| `records.reconcile` | `{sourceId}` | `{requestId, sourceId, status, requestedAt, updatedAt, reason}`。同一来源已有排队或运行中的请求时返回原请求。 |
| `records.reconcile.status` | `{requestId}` | 同一请求的最新状态。状态为 `queued`、`running`、`completed` 或 `failed`。完整覆盖一轮才标为 `completed`；标题是否能写回或两端一致，继续查看会话的分端状态。 |

每行和详情的 `session` 都返回 `actions: [{kind,eventId}]`。UI 应使用各动作携带的 ID 调用旧桌面接口，`retry → sync.retry`、`rebind → sync.bind`、`adopt → sync.adopt`、`unlock → records.unlock`，请求体均为 `{id:eventId}`。行级 `eventId` 是代表事件，只用于展示依据。旧失败仍可有重试目标，即使随后有一次空的保留标题检查。旧录入的待确认标题以 `suggestedTitle` 显示。 `attempts` 是现有 Attempt 数组。 `sessionId` 仅提供可公开的会话 ID，`kind` 和 `identityName` 复用旧 Orca 名称缓存，有证据时才返回；未命中保留空值。 `orcaTitleOrigin` 是旧来源枚举。 `syncError` 只返回可展示的分类代码，不返回原始宿主错误。命名失败用 `failure: {code,length?,limit?}`，终态收件箱的安全诊断用 `inboxReason`。新的失败或保护收件箱状态只有同账户、当前代次和不早于已有命名事件时才覆盖发现状态；没有命名事件时仍可见。路径、原始错误和正文不会进入这些字段。

`entry` 的值为 `native`、`orca`、`bot`。`state` 表示发现和正文状态，可能为 `discovered`、`awaiting_content`、`ready`、`protected`、`cancelled`、`failed`、`format_error` 或 `identity_unverified`。标题资格从 `locked`、`protection` 和 `namingStatus` 展示，当前写入结果分别看 `nativeStatus` 和 `orcaStatus`。空的 `namingStatus` 表示尚无旧命名事件。 `nativeStatus` 可能为 `not_synced`、`unobserved`、`legacy_applied`、`claimed`、`readback_pending`、`confirmed`、`failed`、`invalidated`。`orcaStatus` 复用旧同步状态，缺少事件证据时为 `unobserved`。两侧状态各自展示。`verified` 表示当前登记快照由后端可信读取器确认，`generation` 为当前已验证的绑定代次或 0。旧记录的 `sourceId` 可能省略。

源健康状态为 `waiting`（尚无完整扫描）、`healthy`、`degraded`、`alert` 或 `disabled`。启用来源在第一次成功读之前即登记，重复失败也可告警。完成全轮覆盖后清除失败告警。桌面发出 `records:sources-changed` 时刷新源健康。常规 `records:changed` 用于刷新列表、详情、对账进度和源状态。源记录独立持久化，打开页面时主动查询一次。

登记与源异常的 `reason` 使用有限代码集合。空字符串表示尚无原因；其他值是 `source_unavailable`、`permission_denied`、`timeout`、`format_changed`、`identity_conflict`、`path_unverified`、`content_pending`、`cancelled`、`provider_failed`、`manual_lock`、`legacy_unverified`、`write_unconfirmed`、`backlog`、`ingress_failed`、`ingress_protected`。旧事件的 `protection` 和 `namingReason` 沿用旧枚举。

### 样例

```json
{"agent":"claude","entry":"native","state":"awaiting_content","limit":50}
```

```json
{
  "items": [{
    "sessionKey": "6NPM7NH5KFD4YF3CQ9Q63TAT5C",
    "firstSeenAt": 1797290104000,
    "lastSeenAt": 1797290104000,
    "agent": "claude",
    "entry": "native",
    "sourceId": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "historical": false,
    "generation": 0,
    "verified": false,
    "revision": "",
    "state": "awaiting_content",
    "reason": "content_pending",
    "title": "",
    "protection": "",
    "locked": false,
    "namingStatus": "",
    "namingReason": "",
    "nativeStatus": "unobserved",
    "orcaStatus": "unobserved",
    "actions": [],
    "attempts": []
  }],
  "total": 1,
  "attentionCount": 0
}
```

`records.sessions.detail` 用 `{"sessionKey":"6NPM7NH5KFD4YF3CQ9Q63TAT5C"}` 查询上述会话，返回 `session` 为以上条目，`bindings` 和 `changes` 均为 `[]`。现有历史的变更项包含 `id, from, title, source`，并可能包含 `at, found, side`。

```json
{
  "requestId": "5HGB7WRR5RJEOM4T32BVCXTJJT",
  "sourceId": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "status": "queued",
  "requestedAt": 1797290110000,
  "updatedAt": 1797290110000,
  "reason": ""
}
```

## 插件和来源扫描器

插件桥接 v1 的新增方法 `session.observe` 接受 `{agent, sessionId, sourceScope, revision?, state, reason?}`。返回 `{accepted:true}` 表示登记已持久化。桌面验证该 Agent 的插件已启用，丢弃额外字段；桥接可记录原生侧发现，不能授权写入、创建 Orca/Bot 归属或查询记录页。其账户摘要只能作为发现来源，当前身份证据取自可信扫描器或现有命名链路的同作用域验证。旧协议保留。

可信扫描器从 `SessionSourceCheckpoint` 读游标和版本。逐页调用 `ObserveSessions` 在同一事务提交登记与新游标；报告失败时仅推进尝试版本，保留数据游标及失败状态。重放旧版本返回 `ErrRegistrationStale`。初次扫描的历史批次标 `Historical=true`，不会覆盖更早进入引擎的实时发现。换绑仅接收可信扫描器核验过的同账户身份，使用 `PreviousGeneration` 比对并保留历史。`CheckSessionBinding` 验证当前代次、作用域、原生 ID、回合、锁 epoch 及旧绑定保护；它给后续写入流程使用，宿主命令仍须接受自身的写前校验。现有写入策略沿用。

来源扫描器使用 `ClaimSessionReconcile` 和 `FinishSessionReconcile` 消费本来源队列。重启后旧运行项恢复为排队。API 排队请求不会调用宿主、写标题或改变锁。

## 按端核对的写入能力

本阶段只核查仓库及公开协议。真实宿主未启动。

| 端 | 已看到的写入方式 | 残余竞态和下一步可验证的替代 |
|---|---|---|
| Codex | 官方 App Server 给出 `thread/name/set`。现有调用传 `threadId`、`name`，ATM 已验证候选和最新回合。 | 当前调用与独立的用户客户端可能并发。后续用隔离版本的生成 schema 检查版本前提字段，再测试宿主能否将比较与写入串行于同一线程状态。参考 [Codex App Server](https://developers.openai.com/codex/app-server)。 |
| Claude | 官方 Hook `sessionTitle` 由宿主应用，语义等同于 `/rename`。现有插件在 Hook 返回前验证候选，独立观察者读回。 | Hook 返回到宿主应用间仍可能有竞争。后续验证目标版本是否承诺在提示处理和重命名间串行，或是否有带版本的 SDK 命令。参考 [Claude Code hooks](https://code.claude.com/docs/en/hooks)。 |
| Pi | 扩展提供 `pi.setSessionName(name)`，现有扩展在写前复核本进程的 session/leaf。 | 扩展只知道当前进程的分支，多进程打开同一文件仍须验证。后续检查宿主的单会话写事务或写入所有者协议。参考 [Pi extensions](https://github.com/earendil-works/pi-mono/blob/main/packages/coding-agent/docs/extensions.md)。 |
| AGY | 适配器使用 `GetConversation`、`UpdateConversation` 和独立回读。Orca 静态启动协议将执行账户与 app-data 槽分别传入，写入使用当前验证的标题根。 | 已核对的 API 只传会话 ID 与标题。读取和更新之间仍可有外部写入，文件原子替换也未涵盖宿主内存的版本比较。真实宿主的写入和双端读回留待隔离验收。参考 [Antigravity 文档](https://antigravity.google/docs)。 |
| Orca、Bot | 仓库使用 `chat rename` 或 `terminal rename`，Bot 按具体话题的已核验 Orca 绑定处理。当前命令只有目标和标题，前置有最新归属、基准和 ATM 写许可检查，后置有读回。 | 暂未核验正式条件写接口。后续检查目标版本的 CLI/IPC 是否支持 expected version 或宿主内的比较并改名；能验证宿主串行化时再评估适用范围。第一阶段沿用原自动同步政策。 |

## 启动、对账与分端恢复

- 桌面启动时并行建立来源循环。受支持插件只上报原生会话，发现会唤醒对账；配置有效的来源定期分页，即使入口没有产生 Hook 也会补登记。首次启用时间、分页版本、失败状态和手动请求落库。每次完整覆盖后回到起点，补扫跨过游标才出现的条目。失败重放推进尝试版本，原分页位置保留。恢复意图由同一来源和最新文件/回合证据控制，重启留租约，后台重试有退避。
- AGY 独立 CLI 和 Desktop 从受控 `brain` 检查。本地 Orca ACP 根据可信 domain 记录的原始 sessionId 推导槽位，绑定当前 profile、执行账户和最终原生 handle。同盘使用 `<profile>/agy-sessions/<slot>`，跨盘使用 `<geminiDir>/sessions/<slot>`。正文文件和标题根各自核验。分块格式超限或损坏会标为异常。遇到旧 ACP 布局时只检查当前账户可证明的根。静态证据和脱敏测试向量见 [Orca 1.4.310 协议样本](../internal/orcasync/testdata/README.md)。 在同一可信执行账户内，全部完整稿优先于普通稿，单文件优先于同根分块。已提供的账户字段冲突时保留待核验状态，正文半写或格式损坏时拒绝退到旧副本。
- Codex 独立端扫描 `sessions` 和 `archived_sessions`，仅重放启用后完成且 App Server 读回版本仍匹配的活动回合；归档只登记。Orca Codex 观察器能从本地 journal 定位完成版本，无原生回执时尝试同账户 App Server 补收。新原生回执仍由 Orca 观察器按核验结果补绑定和同步，普通项目及 Bot 使用各自已有的写入门槛。
- Claude 从核验过的 `projects/<project>/<session>.jsonl` 补登记，使用可信最终答复恢复事件，写回需要下一次合法原生 Hook。Pi 从当前 sessions 下的 UUID 文件补收，并在可证明的完整分支中恢复候选；写回由当前扩展确认 idle、leaf 和当前标题后完成。Orca 的 Claude/Pi 补收必须重新核验详细记录、账户/文件、唯一会话和 Bot 归属。Orca terminal 依赖域记录或原生插件能够提供并验证的映射，尚未通过真实宿主的覆盖验收。
- 已登记 Orca 目的地的原生和 Orca 写许可会核对当前原生 ID、账户范围及历史手动锁。旧代次和当前明确不可信目标不会继续写。现有宿主无原子条件写时，仍可能在最后读取与宿主命令之间出现宿主侧竞态；运行时沿用已授权的旧自动同步策略。

记录的可选字符串 `recoveryStatus` 表示某个已登记回合的恢复进度。常见状态包括 `queued`、`delivery_retry`、`delivery_failed`、`awaiting_native_host`、`native_readback_pending`、`orca_readback_pending`、`orca_failed` 及 `completed`。收件箱接收后处于 `queued`。恢复与同回合同作用域的普通 Hook 共用收件箱条目。写入前复核绑定和用户保护。只有原生回执确认并完成所需的独立 Orca 回读才标记 `completed`。写入已开始但回执丢失时，系统保留待确认状态并阻止后台盲重写。Claude 等原生 Hook，Pi 等已加载扩展的活动会话空闲领取。

## 入口与验证证据

| Agent | 独立入口 | Orca 和 Bot 入口 | 已回放 |
|---|---|---|---|
| AGY | CLI 和 Desktop 的 Hook 及原生正文扫描 | ACP domain 最终 handle、可信账户和推导槽位。Bot 还核对会话归属 | 脱敏 SQLite domain、同盘与跨盘路径、邻槽同 ID、迟到和半写、多根回退、数字分块、旧标题根写入阻断 |
| Codex | Hook 重试和原生 `sessions` 扫描，历史归档只登记 | Orca journal 补首个完成回合，按同账户 App Server 回读。Bot 走相同的安全绑定检查 | 首次事件遗漏、回执丢失重提、持久收件箱重启及双端夹具回读 |
| Claude | Hook 与 `projects` 增量发现。候选由安全的原生 Hook 领取 | 域记录的 `claude-sdk` handle 与 scoped transcript，Bot 分账 | 脱敏实际 handle、历史截止线、终态失败与取消、Hook 领取及原生独立回执 |
| Pi | 原生 sessions 增量发现，活动扩展空闲时领取 | 域记录的 `jsonl-rpc` handle 以会话文件路径为标识。校验账户根、文件名和 header ID，Bot 核对归属 | 脱敏真实路径、账户不匹配、大于 5 MiB 的会话、分支重核和迟到候选 |

持久交付测试驱动真实 SQLite 和引擎，使用独立的本地标题夹具分别执行原生和 Orca 写入、许可及回读。测试包含普通 Hook 和恢复任务合并、转发失败重启、重复请求、两端回执异常以及手动锁和换绑保护。真实宿主写能力及 Bot 入口的端到端行为仍需在独立 profile 验收。

## 隔离回放命令

```powershell
pwsh -NoProfile -File ./tests/acceptance/run-isolated.ps1 -Suite all
```

若依赖已在本机 Go 代理缓存，用 `-DependencyProxy` 指定该只读 `file:` URI；依赖解包和构建仍落入新建的隔离目录。`all` 串行执行 `go test -count=1 ./...`、`go vet ./...`、全部 `plugins/tests/*.test.mjs`、`node plugins/check-static.mjs`、`node scripts/check-architecture.mjs`。预检为测试创建空白 HOME、各 Agent 根、Orca 目录和 ATM 配置，拒绝缺失 override 或重解析点，用独立 ATM 命名管道执行测试 nonce 往返，同时验证相邻 profile 无法命中该管道。测试调用只有 Go/Node 和 fixture，Orca CLI 参数指向专用目录中明确不存在的可执行文件。实机 `ATM_TEST_*` 开关由环境白名单排除。另核对了内部用例中对 HOME/配置的覆盖位置均为 fixture，IPC 测试使用显式测试 scope 或隔离 `ATM_DATA_DIR` 派生 scope。该命令验证离线 fixture 边界；没有连接真实 Orca 或 Agent。

第一阶段在基线 `113f73b82a6044eb15ead365100b4880a74505ac` 上完成隔离预检、定向失败回放、`go test -count=1 ./internal/engine ./internal/ipc ./internal/desktop`、同范围 `go vet` 以及 `node scripts/check-architecture.mjs`。回放包含首次覆盖期间的新登记、失败页的版本检查与重启续跑、历史与实时观测重叠、v24 升级、旧锁跨代次、新旧账户同 ID、IPC 能力限制和对账去重。测试退出后隔离缓存已清理。

第二、三阶段在同一基线上补充了 Windows 实际启动所用调度器的 fixture 测试、四种原生格式无正文到完成的回放、AGY 账户和正文目录错位、跨 slot 假同 ID、旧代次写前拒绝、恢复租约跨重启和 UI 序列化契约。Node 回放用替身核对四端完成数据各进入一次恢复回调，切换到历史截止线后四端均没有额外宿主调用。真实 Orca terminal/Bot 分布、目标版本产生的 AGY 账户字段、宿主原子写能力以及两端实际读回仍需另行验收。

最终 `-Suite all` 通过隔离预检、全量 Go 测试和 Go vet、插件静态检查及架构检查。Node 测试共 83 项，80 通过，3 项需要真实宿主的 smoke 按预检配置跳过。修改前端的同树工作保持原状；隔离测试缓存已清理。
