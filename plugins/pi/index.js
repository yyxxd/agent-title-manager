import { homedir } from "node:os";
import { join } from "node:path";
import { ack, authorizedWriteCurrent, authorizeWrite, bridge, canaryFixtureMode, canaryMode, fingerprint, isTextConfirmation, nativeOrigin, observeSession, readRuntime, recentTurns, safeID, hostSessionHint, sourceScope, submitEvent, submitNative, textOf, waitCandidate } from "./client.mjs";

const userMessage = entry => entry.type === "message" && entry.message.role === "user";

function namingLeaf(manager, branch = manager.getBranch()) {
  if (canaryMode() && !canaryFixtureMode()) {
    // Pi can append this setting on RPC resume without changing the settled turn.
    return branch.findLast(entry => entry.type !== "thinking_level_change")?.id ?? manager.getLeafId();
  }
  return manager.getLeafId();
}

function snapshot(pi, ctx, startLeaf) {
  const sessionId = ctx.sessionManager.getSessionId();
  if (!safeID(sessionId)) return undefined;
  const currentTitle = pi.getSessionName() ?? "";
  const nativeHandle = ctx.sessionManager.getSessionFile();
  const branch = ctx.sessionManager.getBranch();
  const leaf = namingLeaf(ctx.sessionManager, branch);
  const messages = branch
    .filter(entry => entry.type === "message" && ["user", "assistant"].includes(entry.message.role))
    .slice(-16)
    .map(({ message }) => ({ role: message.role, text: textOf(message.content) }));
  const turns = recentTurns(messages);
  const before = startLeaf === null ? 0 : branch.findIndex(entry => entry.id != null && entry.id === startLeaf) + 1;
  const newUsers = startLeaf === null || before > 0 ? branch.slice(before).filter(userMessage) : [];
  return {
    agent: "pi", sessionId, revision: fingerprint(leaf, turns), currentTitle,
    titleOrigin: nativeOrigin(currentTitle), project: ctx.cwd, turns,
    nativeHandle, hostSessionHint: hostSessionHint(), sourceScope: sourceScope(nativeHandle),
    originalGoal: textOf(branch.find(userMessage)?.message.content) || undefined,
    confirmationOnly: (newUsers.length > 0 && newUsers.every(entry => isTextConfirmation(entry.message.content))) || undefined,
  };
}

async function syncExisting({ pi, rpc, ctx, signal }) {
  const state = snapshot(pi, ctx);
  if (!state?.currentTitle) return;
  if (!signal.aborted && ctx.sessionManager.getSessionId() === state.sessionId && pi.getSessionName() === state.currentTitle) {
    await submitNative(rpc, state, signal);
  }
}

async function applySettled({ pi, rpc, ctx, signal, setName, resume, startLeaf, polling, offer }) {
  const state = snapshot(pi, ctx, startLeaf);
  if (!state?.turns.length) return;
  const leaf = namingLeaf(ctx.sessionManager);
  const fresh = () => !signal.aborted && ctx.isIdle() && ctx.sessionManager.getSessionId() === state.sessionId &&
    namingLeaf(ctx.sessionManager) === leaf && (pi.getSessionName() ?? "") === state.currentTitle;
  const canary = canaryFixtureMode();
  if (canaryMode() && !canary) {
    if (offer() && !(await submitEvent(rpc, state, { signal, fresh }))?.accepted) return;
  } else if (!canary && !resume && !(await submitEvent(rpc, state, { signal, fresh }))?.accepted) return;
  const { candidate, status } = await waitCandidate(rpc, state, { ...polling, fresh, signal, resume: resume || canary,
    refresh: canaryMode() ? undefined : () => submitEvent(rpc, state, { signal, fresh }) });
  if (status === "failed" && !resume && fresh()) ctx.ui.notify("自动命名失败，当前标题保留。", "warning");
  if (status === "timed_out" && !resume && fresh()) ctx.ui.notify("标题候选等待超时，已保留任务记录。", "warning");
  if (!candidate || !fresh()) return;
  if (!await authorizeWrite(rpc, state, candidate, signal) || !fresh() || !authorizedWriteCurrent(candidate)) return;
  setName(candidate.title);
  const observed = ctx.sessionManager.getSessionName();
  if (ctx.sessionManager.getSessionId() !== state.sessionId || observed !== candidate.title) return;
  ctx.ui.notify("会话已命名为 " + observed, "info");
  await ack(rpc, state, candidate, observed);
}

export function register(pi, rpc, polling, discovery = false) {
  let active;
  let writing;
  let startLeaf;
  let idlePoll;
  let offered = false;
  const offer = () => {
    if (offered) return false;
    offered = true;
    return true;
  };
  const cancel = () => { active?.abort(); active = undefined; };
  const setName = name => {
    writing = name;
    try { pi.setSessionName(name); } finally { writing = undefined; }
  };
  const run = (ctx, resume, syncNative = resume) => {
    cancel();
    const controller = new AbortController();
    active = controller;
    const signal = controller.signal;
    const job = { pi, rpc, ctx, signal, setName, resume, startLeaf, polling, offer };
    void (async () => {
      if (syncNative && !canaryMode()) await syncExisting(job);
      await applySettled(job);
    })().catch(() => {
      if (!signal.aborted) ctx.ui.notify("标题管理器未完成会话标题处理。", "warning");
    }).finally(() => {
      if (active === controller) active = undefined;
    });
  };
  const sight = (ctx, state, reason) => {
    if (!discovery || !ctx.sessionManager.getSessionFile()) return;
    void observeSession(rpc, { agent: "pi", sessionId: ctx.sessionManager.getSessionId(),
      sourceScope: sourceScope(process.env.PI_CODING_AGENT_DIR || join(homedir(), ".pi", "agent")), state, reason });
  };
  pi.on("session_start", (_event, ctx) => {
    sight(ctx, "awaiting_content", "content_pending");
    startLeaf = undefined;
    run(ctx, true);
    if (discovery) {
      clearInterval(idlePoll);
      idlePoll = setInterval(() => {
        if (!active && ctx.isIdle()) run(ctx, true, false);
      }, 5000);
      idlePoll.unref?.();
    }
  });
  for (const name of ["session_shutdown", "session_before_switch", "session_before_fork", "session_before_tree"]) {
    pi.on(name, () => { clearInterval(idlePoll); cancel(); });
  }
  pi.on("before_agent_start", (_event, ctx) => { cancel(); startLeaf = ctx.sessionManager.getLeafId(); });
  pi.on("session_info_changed", event => { if (event.name !== writing) cancel(); });
  pi.on("agent_settled", (event, ctx) => {
    if (event.aborted) sight(ctx, "cancelled", "cancelled");
    if (!event.aborted && ctx.isIdle()) run(ctx, false);
    startLeaf = undefined;
  });
}

export default function (pi) {
  try { register(pi, bridge(readRuntime(import.meta.url)), undefined, true); }
  catch {
    pi.on("session_start", (_event, ctx) => ctx.ui.notify("标题管理器缺少桥接程序配置。", "warning"));
  }
}
