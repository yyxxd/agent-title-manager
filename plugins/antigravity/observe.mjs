import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";
import { bridge, readRuntime, sourceScope } from "./client.mjs";
import { diagnostic } from "./diagnostics.mjs";
import { observeSettlements, settlementCursor } from "./settlements.mjs";
import { processTurn } from "./index.mjs";
import { roots, transcriptPath, uuid } from "./paths.mjs";
import { openDatabase } from "./summaries.mjs";
import { hasLease } from "./leases.mjs";
import { completedTurn, identify, snapshot } from "./transcript.mjs";

function readRows(root, name, sql, ...args) {
  const db = openDatabase(root, name);
  if (!db) return [];
  try { return db.prepare(sql).all(...args); }
  finally { db.close(); }
}

export function readDesktopSettlements(root, since, after = "", limit = 4, only = "") {
  return readRows(root.dir, "conversation_summaries.db", `
    SELECT conversation_id AS native, step_count AS steps, last_user_input_step_index AS userStep,
      last_modified_time AS modified
    FROM conversation_summaries
    WHERE status = 'CASCADE_RUN_STATUS_IDLE' AND not_fully_idle = 0
      AND julianday(last_modified_time) > julianday(?, 'unixepoch')
      AND conversation_id COLLATE BINARY > ?
      AND length(conversation_id) = 36 AND conversation_id NOT GLOB '*[^a-fA-F0-9-]*'
      AND (? = '' OR conversation_id = ?)
    ORDER BY conversation_id COLLATE BINARY LIMIT ?`, since / 1000, after, only, only, limit);
}

export function matchDesktopSettlement(root, row, since) {
  if (!uuid(row.native)) return;
  const identified = identify({ conversationId: row.native, transcriptPath: transcriptPath(root.dir, row.native) }, root.dir);
  if (!identified) return;
  const turn = completedTurn(identified);
  if (!turn?.answer.at || turn.answer.at <= since || turn.answer.step === undefined ||
      row.steps <= turn.answer.step || !Number.isInteger(row.userStep) || row.userStep < 0 || row.userStep !== turn.user.step) return;
  const state = snapshot(identified, {}, turn);
  if (state?.revision === turn.revision) return { identified, state };
}

export function createObserver(rpc, { started, profile, process = processTurn } = {}) {
  const observedRoots = roots().filter(root => root.kind === "desktop" || root.kind === "cli");
  const create = root => observeSettlements({
    ...(started === undefined ? settlementCursor(profile, `agy-${root.kind}-${sourceScope(root.dir)}`) : { started }),
    read: (since, after, limit) => {
      const rows = readDesktopSettlements(root, since, after, limit);
      return { rows, next: rows.length === limit ? rows.at(-1).native : "" };
    },
    current: (row, since) => readDesktopSettlements(root, since, "", 1, row.native)[0],
    match: (row, since) => matchDesktopSettlement(root, row, since),
    change: row => JSON.stringify([row.native, row.steps, row.userStep, row.modified]),
    process: (_row, identified, state, options) => {
      if (hasLease(identified.appDataDir, identified.sessionId)) {
        diagnostic("observer.lease.deferred");
        return false;
      }
      return process({}, identified, state, rpc, options);
    },
  });
  const observers = new Map();
  let stopped = false;
  return { scan: () => Promise.all(observedRoots.map(root => {
    if (stopped) return;
    try {
      if (!observers.has(root)) observers.set(root, create(root));
      return observers.get(root).scan();
    } catch (error) { diagnostic("observer.checkpoint.failed", error); }
  })), stop: () => {
    stopped = true;
    for (const observer of observers.values()) observer.stop();
  } };
}

async function main() {
  try {
    const observer = createObserver(bridge(readRuntime(import.meta.url), 1000), { profile: process.argv[2] });
    diagnostic("observer.started");
    // 父进程持有 stdin，意外退出时观察器也会停止。
    let closed = false;
    process.stdin.resume();
    process.stdin.once("end", () => { closed = true; observer.stop(); });
    while (!closed) {
      await observer.scan();
      await delay(3000);
    }
  } catch (error) {
    diagnostic("observer.failed", error);
    process.exitCode = 1;
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) await main();
