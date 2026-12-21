import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, realpathSync } from "node:fs";
import { basename, isAbsolute, resolve } from "node:path";
import { promisify } from "node:util";
import { setTimeout as delay } from "node:timers/promises";

const exec = promisify(execFile);
const terminalStatuses = new Set(["kept", "failed", "interrupted", "stale", "applied", "disabled", "locked", "needs_review", "upgrade_required", "readback_pending"]);
const canaryPermits = new WeakMap();
export const canaryMode = () => Boolean(process.env.ATM_CANARY_CONFIG || process.env.ATM_CANARY_PIPE);
export const canaryFixtureMode = () => canaryMode() && process.env.ATM_CANARY_AUTOMATION !== "1";
const nativeWriteProtocol = () => canaryMode() ? 2 : 1;
const confirmationTexts = new Set(["好", "好的", "可以", "收到", "谢谢", "继续", "ok", "okay", "thanks", "thank you", "continue", "嗯嗯"]);
export const safeID = value => typeof value === "string" && /^[A-Za-z0-9_-]{1,120}$/.test(value);
export const fingerprint = (...values) => createHash("sha256").update(JSON.stringify(values)).digest("hex");
export function sourceScope(path) {
  if (typeof path !== "string" || !isAbsolute(path)) return;
  let canonical = resolve(path);
  try { canonical = realpathSync.native(canonical); }
  catch (error) { if (error.code !== "ENOENT") return; }
  return createHash("sha256").update(process.platform === "win32" ? canonical.toLowerCase() : canonical).digest("hex");
}
export const nativeOrigin = title => title ? "unknown" : "auto";

export function readRuntime(entry) {
  const config = JSON.parse(readFileSync(new URL("./atm-runtime.json", entry), "utf8"));
  if (typeof config?.bridgePath !== "string" || !isAbsolute(config.bridgePath)) {
    throw new Error("桥接程序需要绝对路径");
  }
  return config;
}

export async function readInput(stream = process.stdin) {
  const chunks = [];
  let size = 0;
  for await (const chunk of stream) {
    size += chunk.length;
    if (size > 1024 * 1024) throw new Error("Hook 输入超出限制");
    chunks.push(chunk);
  }
  const payload = JSON.parse(Buffer.concat(chunks).toString("utf8"));
  if (!payload || typeof payload !== "object" || Array.isArray(payload)) throw new Error("Hook 输入格式无效");
  return payload;
}

export function bridge({ bridgePath }, timeout = 1000) {
  if (canaryMode() && (!process.env.ATM_CANARY_CONFIG || !process.env.ATM_CANARY_PIPE ||
      basename(bridgePath).toLowerCase() !== "atm-canary-bridge.exe")) {
    throw new Error("canary bridge configuration required");
  }
  return async (method, params, signal) => {
    const request = JSON.stringify({ v: canaryMode() ? 2 : 1, method, params });
    const result = exec(bridgePath, ["rpc"], { timeout, signal, windowsHide: true, maxBuffer: 64 * 1024 });
    result.child.stdin.on("error", () => {}); // 进程先行退出时由 execFile 报告。
    result.child.stdin.end(request);
    const { stdout } = await result;
    const reply = JSON.parse(stdout);
    if (reply?.ok !== true) {
      const error = new Error("标题管理器拒绝了请求");
      if (reply?.error === "ingress_busy" || (typeof reply?.error === "string" && reply.error.startsWith("ingress_busy:"))) {
        error.code = "ingress_busy";
      }
      throw error;
    }
    return reply.result;
  };
}

export async function observeSession(rpc, { agent, sessionId, sourceScope, revision = "", state = "discovered", reason = "" }) {
  if (!safeID(sessionId) || !sourceScope) return false;
  try {
    return (await rpc("session.observe", { agent, sessionId, sourceScope, revision, state, reason }))?.accepted === true;
  } catch {
    // 旧版桌面不识别登记请求，继续处理其原有命名事件。
    return false;
  }
}

export async function submitEvent(rpc, snapshot, { signal, fresh, pause = delay } = {}) {
  const intervals = [250, 750, 2000];
  for (let attempt = 0; ; attempt++) {
    if (signal?.aborted) return;
    try {
      let payload = snapshot;
      if (fresh && snapshot.sourceScope && !snapshot.nativeTitleOnly) {
        const { agent, sessionId, revision, sourceScope, protectionEpoch } = snapshot;
        const state = await rpc("event.eligibility", { agent, sessionId, revision, sourceScope }, signal);
        if (state?.scopeUnverified || state?.locked || (protectionEpoch != null && state?.epoch != null && state.epoch !== protectionEpoch)) return;
        if (typeof state?.observationVersion === "string" && Number.isSafeInteger(state.epoch)) {
          payload = { ...snapshot, protectionEpoch: state.epoch,
            observation: { version: state.observationVersion, scope: sourceScope } };
        }
      }
      if (signal?.aborted || (fresh && !(await fresh()))) return;
      const result = await rpc("event.submit", payload, signal);
      if (result?.status !== "stale_observation" || attempt >= intervals.length) return result;
    }
    catch (error) {
      if (error.code !== "ingress_busy" || attempt >= intervals.length) throw error;
      await pause(intervals[attempt], undefined, { signal });
    }
  }
}

