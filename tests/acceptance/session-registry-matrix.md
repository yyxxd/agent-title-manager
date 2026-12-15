# 会话登记验收矩阵

## 已准备的入口

`run-isolated.ps1 -Suite registry` 运行 `TestRegistryReplaySourceToDurableQueue`。原生目录扫描器、Orca SQLite 读取器、Bot 归属查询、桌面调度、ATM 命名管道、SQLite 收件箱、模型工作队列和 Orca 写入许可使用应用代码。输入文件和 domain 行使用合成数据，模型以回环 HTTP 提供固定决策。宿主进件、标题物理写入和 Orca 绑定应答由测试夹具提供。标题分别写入两个文件，从写入后重新打开的文件回读。

### 12 个入口共同执行的故障回放

`TestRegistryReplaySourceToDurableQueue/<agent>/<entry>` 的每个子用例都检查以下步骤。入口名依次取 `antigravity`、`codex`、`claude`、`pi` 和 `native`、`orca`、`bot`。

| 断言 | native 四项 | Orca 四项 | Bot 四项 |
|---|---|---|---|
| 首次 Hook 缺失及正文迟到 | 原生扫描登记待正文和完成状态。完成后仍无收件箱写入，接着由测试恢复端提交 | 域扫描登记待正文和完成状态，恢复端随后到达 | 同 Orca，另从本地 Bot 所有权表验证入口 |
| 重复、转发失败和重启 | 同一恢复请求重复提交，转发失败后在同一测试进程内关停桌面服务及引擎。重新打开同一个 ATM SQLite 与同一专用管道，由真实收件箱泵重试 | 同 native | 同 native |
| 原生端已写但确认丢失 | 新领取只返回待回读，记录页为 `native_readback_pending`。再次提交同一确认后完成 | 同 native，确认前 Orca 标题仍为初始值 | 同 Orca |
| Orca 端单独故障 | 无 Orca 绑定或写入。夹具 Orca 标题保持初始值 | 首次 Orca 写回被夹具阻断，原生已确认；只重试 Orca，再独立读回 | 同 Orca |
| 手动改名 | 改动原生夹具，领取接口拒绝新写，记录页锁定且标题保持用户值 | 同 native。额外通过 domain 用户命名来源观察到 `protected` | 同 Orca |
| 原生 ID 更换 | 原生 ID 是独立入口的会话主键。新增另一原生 ID 时登记两个独立会话，原记录依然锁定 | 同一 Orca ID 换原生 ID。缺前驱先报身份冲突；前驱补齐后产生第 2 代，旧代有结束时间，旧写入凭据拒绝 | 同 Orca，同时保留 Bot 归属和历史锁 |
| 格式变化告警 | 损坏完整 JSONL 行后，记录页 attention 中出现 `format_error / format_changed`，收件箱为空 | domain schemaVersion 变化触发同样告警 | 同样告警留在 Bot 入口 |
| 两轮可见与写入次数 | 第一轮 `applied/completed`，第二轮 `kept/kept`。两轮共有两个收件箱条目和一次已回读的原生写 | 同 native，另断言 Orca 只发生一次物理标题写入并独立回读 | 同 Orca |

| Agent | 独立入口失败及取消 | Orca 和 Bot 失败及取消 |
|---|---|---|
| AGY | `ERROR_MESSAGE` 显示失败。原生 JSONL 尚未证实有确定取消信号，故使用缺少终止正文的新输入验证 `awaiting_content`，未产生提交 | 域记录的 `failure` 和 `cancellation` 各自可见 |
| Codex | rollout 的 `event_msg/error` 与 `turn_aborted` 各自可见 | 域记录的 `failure` 和 `cancellation` 各自可见 |
| Claude | 助手记录的 `isApiErrorMessage: true` 和用户中断记录的 `interruptedByCancel: true` 各自可见。仅有中断文案时保持 `awaiting_content` | 域记录的 `failure` 和 `cancellation` 各自可见 |
| Pi | 消息的 `stopReason: error` 与 `aborted` 各自可见 | 域记录的 `failure` 和 `cancellation` 各自可见 |

另在 12 项共用流程注入恢复读取器回报格式异常。已登记会话保持原版本，却仍进入 attention，原因和恢复状态均可查询。

