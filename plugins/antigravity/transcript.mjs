import { closeSync, fstatSync, openSync, readSync, readdirSync } from "node:fs";
import { dirname, isAbsolute, join, relative } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fingerprint, isTextConfirmation, recentTurns } from "./client.mjs";
import { readTitle } from "./annotations.mjs";
import { roots, safeID, safeStat, sameFileIdentity, samePath, transcriptPath } from "./paths.mjs";

function clean(value) {
  const text = Array.isArray(value)
    ? value.filter(part => part?.type === "text" && typeof part.text === "string").map(part => part.text).join("\n")
    : typeof value === "string" ? value : "";
  let cleaned = text;
  const request = cleaned.match(/<USER_REQUEST\b[^>]*>([\s\S]*?)<\/USER_REQUEST>/i);
  if (request) cleaned = request[1];
  for (const tag of ["ADDITIONAL_METADATA", "SYSTEM_MESSAGE", "USER_SETTINGS_CHANGE",
    "environment_context", "in-app-browser-context", "recommended_plugins",
    "skills_instructions", "app-context"]) {
    cleaned = cleaned.replace(new RegExp(`<${tag}\\b[^>]*>[\\s\\S]*?<\\/${tag}>`, "gi"), "");
  }
  return cleaned.trim();
}

const slashCommands = new Set(["/help", "/clear", "/reset", "/exit", "/quit"]);
const turnLimit = 1500;

// 在清理元数据之后按各自的预算从原文一次取样。用独立行标识省略，
// 两端都不切开 UTF-16 代理对，标识本身也计入预算。
function userExcerpt(text, limit) {
  if (text.length <= limit) return text;
  const omission = "\n…\n";
  const head = Math.floor((limit - omission.length) / 2);
  const tail = limit - omission.length - head;
  return text.slice(0, head).replace(/[\uD800-\uDBFF]$/, "") + omission +
    text.slice(-tail).replace(/^[\uDC00-\uDFFF]/, "");
}

export function identify(input, dataDir) {
  const id = input?.conversationId ?? input?.conversation_id;
  const file = input?.transcriptPath ?? input?.transcript_path;
  if (dataDir !== undefined && (typeof dataDir !== "string" || !isAbsolute(dataDir))) return;
  if (!safeID(id)) return;
  if (typeof file === "string" && (/(?:^|[\\/])\.\.(?:[\\/]|$)/.test(file) || /^\\\\/.test(file))) return;
  const candidates = dataDir ? [{ dir: dataDir, kind: "explicit" }] : roots();
  const validPath = typeof file === "string" && isAbsolute(file) &&
    !/(?:^|[\\/])\.\.(?:[\\/]|$)/.test(file) && !/^\\\\/.test(file);
  if (validPath) {
    let controlled = false;
    for (const root of candidates) {
      const normal = transcriptPath(root.dir, id);
      if (dataDir && ["transcript_full", "transcript"].some(stem => samePath(file, join(dirname(normal), "chunks", stem)))) {
        const chunks = chunkSnapshot(root.dir, file);
        if (!chunks) return;
        return { sessionId: id, path: file, transcriptRoot: root.dir, appDataDir: root.dir, chunks: chunks.stamp };
      }
      const full = normal.replace(/transcript\.jsonl$/, "transcript_full.jsonl");
      const path = dataDir && samePath(full, file) ? full : normal;
      if (!samePath(file, path)) {
        const rel = relative(root.dir, file);
        if (!isAbsolute(rel) && !rel.split(/[\\/]/).includes("..")) controlled = true;
        continue;
      }
      controlled = true;
      const info = safeStat(root.dir, path);
      if (!info) continue;
      if (!info.isFile() || info.nlink !== 1) throw new Error("Invalid Antigravity transcript");
      return { sessionId: id, path, appDataDir: root.dir, kind: root.kind, surface: root.surface ?? root.kind };
    }
    // Existing paths outside every configured root must never be accepted.
    if (controlled) {
      const exists = candidates.some(root => {
        try { return Boolean(safeStat(root.dir, file)); } catch { return false; }
      });
      const alternateTranscript = /[\\/]transcript_full\.jsonl$/i.test(file);
      if (exists && !alternateTranscript && !candidates.some(root => samePath(file, transcriptPath(root.dir, id)))) return;
    }
    if (candidates.every(root => {
      const rel = relative(root.dir, file);
      return isAbsolute(rel) || rel.split(/[\\/]/).includes("..");
    })) return;
  }
  // AGY CLI has emitted missing, stale, and transcript_full.jsonl paths. Only
  // recover by locating the unique canonical transcript under trusted roots.
  if (dataDir === undefined) return locateNative(id);
}

