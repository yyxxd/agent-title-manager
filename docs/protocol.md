# Agent Title Manager 本机协议 v1

`atm-bridge.exe rpc` 从 stdin 读取一个 UTF-8 JSON 请求，关闭 stdin 后从 stdout 读取一个响应。诊断写 stderr，调用方应设超时。消息结构见 [IPC 协议](../internal/ipc/protocol.go)，事件和回执字段见 [引擎事件定义](../internal/engine/events.go)。

```json
{"v":1,"method":"event.submit","params":{"agent":"example","sessionId":"native-42","revision":"turn-18","currentTitle":"","turns":[{"role":"user","text":"修复构建路径"}]}}
```

已启用的插件可通过桥接提交事件、领取候选和确认写入。Windows 桌面通过当前用户命名管道分发，设置、模型凭据和管理操作只经可信桌面接口。桌面自行核验 Orca 绑定，适配器只提供原生定位信息与可选的宿主线索。提交会话历史时只取命名所需内容。

- `event.submit` 的 `accepted` 表示已接收处理。重试同一事件须复用稳定的 `revision`。已有原生标题也可通过 `nativeTitleOnly` 做免模型同步，Orca 集成关闭时省略该事件。
- `title.claim` 领取当前会话和版本的候选。可在调用预算内等待 `ingress_pending`、`queued` 或 `running`，候选返回后再次核对原生版本与当前标题。宿主能证明标题由 Agent 自动创建时才报告 `auto`，非空未知名按用户命名保护。
- `title.ack` 以原生读回结果确认已发生的改名，重复确认同一候选可安全重试。仅交给宿主处理或拿到候选时，改名仍待确认。

Orca 的重试和明确采用走可信桌面接口。向受保护的 Orca 目标同步须由用户选择「采用 Agent 标题」，每次操作仍要现场核对绑定及原生标题。排队、原生改名成功和 Orca 同步成功分别以各环节的证据为准。

随附命名规则和 Codex 临时调用参考上游实现。原作者 oil，Copyright (c) 2026。 [oil-codex-title](https://github.com/oil-oil/oil-codex-title) · [agent-session-namer](https://github.com/yyxxd/agent-session-namer) · [MIT 许可](../internal/engine/LICENSE.naming)
