import { createHash } from "node:crypto";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { createInterface } from "node:readline";
import { setTimeout as delay } from "node:timers/promises";

const [pluginDir, start, after] = process.argv.slice(1);
const load = name => import(pathToFileURL(join(pluginDir, name)).href);
const { transcriptPath } = await load("paths.mjs");
const { completedTurn, identify, snapshot } = await load("transcript.mjs");
const { processTurn } = await load("index.mjs");
const { observeSettlements, settlementCursor } = await load("settlements.mjs");
const { diagnostic } = await load("diagnostics.mjs");
if (typeof settlementCursor !== "function") throw new Error("ACP observer requires the matching Antigravity adapter");
function match(row, since) {
  const identified = identify({ conversationId: row.native, transcriptPath: row.transcriptFile ?? transcriptPath(row.root, row.native) }, row.root);
  if (!identified) return;
  if (row.titleRoot && row.titleRoot !== row.root) {
    identified.transcriptRoot = row.root;
    identified.appDataDir = row.titleRoot;
  }
  const turn = completedTurn(identified);
  if (!turn?.answer.at || turn.answer.at <= since) return;
  if (row.startedAt) {
    const digest = text => createHash("sha256").update(text.trim()).digest("hex");
    // AGY created_at is truncated to whole seconds. Compare at the recorded precision.
    if (!turn.user.at || turn.user.at > turn.answer.at || turn.truncated || Math.floor(turn.user.at / 1000) < Math.floor(row.startedAt / 1000) || turn.answer.at > row.at ||
        digest(turn.user.fullText ?? turn.user.text) + digest(turn.answer.fullText ?? turn.answer.text) !== row.roundContent) return;
  } else if (Math.abs(turn.answer.at - row.at) > 5000) return;
  const state = snapshot(identified, {}, turn);
  if (state?.revision === turn.revision) return { identified, state };
}

const input = createInterface({ input: process.stdin });
const rpc = parentRPC(input, process.stdout, diagnostic);
async function readPage(since, after, limit) {
  const page = await rpc(null, "settlements.page", { since, after, limit });
  for (const row of page.rows) row.key = JSON.stringify([row.root, row.orca, row.native]);
  return page;
}
// 暂时未获核验时让出任务槽。同一结算退避，新回合不继承等待时间。
const pendingChecks = new Map();
async function processSettlement(row, identified, state, options) {
  const last = pendingChecks.get(row.key);
  const proof = JSON.stringify([state.revision, row.scope, row.titleRoot, row.at, row.roundContent]);
  const prior = last?.proof === proof ? last : undefined;
  if (prior && prior.due > Date.now()) return false;
  const handled = await processTurn({}, identified, state,
    (method, params, signal) => rpc(row, method, params, signal), { ...options, scope: row.scope });
  pendingChecks.delete(row.key);
  if (!handled && !options.signal.aborted) {
    const wait = Math.min(60000, (prior?.wait ?? 1500) * 2);
    pendingChecks.set(row.key, { proof, due: Date.now() + wait, wait });
    if (pendingChecks.size > 256) pendingChecks.delete(pendingChecks.keys().next().value);
  }
  return handled;
}
const observer = observeSettlements({
  started: Number(start),
  after,
  read: readPage,
  current: async (row, since) => (await rpc(null, "settlements.page", { since, only: row.orca, limit: 1 })).rows[0],
  match,
  change: row => JSON.stringify([row.orca, row.native, row.at, row.root, row.titleRoot, row.scope, row.transcriptFile, row.startedAt, row.roundContent]),
  process: processSettlement,
});
const controller = new AbortController();
input.once("close", () => { observer.stop(); controller.abort(); });
while (!controller.signal.aborted) {
  await observer.scan();
  try { await delay(3000, undefined, { signal: controller.signal }); }
  catch (error) { if (!controller.signal.aborted) throw error; }
}