const chunkSort = new Intl.Collator("en", { numeric: true });

function chunkSnapshot(root, dir) {
  if (!safeStat(root, dir)?.isDirectory()) return;
  const names = readdirSync(dir).filter(name => name.length > 6 && /\.jsonl$/i.test(name))
    .sort((a, b) => chunkSort.compare(a, b) || (a < b ? -1 : Number(a > b)));
  if (!names.length || names.length > 256) return;
  const files = [];
  let total = 0;
  for (const name of names) {
    const path = join(dir, name);
    const info = safeStat(root, path);
    if (!info?.isFile() || info.nlink !== 1 || (total += info.size) > 8 * 1024 * 1024) return;
    files.push({ path, info });
  }
  return { files, stamp: JSON.stringify(files.map(({ path, info }) => [path, info.dev, info.ino, info.size, info.mtimeMs, info.ctimeMs])) };
}

function readChunks(identified) {
  const root = identified.transcriptRoot;
  const snapshot = chunkSnapshot(root, identified.path);
  if (snapshot?.stamp !== identified.chunks) return { lines: [], partial: true };
  const lines = [];
  for (const { path, info } of snapshot.files) {
    const fd = openSync(path, "r");
    try {
      const actual = fstatSync(fd);
      if (!sameFileIdentity(info, actual) || info.size !== actual.size || info.mtimeMs !== actual.mtimeMs) return { lines: [], partial: true };
      const bytes = Buffer.alloc(info.size);
      if (readSync(fd, bytes, 0, bytes.length, 0) !== bytes.length || (bytes.length && bytes.at(-1) !== 10)) return { lines: [], partial: true };
      const chunk = bytes.toString("utf8").split("\n").filter(line => line.trim());
      for (const line of chunk) JSON.parse(line);
      for (const line of chunk) lines.push(line);
    } finally { closeSync(fd); }
  }
  return chunkSnapshot(root, identified.path)?.stamp === identified.chunks
    ? { lines, partial: false, truncated: false } : { lines: [], partial: true };
}

export function locateNative(id) {
  if (!safeID(id)) return;
  const found = roots().flatMap(root => {
    const path = transcriptPath(root.dir, id);
    try {
      const info = safeStat(root.dir, path);
      if (!info) return [];
      if (!info.isFile() || info.nlink !== 1) throw new Error("Invalid Antigravity transcript");
      return [{ sessionId: id, path, appDataDir: root.dir, kind: root.kind, surface: root.surface ?? root.kind }];
    } catch (error) {
      if (error?.message === "Antigravity path redirected") throw error;
      return [];
    }
  });
  if (found.length === 1) return found[0];
}

function readWindow(identified, limit, head) {
  if (identified.chunks) return readChunks(identified);
  const info = safeStat(identified.transcriptRoot ?? identified.appDataDir, identified.path);
  if (!info) return { lines: [], partial: false };
  const fd = openSync(identified.path, "r");
  try {
    const stat = fstatSync(fd);
    if (!stat.isFile() || stat.nlink !== 1) throw new Error("Invalid Antigravity transcript");
    if (!sameFileIdentity(info, stat)) return { lines: [], partial: true };
    const start = head ? 0 : Math.max(0, stat.size - limit);
    const seek = start ? start - 1 : start;
    const buf = Buffer.alloc(Math.min(stat.size - seek, limit + 1));
    let length = 0;
    while (length < buf.length) {
      const read = readSync(fd, buf, length, buf.length - length, seek + length);
      if (!read) break;
      length += read;
    }
    if (fstatSync(fd).size !== stat.size || length !== buf.length) return { lines: [], partial: true };
    const lines = buf.subarray(0, length).toString("utf8").split(/\r?\n/);
    if (start) lines.shift();
    if (head && length < stat.size) lines.pop();
    return { lines, partial: false, truncated: start > 0 };
  } finally { closeSync(fd); }
}

