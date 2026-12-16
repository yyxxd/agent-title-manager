# Orca 1.4.310 静态协议样本

`orca-1.4.310-handles.json` 用构造的 UUID、时间及账户占位符表示安装包中的结构。样本来自静态契约，未读取会话目录或启动软件。检查的 `app.asar` SHA-256 为 `8f5bb4ba2229bc9bfa3eebf0443fe58a674c4c1e7f14a1be16b30bac1c792d67`。其中两个解包 JavaScript 成员均以 ASAR 记录的完整性哈希复核。

| 静态符号 | 证据 |
|---|---|
| `packed-backend-startup-CJ-Sk8Ba.js` 的 Pi provider link | `{transport:"jsonl-rpc",agent:"pi",nativeId:"<session-file>"}`。账户变量为 `PI_CODING_AGENT_DIR`。文件名中的 UUID 必须和同一账户下会话头的 UUID 一致。 |
| `node-cli-zod-shared-BM5KJEnI.js` 的 `ni`、`ii` | Claude 使用 `claude-sdk`，Codex 使用 `codex-app-server`。均由对应 agent 和 `nativeId` 标识。Claude 可以带不透明的 `resumeCursor`。 |
| `packed-backend-Xk6-fdy8.js` 的 ACP link 与 Codex 终态映射 | AGY 使用 `{transport:"acp",agent:"antigravity",nativeId:"<provider-id>"}`。终态枚举包含 `success`、`failure` 和 `cancellation`。 |
| `packed-backend-startup-CJ-Sk8Ba.js` 的 `Am`、`jj`、`Mj` | 用 Orca 会话 ID 原串的 UTF-8 SHA-256 十六进制前 32 位生成 slot。向量 `44444444-4444-4444-8444-444444444444` → `f1d11edf5c5cbe84bc60d6c543d0d593`。同盘为 `<profile>/agy-sessions/<slot>`。跨盘为 `<geminiDir>/sessions/<slot>`。启动分别设置账户目录和 app-data 槽。 |
| `Yxr/Jxr/qxr/P7r` 和扫描器 helper 的 `ni/ti/Xr` | Orca 先扫描所有候选根的完整正文，再扫描普通正文。每根先查单文件，再查对应 chunks。候选顺序为 profile 槽、launchedAccount 的 `Mj` 槽与旧根、accountHome 的 `Mj` 槽与旧根，重复根跳过。Orca 管理的 `antigravity-agy-chat` 或 `antigravity-chat` 优先 `antigravity-acp`，其余账户优先 `antigravity-cli`。分块只取 `.jsonl`，最多 256，按英文数字排序，并列按字符串排序。逐文件顺读，重查文件列表和状态。ATM 对分块还限定总量 8 MiB。 |

ATM 只在已证明的当前执行账户中回退。launchedAccount 和 accountHome 同时提供但互相冲突时，登记路径待核验。跨盘使用 `Mj` 返回的账户槽。跨盘的 profile 槽缺少本次启动的账户证据，因此不参与读取。高优先级路径只在缺失时让位。重解析、半写和分块超限阻止回退。旧正文根不能取代已启动会话的标题根。

新版 Pi/Codex/Claude/ACP 结构、旧兼容字段、状态映射、slot 向量和同 ID 错账户由隔离 fixture 验证。真实工作区和真实 Bot 状态仍需另行验收。

Claude 官方 TypeScript SDK 的 `renameSession()` 可以改持久标题，已核对的调用面未承诺 expected title 或版本比较。Pi 官方 RPC 的 `set_session_name` 作用于已连接会话的当前 session；Orca 静态实现还在同一活动连接内核对 handle。ATM 保留 Claude 在原生 Hook 写回的路径，Pi 在已加载 ATM 扩展且空闲时周期领取已入队候选。跨进程追加原生文件和抢占 Orca 私有连接会留下并发覆盖风险，后台恢复会在缺少安全写入宿主时保持待原生端处理。 [Claude SDK](https://platform.claude.com/docs/en/agent-sdk/typescript#renamesession) · [Pi RPC](https://github.com/earendil-works/pi-mono/blob/main/packages/coding-agent/docs/rpc.md#set_session_name)
