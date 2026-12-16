import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { link, mkdtemp, readFile, realpath, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";

const exec = promisify(execFile);
const worker = await readFile(new URL("../../internal/pluginmgr/registry-recovery.mjs", import.meta.url), "utf8");
const id = "6dfb3d8c-6914-4394-853f-999affec2f6b";
const now = Date.now();
const timestamp = new Date(now).toISOString();

const fixtures = {
  codex: [{ type: "event_msg", timestamp, payload: { type: "task_complete", turn_id: "fresh-turn" } }],
  claude: [{ type: "assistant", sessionId: id, timestamp, message: { stop_reason: "end_turn", content: "Done" } }],
  antigravity: [{ type: "PLANNER_RESPONSE", created_at: timestamp, timestamp }],
  pi: [{ type: "session", id, version: 3 }, {
    type: "custom", id: "large", parentId: null, data: "x".repeat(5 * 1024 * 1024),
  }, {
    type: "message", id: "user", parentId: "large", timestamp, message: { role: "user", content: "Task" },
  }, {
    type: "message", id: "assistant", parentId: "user", timestamp, message: { role: "assistant", stopReason: "stop", content: "Done" },
  }],
};

test("registry recovery routes completed native fixtures and excludes pre-cutover work for all four agents", async t => {
  const fixture = await mkdtemp(join(tmpdir(), "atm-native-recovery-"));
  t.after(() => rm(fixture, { recursive: true, force: true }));
  // The production launcher supplies verified canonical paths. A Windows CI
  // TMP alias such as RUNNER~1 is not the spelling the worker receives.
  const root = await realpath(fixture);
  const trace = join(root, "host-calls");
  const audit = `import { appendFileSync } from "node:fs"; const hit = kind => appendFileSync(${JSON.stringify(trace)}, kind + "\\n");`;
  await writeFile(join(root, "client.mjs"), `
    ${audit}
    export const safeID = x => /^[a-z0-9-]+$/.test(x);
    export const readRuntime = () => ({});
    export const bridge = () => async () => ({epoch: 0});
    export const fingerprint = leaf => leaf;
    export const nativeOrigin = () => "auto";
    export const sourceScope = () => "scope";
    export const recentTurns = x => x;
    export const textOf = x => x ?? "";
    export const submitEvent = async (_rpc, state, options) => { hit("pi"); return {accepted: state.revision === "assistant" && options.fresh()}; };
  `);
  await writeFile(join(root, "app-server.mjs"), "export const findCodex = () => 'fixture'; export const withAppServer = () => null;");
  await writeFile(join(root, "index.mjs"), `
    ${audit}
    export const handleCodex = async (mode, input) => { hit("codex"); return mode === "stop" && input.turn_id === "fresh-turn"; };
    export const recoverClaudeTranscript = async input => { hit("claude"); return input.last_assistant_message === "Done"; };
    export const processTurn = async (_input, _id, state) => { hit("antigravity"); return state.revision === "fresh-turn"; };
  `);
  await writeFile(join(root, "transcript.mjs"), `
    import { readFileSync } from "node:fs";
    export const identify = input => ({path: input.transcriptPath || input.transcript_path});
    export const completedTurn = input => ({revision: "fresh-turn", answer: {at: Date.parse(JSON.parse(readFileSync(input.path)).created_at)}});
    export const snapshot = () => ({revision: "fresh-turn"});
  `);
  for (const [agent, rows] of Object.entries(fixtures)) {
    await writeFile(trace, "");
    const path = join(root, "events.jsonl");
    const run = async cutoff => JSON.parse((await exec(process.execPath,
      ["--input-type=module", "-e", worker, root, agent, root, id, path, String(cutoff)])).stdout);
    await writeFile(path, rows.map(value => JSON.stringify(value)).join("\n"));
    assert.equal((await run(now - 1000)).done, true, agent);
    assert.equal((await run(now + 1000)).done, true, agent);
    assert.equal(await readFile(trace, "utf8"), agent + "\n");
  }
  const transcript = join(root, "events.jsonl");
  const raw = path => exec(process.execPath,
    ["--input-type=module", "-e", worker, root, "pi", root, id, path, String(now - 1000)]);
  const hardlink = join(root, "hardlink.jsonl");
  await link(transcript, hardlink);
  await assert.rejects(raw(hardlink), /unverified session file/);
  const redirected = join(root, "redirected");
  await symlink(root, redirected, process.platform === "win32" ? "junction" : "dir");
  await assert.rejects(raw(join(redirected, "events.jsonl")), /unverified session path/);
});