function collect(identified, limit, head = false) {
  const window = readWindow(identified, limit, head);
  const rows = [];
  let partial = window.partial;
  for (const line of window.lines) {
    if (!line.trim()) continue;
    let row;
    try { row = JSON.parse(line); } catch { partial = true; rows.length = 0; continue; }
    if (!row || typeof row !== "object") continue;
    const finished = row.status === undefined || row.status === "DONE";
    const tools = Array.isArray(row.tool_calls) && row.tool_calls.length > 0;
    const step = Number.isSafeInteger(row.step_index) ? row.step_index : undefined;
    const metadata = { step, at: Date.parse(row.created_at) || undefined };
    if (row.type === "USER_INPUT" && row.source === "USER_EXPLICIT") {
      const fullText = clean(row.content);
      const text = userExcerpt(fullText, turnLimit);
      rows.push({ ...metadata, fullText, role: "user", text: finished && !slashCommands.has(text.toLowerCase()) ? text : "",
        confirmation: isTextConfirmation(text), media: Array.isArray(row.media) && row.media.length > 0, tools });
      partial = false;
    } else if (row.type === "PLANNER_RESPONSE" && row.source === "MODEL") {
      const fullText = clean(row.content);
      const text = fullText.slice(0, turnLimit);
      rows.push(finished && !tools && text ? { ...metadata, fullText, role: "assistant", text } : { role: "boundary" });
    } else if (row.source === "MODEL" || row.type === "ERROR_MESSAGE") {
      rows.push({ role: "boundary" });
    }
  }
  return { rows, partial, truncated: window.truncated };
}

export function originalGoal(identified) {
  const first = collect(identified, 256 * 1024, true).rows.find(row => row.role === "user" && row.text);
  return first && userExcerpt(first.fullText, 800);
}

export function readObservedTitle(identified) {
  return readTitle(identified.appDataDir, identified.sessionId);
}

function follows(user, answer) {
  return (user.step === undefined || answer.step === undefined || answer.step > user.step) &&
    (!user.at || !answer.at || answer.at >= user.at);
}

export function completedTurn(identified) {
  let collected = collect(identified, 1024 * 1024);
  if (collected.truncated && !collected.rows.some(row => row.role === "user")) collected = collect(identified, 8 * 1024 * 1024);
  const { rows, partial } = collected;
  const index = rows.findLastIndex(row => row.role === "user");
  const user = rows[index];
  let answer;
  for (let i = index + 1; i < rows.length; i++) {
    if (rows[i].role === "user") break;
    if (rows[i].role === "assistant" && follows(user, rows[i])) answer = rows[i];
  }
  if (partial || !user?.text || !answer || !follows(user, answer)) return;
  // 保持旧事件的幂等键，避免仅因升级摘要格式就重放已完成回合。
  const id = fingerprint(user.step, user.at, user.fullText.slice(0, turnLimit), answer.step, answer.at, answer.text);
  // 每个历史回合最多保留一条回复；工具调用前的中间答复不加入上下文。
  const totalUserTurns = rows.filter(row => row.role === "user" && row.text).length;
  const turns = [];
  let pending, reply;
  for (const row of rows) {
    if (row.role === "user") {
      if (pending && reply) turns.push(pending, reply);
      pending = row.text ? row : undefined;
      reply = undefined;
    } else if (pending && row.role === "assistant" && follows(pending, row)) {
      reply = row;
    }
  }
  turns.push(user, answer);
  const confirmationOnly = user.confirmation && !user.media && !user.tools &&
    (rows.slice(0, index).some(row => row.role === "user" && row.text) ||
      (collected.truncated && (user.step ?? 0) > 0 && Boolean(originalGoal(identified))));
  return { user, answer, revision: id, totalUserTurns, truncated: collected.truncated,
    turns: recentTurns(turns.map(({ role, text }) => ({ role, text }))), confirmationOnly };
}

export function snapshot(identified, input = {}, verified) {
  const turn = completedTurn(identified);
  if (!turn) return;
  if (verified && (verified.revision !== turn.revision || verified.user.fullText !== turn.user.fullText ||
      verified.answer.fullText !== turn.answer.fullText)) return;
  const currentTitle = readObservedTitle(identified);
  return { agent: "antigravity", sessionId: identified.sessionId, currentTitle,
    titleOrigin: currentTitle ? "unknown" : "auto",
    revision: turn.revision, project: typeof input.cwd === "string" && isAbsolute(input.cwd) ? input.cwd : undefined,
    turns: turn.turns, turnCount: turn.truncated && (turn.user.step ?? 0) > 0 && Boolean(originalGoal(identified))
      ? Math.max(2, turn.totalUserTurns) : turn.totalUserTurns,
    turnId: turn.user.step, surface: identified.surface ?? identified.kind, confirmationOnly: turn.confirmationOnly };
}


export async function waitSnapshot(identified, input, { pause = delay, signal } = {}) {
  const intervals = [150, 350, 750, 1500, 2500];
  for (const ms of intervals) {
    if (ms) await pause(ms, undefined, { signal });
    const session = identified ?? identify(input);
    if (!session) continue;
    const state = snapshot(session, input);
    if (state) return { identified: session, state };
  }
}