Claude 原生字段由已安装 2.1.337 的静态二进制核验，SHA-256 为 `22c67de30d21ccd540329b9c81d045f023338be79ebfce700be8656bae44a9a`。内置助手 API 错误转换设置 `isApiErrorMessage`，中断用户消息的构造和字段传递包含 `interruptedByCancel`。夹具只用了这些字段和脱敏内容。旧版或未提供明确布尔值的中断留在待正文。Bot 格式异常按同一 SQLite 归属表路由。

| 故障或缺失 | 回归用例 | 信号边界 |
|---|---|---|
| AGY 同原生 ID 邻槽、旧正文根、延迟完整正文、半写与格式错误 | `TestRegistryACPDomainFallbackDoesNotAuthorizeOldTitleRoot`、`TestRegistryACPDomainCrossVolumeUsesLaunchAccountSlot`、`TestRegistryWireReadsRedactedOrca14310AndFencesAccount`、`AGY chunked transcript follows numeric order and rejects incomplete segments` | 脱敏协议、真实 SQLite 和文件夹具。跨盘为路径算例 |
| Codex 首次 Hook 未到与 Orca journal 补收 | 原生补收 `registry recovery routes completed native fixtures and excludes pre-cutover work for all four agents`，journal 补收用 `TestCodexSettlementsGiveEachConversationItsOwnLatestNativeTurn`、`TestCodexRecoveryRequiresNativeAckAndLiveIdentity`、`TestSettlementPageWrapAmbiguityAndDeadline` | 原生恢复脚本使用实际格式和替身 adapter，journal 使用 SQLite 夹具。实际宿主 Hook 未启用 |
| Claude 和 Pi 历史、截止线及 Pi 大 JSONL | `registry recovery routes completed native fixtures and excludes pre-cutover work for all four agents` | 实际恢复脚本、合成记录和替身 adapter，Pi 超过 5 MiB |
| 重启恢复、丢原生或 Orca 回执、重复写保护 | `TestRegistryRecoveredInboxAndTwoIndependentReadbacks`、`TestRegistrationRecoveryLeaseSurvivesRestartAndRejectsStaleWork` | 持久 SQLite、引擎和独立文件夹具 |
| 用户锁、代次换绑及旧失败覆盖 | `TestRegistrationFenceRequiresCurrentVerifiedGenerationRevisionAndLockEpoch`、`TestRegistryOrcaWriteFenceStopsRetiredNativeTarget`、`TestRegistryTerminalInboxIsScopedTimedAndVisibleWithoutEvents` | SQLite 引擎层 |
| 同一来源启动、手动与故障再扫描 | `TestRegistrySchedulerRunsAtStartupAndConsumesManualRequest`、`TestSessionSourceAlertAndReconcileSurviveRestart` | 调度与持久状态。上表四端回放使用真实源读取器 |

## 宿主与隔离

`run-isolated.ps1` 清空继承环境并按白名单设置临时 HOME、APPDATA、LOCALAPPDATA、各 Agent 及 ATM 根。启动测试前核验所有目录及重解析点，Orca CLI 指向明确不存在的文件，验证新 ATM scope 的 nonce 往返和相邻 scope 无法连接。模型只进入测试自身的回环服务器。该预检适用于下表允许的 fixture 或模块路径。