// 宿主提示只作原样透传，绑定由桌面服务验证。
export function hostSessionHint() {
  return process.env.ORCA_AGENT_SESSION_ID || undefined;
}

export async function submitNative(rpc, snapshot, signal) {
  if (!snapshot.currentTitle || signal?.aborted) return;
  const { turns, originalGoal, confirmationOnly, ...native } = snapshot;
  return submitEvent(rpc, {
    ...native, nativeTitleOnly: true, turns: [],
    revision: fingerprint("native-title", native.revision, native.currentTitle),
  }, { signal });
}

export function textOf(content) {
  const flatten = value => Array.isArray(value)
    ? value.filter(part => part?.type === "text" && typeof part.text === "string").map(part => part.text).join("\n")
    : typeof value === "string" ? value : "";
  return Array.from(flatten(content).trim()).slice(0, 1500).join("");
}

export function isTextConfirmation(content) {
  if (Array.isArray(content)) {
    if (!content.length || content.some(part => part?.type !== "text" || typeof part.text !== "string" ||
        ["text_elements", "textElements"].some(key =>
          key in part && (!Array.isArray(part[key]) || part[key].length > 0)))) return false;
    content = content.map(part => part.text).join("\n");
  }
  if (typeof content !== "string" || content.length > 64) return false;
  return confirmationTexts.has(content.trim().replace(/[.!。！]+$/, "").trimEnd().toLowerCase());
}

export function recentTurns(turns) {
  const recent = turns.filter(turn => turn.text).slice(-8);
  return recent.some(turn => turn.role === "user") ? recent : [];
}

export function validCandidate(candidate, snapshot) {
  return typeof candidate?.id === "string" && candidate.id.length > 0 &&
    typeof candidate.title === "string" && Boolean(candidate.title.trim()) &&
    candidate.title.length <= 256 && !/[\u0000-\u001f\u007f]/.test(candidate.title) &&
    candidate.title !== snapshot.currentTitle && candidate.baseTitle === snapshot.currentTitle &&
    candidate.revision === snapshot.revision;
}

export async function waitCandidate(rpc, snapshot, options = {}) {
  const { fresh = () => true, signal, resume = false, now = Date.now, pause = delay, refresh,
    initialInterval = 1000, timeout = 8 * 60_000 } = options;
  const started = now();
  const deadline = started + timeout;
  let interval = initialInterval;
  let refreshed = false;
  while (!signal?.aborted && fresh()) {
    const result = await requestCandidate(rpc, snapshot, signal);
    const status = result?.status;
    if (validCandidate(result?.candidate, snapshot)) return { candidate: result.candidate, status };
    if (result?.candidate) return { status: "stale" };
    if (status === "stale" && !resume && refresh && !refreshed) {
      refreshed = true;
      if ((await refresh())?.accepted) continue;
    }
    if (terminalStatuses.has(status)) return { status };
    const elapsed = now();
    if (resume && (status === "none" || !status)) return { status };
    if (elapsed >= deadline) return { status: "timed_out" };
    await pause(Math.min(interval, deadline - elapsed), undefined, { signal });
    interval = Math.min(interval * 2, 20_000);
  }
  return { status: "stale" };
}

export function requestCandidate(rpc, { agent, sessionId, revision, currentTitle, sourceScope }, signal) {
  return rpc("title.claim", { agent, sessionId, revision, currentTitle, nativeWriteProtocol: nativeWriteProtocol(), ...(sourceScope && { sourceScope }) }, signal);
}

export async function authorizeWrite(rpc, snapshot, candidate, signal) {
  const { agent, sessionId, revision, currentTitle, sourceScope } = snapshot;
  if (typeof candidate.writeToken !== "string" || !candidate.writeToken || !sourceScope) return false;
  const result = await rpc("title.claim", {
    agent, sessionId, revision, currentTitle, sourceScope, nativeWriteProtocol: nativeWriteProtocol(), id: candidate.id, writeToken: candidate.writeToken,
  }, signal);
  if (result?.status !== "authorized") return false;
  if (result.canary) canaryPermits.set(candidate, result.canary);
  return authorizedWriteCurrent(candidate);
}

export function authorizedWriteCurrent(candidate) {
  const permit = canaryPermits.get(candidate);
  if (!permit) return nativeWriteProtocol() === 1;
  const config = process.env.ATM_CANARY_CONFIG;
  if (!config || !isAbsolute(config) || !Number.isSafeInteger(permit.expiresAt) || Date.now() >= permit.expiresAt) return false;
  try {
    const wire = readFileSync(config);
    return wire.length <= 16 * 1024 && createHash("sha256").update(wire).digest("hex") === permit.sha256;
  } catch {
    return false;
  }
}

export async function ack(rpc, snapshot, candidate, observedTitle) {
  const { agent, sessionId, sourceScope } = snapshot;
  const params = { agent, sessionId, id: candidate.id, observedTitle, ...(sourceScope && { sourceScope }),
    ...(candidate.writeToken && { writeToken: candidate.writeToken }) };
  for (let attempt = 1; ; attempt++) {
    try { return await rpc("title.ack", params); }
    catch (error) {
      if (attempt === 3) throw error;
      await delay(200 * attempt);
    }
  }
}
