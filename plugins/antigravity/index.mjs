import { setTimeout as delay } from "node:timers/promises";
import { spawn } from "node:child_process";
import { fileURLToPath, pathToFileURL } from "node:url";
import { ack, authorizedWriteCurrent, authorizeWrite, bridge, canaryMode, observeSession, readInput, readRuntime, hostSessionHint, requestCandidate, sourceScope, submitEvent, submitNative, validCandidate, waitCandidate } from "./client.mjs";
import { diagnostic } from "./diagnostics.mjs";
import { completedTurn, identify, originalGoal, readObservedTitle, snapshot, waitSnapshot } from "./transcript.mjs";
import { writeTitle, writeTitleOfficial } from "./annotations.mjs";
import { acquireLease, releaseLease } from "./leases.mjs";
import { roots, safeID, samePath, transcriptPath } from "./paths.mjs";

async function registerHookSession(mode, input, rpc) {
  if (!["start", "--apply-worker"].includes(mode)) return;
  const id = input?.conversationId ?? input?.conversation_id;
  if (!safeID(id)) return;
  const supplied = input.transcriptPath ?? input.transcript_path;
  const configured = typeof supplied === "string" && roots().find(root => samePath(supplied, transcriptPath(root.dir, id)));
  const located = identify(input)?.appDataDir ?? configured?.dir;
  const root = located ?? roots().find(candidate => candidate.kind === "cli")?.dir;
  const termination = input.terminationReason ?? input.termination_reason;
  const state = ["USER_CANCELED", "USER_CANCELLED"].includes(termination) ? "cancelled" :
    termination === "ERROR" ? "failed" : located ? "awaiting_content" : "identity_unverified";
  const reason = state === "cancelled" ? "cancelled" : state === "failed" ? "provider_failed" :
    located ? "content_pending" : "path_unverified";
  await observeSession(rpc, { agent: "antigravity", sessionId: id, sourceScope: sourceScope(root), state, reason });
}

function background(mode, payload) {
  const env = { ...process.env, ATM_ANTIGRAVITY_WORKER: "1" };
  delete env.NODE_OPTIONS;
  delete env.NODE_PATH;
  const child = spawn(process.execPath, [fileURLToPath(import.meta.url), mode], {
    detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"], env,
  });
  child.once("error", error => diagnostic("worker.spawn.failed", error));
  child.stdin.on("error", error => diagnostic("worker.payload.failed", error));
  child.stdin.end(JSON.stringify(payload));
  child.unref();
}
function backgroundPayload(mode, payload) {
  const env = { ...process.env, ATM_ANTIGRAVITY_WORKER: "1" };
  delete env.NODE_OPTIONS;
  delete env.NODE_PATH;
  const child = spawn(process.execPath, [fileURLToPath(import.meta.url), mode], {
    detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"], env,
  });
  child.stdin.end(JSON.stringify(payload));
  child.unref();
}

function diagnosedRPC(rpc) {
  const stages = { "event.eligibility": "eligibility", "event.submit": "submit", "title.claim": "claim", "title.ack": "ack" };
  return async (method, params, signal) => {
    const stage = stages[method];
    try { return await rpc(method, params, signal); }
    catch (error) {
      if (!signal?.aborted) diagnostic(stage + ".failed", error);
      throw error;
    }
  };
}


export async function processTurn(input, identified, state, rpc, options = {}) {
  const { signal } = options;
  rpc = diagnosedRPC(rpc);
  state = { ...state, sourceScope: options.scope ?? sourceScope(identified.appDataDir), originalGoal: originalGoal(identified) };
  const fresh = () => completedTurn(identified)?.revision === state.revision && readObservedTitle(identified) === state.currentTitle;
  const refresh = canaryMode() ? undefined : () => submitEvent(rpc, state, { fresh, signal });
  if (refresh) {
    const submitted = await refresh();
    if (!submitted || submitted.accepted === false) return false;
    diagnostic("submit.accepted");
  }
  const result = options.waitCandidate
    ? await options.waitCandidate(rpc, state, { fresh, signal, refresh })
    : await waitCandidate(rpc, state, { fresh, signal, refresh });
  if (result?.candidate) {
    diagnostic("claim.ready");
    return await confirm(input, identified, state, result.candidate, rpc, options);
  } else {
    diagnostic(result?.status === "pending" ? "claim.pending" : "claim.no_candidate");
    return ["applied", "kept", "failed", "locked", "disabled", "upgrade_required"].includes(result?.status);
  }
}

async function waitWorkerCandidate(rpc, state, { fresh, signal, refresh }) {
  const deadline = Date.now() + 65_000;
  let refreshed = false;
  while (!signal?.aborted && Date.now() < deadline && fresh()) {
    const result = await requestCandidate(rpc, state, signal);
    if (validCandidate(result?.candidate, state)) return result;
    if (result?.status === "stale" && !refreshed && refresh) {
      refreshed = true;
      if ((await refresh())?.accepted) continue;
    }
    if (["applied", "kept", "failed", "locked", "disabled", "stale", "needs_review", "upgrade_required"].includes(result?.status)) return result;
    await delay(450, undefined, { signal });
  }
  return { status: "pending" };
}

