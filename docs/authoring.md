# 开发 Agent Title Manager 插件

从 [示例清单](../plugins/example/agent-title-plugin.json) 和 [最小适配器](../plugins/example/index.mjs) 开始。复制示例目录，选择唯一且稳定的插件 ID，让每次桥接请求的 `agent` 与清单一致。独立适配器使用 `host: "external"`，从桌面插件页安装并启用，再用你自己的运行时加载入口。桌面负责登记，外部宿主负责启动适配器。

接入宿主的 `read()` 和 `applyIfCurrent(snapshot, title)` 后，调用示例的 `nameSession(host, rpc)`。同一个 `read()` 快照应能同时确认会话、版本和原标题。写入前做条件比较，写入后重新读取原生会话，确认标题已持久化才回执。异步交给宿主的写入应在后续 Hook 中观察确认。原生标题来源无法确认时省略来源，保留用户已有标题。

仅提交与命名相关的真实对话。原始目标须能从原生历史确认，无法确认时省略。确认轮需要有明确的用户文本证据，遇到工具活动或实际进展要保留其语义。凭据和无关上下文留在各自受信任的宿主中。通过 `atm-runtime.json` 的 `bridgePath` 启动 `atm-bridge.exe rpc`，并遵循 [本机协议](protocol.md)。

第一方适配器共用的实现位于 `plugins/shared/`。修改后运行 `node plugins/sync-support.mjs` 同步副本，再用 `node --test plugins/tests/*.test.mjs` 验证。真实宿主的冒烟测试使用独立配置和临时会话。