| 宿主 | 已核对的方式 | 当前准入和证据 |
|---|---|---|
| Pi 1.2.0 | `-Suite pi-native -PiSessionModule <明确安装模块绝对路径> -PiModuleSHA256 <预先核验的摘要>`。直接导入官方 `dist/core/session-manager.js`，用明确 cwd 与 sessionDir 创建 v3 会话 | 已实测仓库 Pi 扩展对官方 SessionManager 的两次领取、一次授权和持久写、一次确认，以及独立 reopen。扩展上下文与候选 RPC 是夹具。完整 CLI 的 Windows 启动会执行 `cleanupWindowsSelfUpdateQuarantine(getPackageDir())`，本轮使用模块以避开安装目录写入。已核对模块 SHA-256 为 `046b6a1109ac3f0ed893bb85bf0648709362fa926a5da75761216cf2fcf9d926` |
| Codex 0.177.4 | 官方 app-server 支持 `--listen stdio://`，本地可调用 `thread/start`、`thread/name/set`、`thread/read`。`cli_auth_credentials_store="file"` 的实现将账户凭据根定在 CODEX_HOME | Windows 启动也从 Known Folder ProgramData 读取系统配置，并可从 HKLM 管理策略选择 requirements。设置环境变量 PROGRAMDATA 无法重定向 Known Folder。官方源码的 managed-config 隔离 hook 仅在 debug 构建有效。缺少已核验的当前二进制本地策略隔离证据，因此本轮未启动。可用匹配版本的隔离自测构建或能隔离 Known Folder 与策略的执行环境。 [App Server 源码](https://github.com/openai/codex/blob/rust-v0.177.4/codex-rs/app-server/src/main.rs) · [Windows 配置加载](https://github.com/openai/codex/blob/rust-v0.177.4/codex-rs/config/src/loader/mod.rs) |
| Claude Code 2.1.337 | 仓库 `claude-native.test.mjs` 可使用本地回环 SSE、一次性假凭据、明确配置目录与 Hook。官方 SDK `renameSession` 提供本地改名入口 | `--bare` 与 `--setting-sources` 的文档证明可缩小用户及项目发现范围，尚无证据证明当前安装版本的 Windows 管理策略、账户查询也被限定到夹具。SDK 的独立受控模块或确认系统策略隔离后的 CLI 都是后续选择。 [CLI 参数](https://code.claude.com/docs/en/cli-reference) · [SDK](https://platform.claude.com/docs/en/agent-sdk/typescript#renamesession) |
| AGY | Orca 1.4.310 包内提供独立执行账户和 app-data 槽。ATM 提供官方本地语言服务器 RPC 和原生注解写入路径 | 本轮回放实际 Hook 与隔离 ATM 管道，并使用本地 HTTP fixture 验证 RPC。尚缺从空凭据账户启动独立真实语言服务器、证明该实例专用地址和 nonce、并在既有本地会话上改名回读的官方验收路径。 [Antigravity 文档](https://antigravity.google/docs) |
| Orca 1.4.310 | `node tests/acceptance/inspect-orca.mjs <app.asar> <SHA256>` 离线验证安装包。源码有 `ORCA_E2E_USER_DATA_DIR` 和 `ORCA_E2E_HOME_DIR` 一致性检查，serve 有 `ORCA_SERVE_USER_DATA_PATH` 拒绝错 profile 的守卫及 loopback、no-pairing 参数。runtime 元数据包含 ID、PID、启动时间、本地传输和 token | 静态核验通过。Windows CLI 的接入分支与 Linux 重定向分支不同，尚缺可预设且预先锁定的 Windows 本地 transport、当前测试启动进程对该 transport 的所有权、以及禁用默认账户发现及自动管理的实证。真实验收须只连接该次启动生成的确切地址，首次读回核对 runtimeId、PID 与启动时间，并用不同随机 profile 验证两个实例不交叉。试验会话创建、改名和独立读回依赖上述证据。当前未启动 Orca |

编译、Go 包和 Node 依赖均使用隔离 runner 已有的根。一般离线回归使用 `-Suite all`，需要预存 Go 文件代理时额外传 `-DependencyProxy file:///...`。常规 Node 套件中的三个真实宿主开关保持关闭。

## 上轮模块验收结果

- `-Suite all` 和 `-Suite pi-native` 均通过隔离预检。完整 Go 测试、Go vet、插件静态检查和架构检查通过。Node 80 项通过，3 项完整宿主测试跳过，Pi 模块与扩展另行通过。
- 四端各三个入口共 12 个扫描至收件箱及回读子用例通过。最初夹具遇到上轮观察重复出队和 Windows 活动读句柄阻塞重命名，已加入版本筛选、SQLite 等待和有限文件替换重试，且保留终态断言。
- Orca 安装包及四个成员完整性核验通过，未启动实例。已跑命令使用本地只读 Go 代理缓存作依赖输入。

## 扩展故障矩阵结果

- 串行执行 `run-isolated.ps1 -Suite registry -DependencyProxy <只读 Go 文件代理>`，12 项通过。补上恢复状态和物理写入次数断言后，重新串行执行 `run-isolated.ps1 -Suite all -DependencyProxy <只读 Go 文件代理>`，退出码 0。包含扩展矩阵的 `cmd/atm` 包通过，用时 100.849 秒。Go vet、插件静态检查和架构检查均通过。
- Node 80 项通过，失败 0 项，跳过 3 项。跳过项为真实 Claude UserPromptSubmit、真实 Codex App Server 改名读回和真实 Pi CLI RPC 扩展，隔离脚本未启用对应开关。此轮没有重新执行上一轮的 Pi 独立模块用例。
- `git diff --check` 退出码 0，新增文件尾随空格检查通过。临时验收根已清理，Git 暂存区为空。
