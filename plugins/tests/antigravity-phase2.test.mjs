import assert from "node:assert/strict";
import { createServer } from "node:http";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { homedir, tmpdir } from "node:os";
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
  const home = join(homedir(), ".atm-home-test");
  const environment = { ...process.env, GEMINI_HOME: join(home, "managed") };
  assert.equal(roots(environment).some(root => root.dir === environment.GEMINI_HOME), true);
  assert.equal(roots({ ...environment, GEMINI_HOME: "\\\\server\\share" }).some(root => root.dir === "\\\\server\\share"), false);
  environment.GEMINI_HOME = process.platform === "win32" ? "C:\\outside\\managed" : "/var/tmp/outside/managed";
  assert.equal(roots(environment).some(root => root.dir === environment.GEMINI_HOME), false);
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

test("AGY chunked transcript follows numeric order and rejects incomplete segments", async t => {
  const fixture = await transcript(t, []);
  const chunks = join(fixture.path, "..", "chunks", "transcript_full");
  await mkdir(chunks, { recursive: true });
  await writeFile(join(chunks, "10.jsonl"), JSON.stringify({
    type: "PLANNER_RESPONSE", source: "MODEL", step_index: 2, content: "结束",
  }) + "\n");
  await writeFile(join(chunks, "2.jsonl"), JSON.stringify({
    type: "USER_INPUT", source: "USER_EXPLICIT", step_index: 1, content: "开始",
  }) + "\n");
  const resolve = () => identify({ conversationId: fixture.id, transcriptPath: chunks }, fixture.root);
  assert.deepEqual(snapshot(resolve())?.turns?.map(turn => turn.text), ["开始", "结束"]);
  await writeFile(join(chunks, "10.jsonl"), '{"type":"PLANNER_RESPONSE"');
  assert.equal(snapshot(resolve()), undefined);
});

test("writeTitleOfficial performs read CAS, update, and independent readback", async t => {
  const requests = [];
  let title = "old";
  const server = createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    const body = JSON.parse(Buffer.concat(chunks));
    requests.push([req.url, body]);
    assert.equal(req.headers["connect-protocol-version"], "1");
    assert.equal(req.headers["x-antigravity-csrf-token"], "csrf");
    if (req.url.endsWith("GetConversation")) {
      res.end(JSON.stringify({ annotations: { title } }));
    } else {
      title = body.annotations.title;
      res.end(JSON.stringify({ annotations: { title } }));
    }
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  process.env.ANTIGRAVITY_LS_ADDRESS = `http://127.0.0.1:${port}`;
  process.env.ANTIGRAVITY_CSRF_TOKEN = "csrf";
  t.after(() => { server.close(); delete process.env.ANTIGRAVITY_LS_ADDRESS; delete process.env.ANTIGRAVITY_CSRF_TOKEN; });
  assert.equal(await writeTitleOfficial("id", "new", "old"), true);
  assert.deepEqual(requests.map(([url]) => url), [
    "/product.v1.ConversationService/GetConversation",
    "/product.v1.ConversationService/UpdateConversation",
    "/product.v1.ConversationService/GetConversation",
  ]);
});

test("writeTitleOfficial refuses CAS conflicts without update", async t => {
  let updates = 0;
  const server = createServer((req, res) => {
    if (req.url.endsWith("UpdateConversation")) updates++;
    res.end(JSON.stringify({ annotations: { title: "user title" } }));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  process.env.ANTIGRAVITY_LS_ADDRESS = `127.0.0.1:${port}`;
  process.env.ANTIGRAVITY_CSRF_TOKEN = "csrf";
  t.after(() => { server.close(); delete process.env.ANTIGRAVITY_LS_ADDRESS; delete process.env.ANTIGRAVITY_CSRF_TOKEN; });
  await assert.rejects(() => writeTitleOfficial("id", "new", "old"), error => error.code === "official_conflict");
  assert.equal(updates, 0);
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
  const observer = observeSettlements({ started: Date.now(), read: async () => ({ rows: [{ native: "n", revision: "r" }], next: "" }),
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
