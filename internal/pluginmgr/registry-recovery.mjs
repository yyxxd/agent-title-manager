import { fstatSync, lstatSync, openSync, closeSync, readSync, realpathSync } from "node:fs";
import { isAbsolute, join, relative, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const [adapter, agent, home, sessionId, path, start, token] = process.argv.slice(1);
const load = file => import(pathToFileURL(join(adapter, file)).href);
const api = await load("client.mjs");
const runtime = api.readRuntime(pathToFileURL(join(adapter, "client.mjs")));
const callBridge = api.bridge(runtime);
const rpc = (method, params, signal) => callBridge(method, token && method === "event.submit" ?
  { ...params, recoveryToken: token } : params, signal);
const eligibility = revision => rpc("event.eligibility", {
  agent, sessionId, revision, sourceScope: api.sourceScope(agent === "pi" ? path : home),
});
const since = Number(start);
const at = value => typeof value === "number" ? value : Date.parse(value);
const freshAt = value => Number.isFinite(at(value)) && at(value) >= since && at(value) <= Date.now() + 60_000;
const equal = (a, b) => process.platform === "win32" ? a.toLowerCase() === b.toLowerCase() : a === b;

function fencedFile() {
  const rel = relative(home, path);
  if (!rel || isAbsolute(rel) || rel.split(/[\\/]/).includes("..") || !equal(realpathSync.native(path), resolve(path))) {
    throw new Error("unverified session path");
  }
  const before = lstatSync(path);
  if (!before.isFile() || before.nlink !== 1) throw new Error("unverified session file");
  return before;
}

const sameFile = (a, b) => a.ino === b.ino && a.dev === b.dev && a.size === b.size && a.mtimeMs === b.mtimeMs && a.ctimeMs === b.ctimeMs;

function readRows() {
  const before = fencedFile();
  const max = Math.min(before.size, 512 * 1024);
  const fd = openSync(path, "r");
  const offset = before.size - max;
  const bytes = Buffer.alloc(max);
  try {
    const checked = fstatSync(fd);
    if (!sameFile(before, checked) || readSync(fd, bytes, 0, max, offset) !== max || !sameFile(before, fstatSync(fd))) return [];
  } finally { closeSync(fd); }
  const lines = bytes.toString("utf8").split("\n");
  if (offset) lines.shift();
  if (lines.at(-1)?.trim()) {
    try { JSON.parse(lines.at(-1)); }
    catch { return []; }
  }
  return lines.filter(line => line.trim()).map(line => JSON.parse(line));
}

async function restoreCodex(rows) {
  const lifecycle = rows.findLast(row => row.type === "event_msg" &&
    ["task_started", "task_complete", "turn_started", "turn_complete", "turn_aborted"].includes(row.payload?.type));
  if (!lifecycle || !["task_complete", "turn_complete"].includes(lifecycle.payload.type)) return false;
  const turn = lifecycle.payload.turn_id;
  if (!api.safeID(turn)) return false;
  if (!freshAt(lifecycle.timestamp ?? lifecycle.payload.completed_at)) return true;
  const { findCodex, withAppServer } = await load("app-server.mjs");
  const { handleCodex } = await load("index.mjs");
  const eligible = await eligibility(turn);
  if (eligible?.locked) return true;
  if (eligible?.scopeUnverified || !Number.isSafeInteger(eligible?.epoch)) return false;
  const binary = findCodex(runtime.codexPath);
  return handleCodex("stop", { session_id: sessionId, turn_id: turn }, rpc,
    action => withAppServer(binary, action, { ...process.env, CODEX_HOME: home }),
    { protectionEpoch: eligible.epoch, timeout: 1800 });
}

async function restoreClaude(rows) {
  const last = rows.findLast(row => row.sessionId === sessionId && !row.isSidechain && !row.isMeta &&
    (row.type === "user" || row.type === "assistant"));
  if (!last || last.type !== "assistant" || last.message?.stop_reason !== "end_turn") return false;
  if (!freshAt(last.timestamp)) return true;
  const { identify } = await load("transcript.mjs");
  const { recoverClaudeTranscript } = await load("index.mjs");
  const input = { session_id: sessionId, transcript_path: path, last_assistant_message: last.message.content, cwd: last.cwd };
  const identified = identify(input, home);
  if (!identified) return false;
  const state = await eligibility();
  return !state?.scopeUnverified && (state?.locked || recoverClaudeTranscript(input, identified, rpc));
}

async function restoreAntigravity(rows) {
  const { identify, completedTurn, snapshot } = await load("transcript.mjs");
  const { processTurn } = await load("index.mjs");
  const identified = identify({ conversationId: sessionId, transcriptPath: path }, home);
  if (!identified || rows.findLast(row => row.type === "ERROR_MESSAGE" || row.type === "PLANNER_RESPONSE")?.type === "ERROR_MESSAGE") return false;
  const turn = completedTurn(identified);
  if (!turn?.answer.at) return false;
  if (!freshAt(turn.answer.at)) return true;
  const eligible = await eligibility();
  if (eligible?.scopeUnverified) return false;
  if (eligible?.locked) return true;
  const state = snapshot(identified, {}, turn);
  if (state?.revision !== turn.revision) return false;
  return processTurn({}, identified, state, rpc, {
    waitCandidate: (call, resume, options) => api.waitCandidate(call, resume, { ...options, timeout: 1800 }),
  });
}

function* reversePiLines(fd, length) {
  let carry = Buffer.alloc(0);
  for (let end = length; end > 0;) {
    const size = Math.min(end, 64 * 1024);
    const part = Buffer.allocUnsafe(size);
    if (readSync(fd, part, 0, size, end - size) !== size) throw new Error("session changed");
    end -= size;
    const bytes = Buffer.concat([part, carry]);
    let next = bytes.length;
    for (let nl = bytes.lastIndexOf(10, next - 1); nl >= 0;) {
      const wire = bytes.subarray(nl + 1, next);
      if (wire.length > 8 * 1024 * 1024) throw new SyntaxError("oversized Pi record");
      if (wire.length) yield JSON.parse(wire.toString("utf8"));
      next = nl;
      if (next === 0) break;
      nl = bytes.lastIndexOf(10, next - 1);
    }
    carry = bytes.subarray(0, next);
    if (carry.length > 8 * 1024 * 1024) throw new SyntaxError("oversized Pi record");
  }
  if (carry.length) yield JSON.parse(carry.toString("utf8"));
}

function piSnapshot() {
  const before = fencedFile();
  const fd = openSync(path, "r");
  let header, leaf, parent, title, originalGoal;
  const messages = [], visited = new Set();
  try {
    if (!sameFile(before, fstatSync(fd))) return;
    for (const row of reversePiLines(fd, before.size)) {
      if (header || !row || typeof row.type !== "string") throw new SyntaxError("invalid Pi record");
      if (row.type === "session") {
        header = row;
        continue;
      }
      if (row.type === "session_info" && title === undefined) {
        if (typeof row.name !== "string") throw new SyntaxError("invalid Pi name");
        title = row.name;
      }
      if (typeof row.id !== "string") throw new SyntaxError("invalid Pi entry ID");
      if (visited.has(row.id)) throw new SyntaxError("duplicate Pi branch entry");
      if (leaf !== undefined && row.id !== parent) continue;
      if (row.parentId !== null && typeof row.parentId !== "string") throw new SyntaxError("invalid Pi parent");
      leaf ??= row.id;
      parent = row.parentId;
      visited.add(row.id);
      if (visited.size > 131072) throw new SyntaxError("Pi branch exceeds validation budget");
      if (row.type === "message" && ["user", "assistant"].includes(row.message?.role)) {
        if (messages.length < 16) messages.push(row);
        if (row.message.role === "user") originalGoal = api.textOf(row.message.content);
      }
    }
    if (!sameFile(before, fstatSync(fd))) return;
  } finally { closeSync(fd); }
  if (header?.id !== sessionId || header.version !== 3 || (leaf && parent !== null)) {
    throw new SyntaxError("invalid Pi session branch");
  }
  const last = messages[0];
  if (last?.message.role !== "assistant" || last.message.stopReason !== "stop") return;
  const turns = api.recentTurns(messages.reverse().map(({ message }) => ({ role: message.role, text: api.textOf(message.content) })));
  if (!turns.length) return;
  const currentTitle = title ?? "";
  return {
    timestamp: last.timestamp, before,
    state: { agent, sessionId, revision: api.fingerprint(leaf, turns), turns, currentTitle, titleOrigin: api.nativeOrigin(currentTitle),
      sourceScope: api.sourceScope(path), nativeHandle: path, project: header.cwd,
      originalGoal },
  };
}

async function restorePi() {
  const found = piSnapshot();
  if (!found) return false;
  if (!freshAt(found.timestamp)) return true;
  const eligible = await eligibility();
  if (eligible?.scopeUnverified) return false;
  if (eligible?.locked) return true;
  const { state } = found;
  const fresh = () => sameFile(found.before, fencedFile());
  return (await api.submitEvent(rpc, state, { fresh }))?.accepted === true;
}

const recover = { codex: restoreCodex, claude: restoreClaude, antigravity: restoreAntigravity, pi: restorePi }[agent];
try {
  const done = recover && Number.isSafeInteger(since) && since > 0 && api.safeID(sessionId) &&
    await recover(agent === "pi" ? undefined : readRows());
  process.stdout.write(JSON.stringify({ done: done === true }));
} catch (error) {
  if (!(error instanceof SyntaxError)) throw error;
  process.stdout.write(JSON.stringify({ done: false, issue: "format_changed" }));
}
