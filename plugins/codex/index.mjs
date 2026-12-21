import { spawn } from "node:child_process";
import { closeSync, openSync, readFileSync, unlinkSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { setTimeout as delay } from "node:timers/promises";
import { ack, authorizedWriteCurrent, authorizeWrite, bridge, canaryFixtureMode, canaryMode, nativeOrigin, observeSession, readInput, readRuntime, safeID, hostSessionHint, sourceScope, submitEvent, submitNative, waitCandidate } from "./client.mjs";
import { codexPathWithin, findCodex, sameCodexPath, withAppServer } from "./app-server.mjs";
import { latestTurn, readThread, stopContext } from "./history.mjs";

async function current(call, snapshot, matches) {
  const thread = await readThread(call, snapshot.sessionId);
  if (!thread || matches && !matches(thread) || (thread.name ?? "") !== snapshot.currentTitle) return false;
  const turn = await latestTurn(call, thread);
  return turn?.id === snapshot.revision && turn.status === "completed";
}

async function prepare(mode, input, rpc, call, { protectionEpoch, matches, project } = {}) {
  const sessionId = input.session_id;
  const thread = await readThread(call, sessionId);
  if (!thread || matches && !matches(thread)) return;
  const snapshot = {
    agent: "codex", sessionId, revision: input.turn_id ?? "session-start",
    currentTitle: thread.name ?? "", titleOrigin: nativeOrigin(thread.name), project: project ?? thread.cwd, hostSessionHint: hostSessionHint(), protectionEpoch,
    surface: "cli", sourceScope: sourceScope(process.env.CODEX_HOME || join(homedir(), ".codex")),
  };
  if (mode === "start") {
    if (!canaryMode() && snapshot.currentTitle && (await readThread(call, sessionId))?.name === snapshot.currentTitle) {
      await submitNative(rpc, snapshot);
    }
    const latest = await latestTurn(call, thread);
    if (safeID(latest?.id) && latest.status === "completed") return { ...snapshot, revision: latest.id };
    return;
  }
  const context = await stopContext(call, thread, snapshot.revision);
  if (!context?.turns.length) return;
  const event = { ...snapshot, ...context };
  if (canaryFixtureMode()) return event;
  const result = await submitEvent(rpc, event, {
    fresh: () => current(call, snapshot, matches),
  });
  if (result?.accepted) return event;
}

export async function handleCodex(mode, input, rpc, withNative, polling) {
  if (!safeID(input.session_id) || !["start", "stop"].includes(mode)) return;
  if (mode === "stop" && (!safeID(input.turn_id) || input.stop_hook_active === true)) return;
  const matches = polling?.matches;
  const snapshot = await withNative(call => prepare(mode, input, rpc, call, polling));
  if (!snapshot) return;

  let retries = 0;
  const poll = async (method, params, signal) => {
    const reply = await rpc(method, params, signal);
    if (!canaryMode() && mode === "stop" && ["none", "stale"].includes(reply?.status) && retries < 2) {
      retries++;
      const submitted = await withNative(call => submitEvent(rpc, snapshot, { signal, fresh: () => current(call, snapshot) }));
      if (submitted?.accepted && reply.status === "stale") return { status: "ingress_pending" };
    }
    return reply;
  };
  const { candidate, status } = await waitCandidate(poll, snapshot, { ...polling, resume: mode === "start" });
  if (status === "timed_out") process.stderr.write("Codex title candidate timed out; the event remains queued for recovery.\n");
  if (!candidate) return ["applied", "kept", "locked", "disabled", "failed", "needs_review"].includes(status);
  return withNative(async call => {
    if (!(await current(call, snapshot, matches))) {
      if (Number.isSafeInteger(snapshot.protectionEpoch)) {
        await rpc("title.defer", { agent: snapshot.agent, sessionId: snapshot.sessionId, id: candidate.id });
      }
      return;
    }
    if (!await authorizeWrite(rpc, snapshot, candidate) || !await current(call, snapshot, matches) || !authorizedWriteCurrent(candidate)) return;
    try {
      await call("thread/name/set", { threadId: snapshot.sessionId, name: candidate.title });
    } catch {
      // A lost response can follow a successful write. Only read back.
    }
    for (let attempt = 0; attempt < 3; attempt++) {
      if (attempt > 0) await delay(250);
      const observed = await readThread(call, snapshot.sessionId).catch(() => undefined);
      if (!observed || matches && !matches(observed)) continue;
      if (observed.name === candidate.title) {
        return (await ack(rpc, snapshot, candidate, observed.name))?.accepted === true;
      }
      if ((observed.name ?? "") !== snapshot.currentTitle) break;
    }
    process.stderr.write("Codex title write is awaiting independent readback.\n");
  });
}

async function runLiveCodex(mode, payload, rpc, protectionEpoch) {
  if (!["start", "stop"].includes(mode)) return;
  const lease = JSON.parse(readFileSync(process.env.ATM_CANARY_CONFIG, "utf8"));
  const { Root, NativeAdapter, NativeWriteFile, Target } = lease;
  const home = process.env.CODEX_HOME;
  if (lease.Mode !== "allow-live" || Date.parse(lease.Expires) <= Date.now() || Target?.Agent !== "codex" ||
      Target.NativeID !== payload.session_id || !codexPathWithin(Root, home, "directory") ||
      !codexPathWithin(Root, NativeAdapter?.Codex, "file") ||
      !sameCodexPath(join(Root, "projects"), process.cwd(), Target.ProjectDir, "directory") ||
      !codexPathWithin(join(home, "sessions"), NativeWriteFile, "file") || sourceScope(home) !== Target.NativeScope) return;
  const lock = join(home, ".atm-canary-codex-writer");
  const fd = openSync(lock, "wx");
  try {
    const matches = thread => sameCodexPath(join(Root, "projects"), thread.cwd, Target.ProjectDir, "directory") &&
      sameCodexPath(join(home, "sessions"), thread.path, NativeWriteFile, "file");
    await withAppServer(findCodex(NativeAdapter.Codex), call =>
      handleCodex(mode, payload, rpc, action => action(call), { protectionEpoch, matches, project: Target.ProjectDir }));
  } finally {
    closeSync(fd);
    unlinkSync(lock);
  }
}

function launch(mode, payload, registration) {
  const args = registration ? [registration, "observe-" + mode] : ["observe-" + mode];
  const child = spawn(process.execPath, [fileURLToPath(import.meta.url), ...args], {
    detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"],
  });
  const report = () => process.stderr.write("标题管理器未能启动 Codex 后台标题处理。\n");
  child.once("error", report);
  child.stdin.on("error", report);
  child.stdin.end(JSON.stringify(payload));
  child.unref();
}

async function main() {
  try {
    const [first, second] = process.argv.slice(2);
    const registration = /^atm-registration-[A-Z2-7]{26}$/.test(first) ? first : "";
    const command = (registration ? second : first) ?? "";
    const worker = command.startsWith("observe-");
    const mode = worker ? command.slice("observe-".length) : command;
    const payload = await readInput();
    const event = mode === "start" ? "SessionStart" : mode === "stop" ? "Stop" : undefined;
    if (!event || payload.hook_event_name !== event || !safeID(payload.session_id) || process.env.ATM_CODEX_ADAPTER ||
        (mode === "stop" && (!safeID(payload.turn_id) || payload.stop_hook_active === true))) return;
    if (!worker) { launch(mode, payload, registration); return; }
    const config = readRuntime(import.meta.url);
    const rpc = bridge(config);
    if (registration) {
      try { await rpc("hook.observed", { registration }); }
      catch { process.stderr.write("标题管理器未能记录 Codex Hook 运行状态。\n"); }
    }
    const scope = sourceScope(process.env.CODEX_HOME || join(homedir(), ".codex"));
    await observeSession(rpc, { agent: "codex", sessionId: payload.session_id, sourceScope: scope,
      revision: safeID(payload.turn_id) ? payload.turn_id : "", state: "awaiting_content", reason: "content_pending" });
    const eligibility = await rpc("event.eligibility", { agent: "codex", sessionId: payload.session_id, sourceScope: scope });
    if (eligibility?.scopeUnverified || eligibility?.locked || !Number.isSafeInteger(eligibility?.epoch)) return;
    if (canaryMode() && !canaryFixtureMode()) {
      await runLiveCodex(mode, payload, rpc, eligibility.epoch);
    } else {
      await handleCodex(mode, payload, rpc, action => withAppServer(findCodex(config.codexPath), action),
        { protectionEpoch: eligibility.epoch });
    }
  } catch {
    process.stderr.write("标题管理器未完成 Codex 标题处理。\n");
  } finally {
    process.stdout.write("{}\n");
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) await main();
