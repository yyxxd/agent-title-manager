import { spawn } from "node:child_process";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { setTimeout as delay } from "node:timers/promises";
import { ack, authorizedWriteCurrent, authorizeWrite, bridge, canaryFixtureMode, canaryMode, observeSession, readInput, readRuntime, hostSessionHint, sourceScope, submitEvent, submitNative, textOf, waitCandidate } from "./client.mjs";
import { identify, originalGoal, readObservedTitle, snapshot } from "./transcript.mjs";

const START_SOURCES = new Set(["startup", "resume", "fork"]);

function background(mode, payload) {
  const child = spawn(process.execPath, [fileURLToPath(import.meta.url), mode], {
    detached: true, windowsHide: true, stdio: ["pipe", "ignore", "ignore"],
  });
  const report = () => process.stderr.write("标题管理器未能启动 Claude 后台标题处理。\n");
  child.once("error", report);
  child.stdin.on("error", report);
  child.stdin.end(JSON.stringify(payload));
  child.unref();
}

async function submitStop(input, identified, rpc) {
  const finishing = textOf(input.last_assistant_message);
  const deadline = Date.now() + 1000;
  do {
    const state = snapshot(identified, input);
    if (state?.revision && state.turns.length && (!finishing || state.turns.at(-1)?.text === finishing)) {
      return (await submitEvent(rpc, { ...state, sourceScope: sourceScope(identified.configDir),
        hostSessionHint: hostSessionHint(), originalGoal: originalGoal(identified) }, { fresh: () => {
        const current = snapshot(identified, input);
        return current?.revision === state.revision && current.currentTitle === state.currentTitle;
      } }))?.accepted === true;
    }
    if (Date.now() >= deadline) return;
    await delay(120);
  } while (true);
}

async function confirm(input, identified, rpc) {
  if (typeof input.id !== "string" || typeof input.title !== "string") return;
  const deadline = Date.now() + 12_000;
  do {
    const title = readObservedTitle(identified);
    if (title === input.title) {
      try {
        await ack(rpc, { agent: "claude", sessionId: identified.sessionId, sourceScope: sourceScope(identified.configDir) }, input, title);
        return;
      }
      catch (error) { if (Date.now() >= deadline) throw error; }
    } else if (title !== undefined && title !== input.baseTitle) {
      return;
    }
    if (Date.now() >= deadline) return;
    await delay(250);
  } while (true);
}

export async function handleClaude(mode, input, rpc, runBackground = background, configDir, polling) {
  const identified = identify(input, configDir);
  if (!identified) return {};
  if (mode === "confirm") {
    await confirm(input, identified, rpc);
    return {};
  }
  if (mode === "native") {
    if (canaryMode()) return {};
    const native = snapshot(identified, input);
    if (native?.currentTitle) {
      if (snapshot(identified, input)?.currentTitle === native.currentTitle) {
        await submitNative(rpc, { ...native, revision: native.revision ?? "session-start",
          sourceScope: sourceScope(identified.configDir), hostSessionHint: hostSessionHint() });
      }
    }
    return {};
  }
  if (mode === "stop" && input.hook_event_name === "Stop" && !input.stop_hook_active) {
    if (!canaryFixtureMode()) await submitStop(input, identified, rpc);
    return {};
  }

  const start = mode === "start" && input.hook_event_name === "SessionStart" && START_SOURCES.has(input.source);
  const prompt = mode === "prompt" && input.hook_event_name === "UserPromptSubmit";
  if (!start && !prompt) return {};
  if (canaryMode() && !canaryFixtureMode() && !prompt) return {};
  const state = snapshot(identified, input);
  if (!canaryMode() && start && state?.currentTitle) {
    runBackground("native", input);
    return {};
  }
  if (!state?.revision) return {};
  const { sessionId, revision, currentTitle } = state;
  const scoped = { ...state, sourceScope: sourceScope(identified.configDir) };
  const fresh = () => {
    const current = snapshot(identified, input);
    return current?.revision === revision && current.currentTitle === currentTitle;
  };
  const { candidate, status } = await waitCandidate(rpc, scoped,
    { resume: true, timeout: 1200, initialInterval: 150, ...polling, fresh });
  if (status === "timed_out") process.stderr.write("Claude title candidate timed out; the next hook can recover the pending event.\n");
  if (!candidate) return {};
  if (!await authorizeWrite(rpc, scoped, candidate)) return {};
  const latest = snapshot(identified, input);
  if (latest?.currentTitle !== currentTitle || latest?.revision !== revision || !authorizedWriteCurrent(candidate)) return {};
  runBackground("confirm", { session_id: sessionId, transcript_path: identified.path,
    id: candidate.id, title: candidate.title, baseTitle: currentTitle,
    ...(candidate.writeToken && { writeToken: candidate.writeToken }) });
  return { hookSpecificOutput: { hookEventName: start ? "SessionStart" : "UserPromptSubmit", sessionTitle: candidate.title } };
}

async function main() {
  if (process.env.ATM_CLAUDE_TITLE_WORKER === "1") {
    process.stdout.write("{}\n");
    return;
  }
  let output = {};
  try {
    const input = await readInput();
    const rpc = bridge(readRuntime(import.meta.url), 750);
    if (input.hook_event_name === "SessionStart" || input.hook_event_name === "Stop") {
      await observeSession(rpc, { agent: "claude", sessionId: input.session_id,
        sourceScope: sourceScope(process.env.CLAUDE_CONFIG_DIR || join(homedir(), ".claude")),
        state: "awaiting_content", reason: "content_pending" });
    }
    output = await handleClaude(process.argv[2], input, rpc);
  } catch {
    process.stderr.write("标题管理器未完成 Claude 标题处理。\n");
  }
  process.stdout.write(JSON.stringify(output) + "\n");
}

export function recoverClaudeTranscript(input, identified, rpc) {
  return submitStop(input, identified, rpc);
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) await main();
