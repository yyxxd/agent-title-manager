import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import test from "node:test";
import { roots, safeStat } from "../antigravity/paths.mjs";
import { identify, snapshot } from "../antigravity/transcript.mjs";
import { observeSettlements } from "../antigravity/settlements.mjs";
import { writeTitleOfficial } from "../antigravity/annotations.mjs";

async function transcript(t, rows) {
  const root = await mkdtemp(join(tmpdir(), "atm-phase2-"));
  const id = "phase2_1";
  const dir = join(root, "brain", id, ".system_generated", "logs");
  await mkdir(dir, { recursive: true });
  const path = join(dir, "transcript.jsonl");
  await writeFile(path, rows.map(row => JSON.stringify(row)).join("\n"));
  t.after(() => rm(root, { recursive: true, force: true }));
  return { root, id, path, identified: identify({ conversationId: id, transcriptPath: path }, root) };
}

test("GEMINI_HOME roots and safeStat reject untrusted paths", async t => {
  const home = await mkdtemp(join(tmpdir(), "atm-home-"));
  const prior = process.env.GEMINI_HOME;
  process.env.GEMINI_HOME = join(home, "managed");
  t.after(() => { if (prior === undefined) delete process.env.GEMINI_HOME; else process.env.GEMINI_HOME = prior; });
  assert.equal(roots().some(root => root.source === "environment"), true);
  assert.equal(roots().some(root => root.dir === "\\\\server\\share"), false);
  process.env.GEMINI_HOME = process.platform === "win32" ? "C:\\outside\\managed" : "/var/tmp/outside/managed";
  assert.equal(roots().some(root => root.source === "environment"), false);
  assert.throws(() => safeStat("\\\\server\\share", "\\\\server\\share\\x"), error => error.code === "root_unregistered");
  assert.throws(() => safeStat(home, join(home, "..", "escaped")), error => error.code === "path_escaped");
});

test("transcript cleans system XML and preserves turn boundaries", async t => {
  const content = `<ADDITIONAL_METADATA>${"x".repeat(1800)}</ADDITIONAL_METADATA><USER_REQUEST>真实诉求</USER_REQUEST>`;
  const f = await transcript(t, [
    { type: "USER_INPUT", source: "USER_EXPLICIT", step_index: 1, content },
    { type: "PLANNER_RESPONSE", source: "MODEL", step_index: 2, content: "最新回复" },
  ]);
  const state = snapshot(f.identified);
  assert.equal(state.turnCount, 1);
  assert.equal(state.turns.at(-2).text, "真实诉求");
  assert.equal(state.turns.at(-1).text, "最新回复");
});

test("writeTitleOfficial sends protocol and csrf headers", async t => {
  const server = createServer((req, res) => {
    assert.equal(req.headers["connect-protocol-version"], "1");
    assert.equal(req.headers["x-antigravity-csrf-token"], "csrf");
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ annotations: { title: "same" } }));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  process.env.ANTIGRAVITY_LS_ADDRESS = `127.0.0.1:${port}`;
  process.env.ANTIGRAVITY_CSRF_TOKEN = "csrf";
  t.after(() => { server.close(); delete process.env.ANTIGRAVITY_LS_ADDRESS; delete process.env.ANTIGRAVITY_CSRF_TOKEN; });
  assert.equal(await writeTitleOfficial("id", "same", "same"), true);
});

test("observeSettlements retries unhandled rows and records handled rows", async () => {
  let calls = 0;
  const observer = observeSettlements({ started: Date.now(), read: async () => [{ native: "n", revision: "r" }],
    change: row => row.revision, match: row => ({ identified: {}, state: { revision: row.revision } }),
    process: async () => ++calls > 1 });
  await observer.scan();
  await new Promise(resolve => setImmediate(resolve));
  await observer.scan();
  await new Promise(resolve => setImmediate(resolve));
  await observer.scan();
  assert.equal(calls, 2);
  observer.stop();
});