async function confirm(input, identified, state, candidate, rpc, { signal, canWrite } = {}) {
  if (signal?.aborted || !validCandidate(candidate, state)) return false;
  if (canWrite && !await canWrite()) {
    diagnostic("write.settlement_changed");
    return false;
  }
  if (signal?.aborted) return false;
  if (!await authorizeWrite(rpc, state, candidate, signal) || signal?.aborted) return false;
  const latest = snapshot(identified, input);
  if (latest?.revision !== state.revision || latest.currentTitle !== state.currentTitle) {
    diagnostic("readback.stale");
    return false;
  }
  if (signal?.aborted || canWrite && !await canWrite() || !authorizedWriteCurrent(candidate)) return false;
  let written = false;
  let official = false;
  if (!canaryMode() && process.env.ANTIGRAVITY_LS_ADDRESS && process.env.ANTIGRAVITY_CSRF_TOKEN) {
    try {
      written = await writeTitleOfficial(identified.sessionId, candidate.title, state.currentTitle);
      official = written;
    } catch (error) {
      if (error?.code === "official_conflict") return false;
      diagnostic("write.official.failed", error);
    }
  }
  if (!written && authorizedWriteCurrent(candidate)) {
    diagnostic("write.pbtxt.fallback");
    written = writeTitle(identified.appDataDir, identified.sessionId, candidate.title, state.currentTitle);
  }
  if (!written) {
    diagnostic("write.unconfirmed");
    return false;
  }
  const observed = official ? candidate.title : readObservedTitle(identified);
  if (observed !== candidate.title) {
    diagnostic("readback.mismatch");
    return false;
  }
  diagnostic("readback.confirmed");
  const result = await ack(rpc, state, candidate, observed);
  if (!result?.accepted) diagnostic("ack.rejected");
  return result?.accepted === true;
}

function hookSnapshot(identified, state) {
  return identified.kind === "cli" ? {
    ...state, nativeHandle: state.sessionId, hostSessionHint: hostSessionHint(),
  } : state;
}

export async function handleAntigravity(mode, input, rpc, runBackground = background) {
  if (mode === "stop" || mode === "--apply-worker") {
    const event = input.hookEventName ?? input.hook_event_name;
    const continuation = input.continuationActive ?? input.continuation_active;
    const termination = input.terminationReason ?? input.termination_reason;
    if (event !== "Stop" || continuation === true || ["ERROR", "USER_CANCELED", "USER_CANCELLED"].includes(termination)) return {};
    const ready = await waitSnapshot(identify(input), input);
    if (!ready) diagnostic("snapshot.stop.unavailable");
    else {
      const leaseRequired = !canaryMode() && Boolean(process.env.ANTIGRAVITY_LS_ADDRESS && process.env.ANTIGRAVITY_CSRF_TOKEN);
      const lease = leaseRequired && acquireLease(ready.identified.appDataDir, ready.identified.sessionId, ready.state.revision);
      if (leaseRequired && !lease) return { decision: "" };
      try {
        await processTurn(input, ready.identified, hookSnapshot(ready.identified, ready.state), rpc,
          mode === "--apply-worker" ? { waitCandidate: waitWorkerCandidate } : {});
      } finally {
        if (lease) releaseLease(ready.identified.appDataDir, ready.identified.sessionId, lease);
      }
    }
    return { decision: "" };
  }
  const identified = identify(input);
  if (!identified) {
    const id = input?.conversationId ?? input?.conversation_id;
    const file = input?.transcriptPath ?? input?.transcript_path;
    const reason = !id ? "missing_id" : !file ? "missing_path" :
      (typeof file === "string" && /(?:^|[\\/])\.\.(?:[\\/]|$)/.test(file)) ? "root_mismatch" : "not_found";
    diagnostic(`snapshot.path.unavailable.${reason}`);
    return {};
  }
  if (!["start", "prompt", "confirm"].includes(mode)) return {};
  const native = snapshot(identified, input);
  const state = native && { ...native, sourceScope: sourceScope(identified.appDataDir) };
  if (!state?.revision) return {};
  rpc = diagnosedRPC(rpc);
  const result = await requestCandidate(rpc, state);
  const candidate = result?.candidate;
  if (mode === "confirm") {
    if (candidate?.id === input.id && candidate?.revision === input.revision) await confirm(input, identified, state, candidate, rpc);
  } else if (validCandidate(candidate, state)) {
    runBackground("confirm", { ...input, id: candidate.id, title: candidate.title, revision: candidate.revision });
  } else if (!canaryMode() && mode === "start" && state.currentTitle && identified.kind === "cli") {
    await submitNative(rpc, hookSnapshot(identified, state));
  }
  return {};
}

async function main() {
  const mode = process.argv[2];
  const fallback = mode === "stop" || mode === "--apply-worker" ? { decision: "" } : {};
  let stage = "payload";
  try {
    const input = await readInput();
    if (process.env.ATM_ANTIGRAVITY_WORKER !== "1") {
      diagnostic("hook.received");
      stage = "worker";
      backgroundPayload(mode === "stop" ? "--apply-worker" : mode, input);
    } else {
      stage = "worker";
      const rpc = bridge(readRuntime(import.meta.url), 1000);
      await registerHookSession(mode, input, rpc);
      await handleAntigravity(mode, input, rpc);
      diagnostic("worker.completed");
    }
  } catch (error) {
    diagnostic(stage + ".failed", error);
  }
  process.stdout.write(JSON.stringify(fallback) + "\n");
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) await main();
