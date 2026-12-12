import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { readTitle, writeTitle } from "../antigravity/annotations.mjs";
import { createObserver, readDesktopSettlements } from "../antigravity/observe.mjs";
import { observeSettlements, settlementCursor, settlementStart } from "../antigravity/settlements.mjs";
import { sourceScope } from "../antigravity/client.mjs";
import { roots, safeStat, transcriptPath } from "../antigravity/paths.mjs";
import { identify, locateNative } from "../antigravity/transcript.mjs";

const desktopId = "a68b5391-bfed-45ae-948e-259bb4abf011";
const acpId = "b68b5391-bfed-45ae-948e-259bb4abf012";
const manualId = "b68b5391-bfed-45ae-948e-259bb4abf013";

test("settlement pages advance on a broken row and recover after a long interruption", async () => {
  const floor = Date.now() - 86_400_000;
  const rows = ["a", "b", "c"].map(native => ({ native, at: floor + 1000 }));
  const seen = [];
  let broken = true;
  const observer = observeSettlements({
    started: floor, pageSize: 2,
    read: (since, after, limit) => {
      const page = rows.filter(row => row.at > since && row.native > after).slice(0, limit);
      return { rows: page, next: page.length === limit ? page.at(-1).native : "" };
    },
    current: row => row,
    match: row => {
      if (row.native === "a" && broken) throw new Error("temporarily unreadable");
      return { identified: row, state: { revision: "same", currentTitle: "" } };
    },
    change: row => row.at,
    process: async (row, _identified, _state, { canWrite }) => {
      assert.equal(await canWrite(), true);
      seen.push(row.native);
      return true;
    },
  });
  await Promise.all([observer.scan(), observer.scan()]);
  await observer.scan();
  assert.deepEqual(seen, ["b", "c"]);
  broken = false;
  await observer.scan();
  assert.deepEqual(seen, ["b", "c", "a"]);
  observer.stop();
});

test("activation checkpoint survives restart and keeps a bounded path across equal times", async t => {
  const { temp, desktop } = await isolated(t);
  await mkdir(desktop.dir, { recursive: true });
  const partition = `agy-desktop-${sourceScope(desktop.dir)}`;
  const floor = Date.now() - 86_400_000;
  assert.equal(settlementStart(temp, partition, floor), floor);
  assert.equal(settlementStart(temp, partition, floor + 90_000), floor);
  assert.equal(settlementStart(temp, `agy-cli-${sourceScope(desktop.dir)}`, floor + 90_000), floor + 90_000);
  const db = summaries(join(desktop.dir, "conversation_summaries.db"));
  const insert = db.prepare("INSERT INTO conversation_summaries VALUES (?,?,?,?,?,?,?,?,?)");
  const id = n => `a68b5391-bfed-45ae-948e-${String(n).padStart(12, "0")}`;
  const add = (n, at) => insert.run(id(n), "", "", null, "CASCADE_RUN_STATUS_IDLE", 0, 7, new Date(at).toISOString(), 3);
  add(0, floor - 1);
  for (let n = 1; n <= 70; n++) add(n, floor + 60_000);
  const found = [];
  for (let after = ""; ; after = found.at(-1)) {
    const rows = readDesktopSettlements(desktop, floor, after, 4);
    assert.ok(rows.length <= 4);
    found.push(...rows.map(row => row.native));
    if (rows.length < 4) break;
  }
  assert.deepEqual(found, Array.from({ length: 70 }, (_, i) => id(i + 1)));
  settlementCursor(temp, partition).advance(id(70));
  const resumed = settlementCursor(temp, partition);
  assert.equal(resumed.after, id(70));
  assert.equal(resumed.started, floor);
  add(71, floor + 1000);
  assert.equal(readDesktopSettlements(desktop, resumed.started, resumed.after)[0].native, id(71));
  resumed.advance("");
  assert.equal(settlementCursor(temp, partition).after, "");
  assert.deepEqual(readDesktopSettlements(desktop, Date.now()), []);
  db.close();
});

test("a binding change while a job runs other scans leaves the old write blocked", async () => {
  let row = { native: desktopId, root: "account-old", revision: "round-old" };
  let proceed;
  const gate = new Promise(resolve => { proceed = resolve; });
  const writes = [];
  const observer = observeSettlements({
    started: 1,
    read: () => ({ rows: [row], next: "" }),
    current: () => row,
    match: item => ({ identified: item, state: { revision: item.revision } }),
    change: item => JSON.stringify([item.native, item.root, item.revision]),
    process: async (item, _identified, _state, { canWrite }) => {
      if (item.revision === "round-old") await gate;
      if (await canWrite()) writes.push(item.revision);
      return true;
    },
  });
  await observer.scan();
  row = { ...row, root: "account-new", revision: "round-new" };
  await observer.scan();
  proceed();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(writes, []);
  await observer.scan();
  assert.deepEqual(writes, ["round-new"]);
  observer.stop();
});

async function isolated(t) {
  const temp = await mkdtemp(join(tmpdir(), "atm-antigravity-observe-"));
  t.after(() => rm(temp, { recursive: true, force: true }));
  const environment = { USERPROFILE: temp, HOME: temp, ANTIGRAVITY_DATA_DIR: undefined,
    ANTIGRAVITY_APP_DATA_DIR: undefined, GEMINI_HOME: undefined };
  const before = Object.fromEntries(Object.keys(environment).map(key => [key, process.env[key]]));
  for (const [key, value] of Object.entries(environment)) {
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
  t.after(() => {
    for (const [key, value] of Object.entries(before)) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
  });
  return { temp, desktop: roots().find(r => r.kind === "desktop") };
}

async function transcript(root, id, time) {
  const path = transcriptPath(root.dir, id);
  await mkdir(dirname(path), { recursive: true });
  const created_at = new Date(time).toISOString();
  const rows = [
    { type: "USER_INPUT", source: "USER_EXPLICIT", status: "DONE", step_index: 3, content: "request", created_at },
    { type: "PLANNER_RESPONSE", source: "MODEL", status: "DONE", step_index: 6, content: "answer", created_at },
  ];
  await writeFile(path, rows.map(row => JSON.stringify(row) + "\n").join(""));
  return path;
}

function summaries(path) {
  const db = new DatabaseSync(path);
  db.exec(`CREATE TABLE conversation_summaries (
    conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT, raw_summary BLOB, status TEXT,
    not_fully_idle INTEGER, step_count INTEGER, last_modified_time TEXT, last_user_input_step_index INTEGER
  );`);
  return db;
}

function seedSearchIndex(db, title) {
  const declaration = "CREATE VIRTUAL TABLE conversations_fts USING fts5(conversation_id UNINDEXED, chunk_index UNINDEXED, title)";
  try {
    db.exec(declaration);
    db.prepare("INSERT INTO conversations_fts VALUES (?,?,?)").run(desktopId, -1, title);
    return true;
  } catch (error) {
    if (error?.code !== "ERR_SQLITE_ERROR" || error.message !== "no such module: fts5") throw error;
    // 模拟由 Antigravity 创建的数据库，由缺少 FTS5 的随附 Node 打开。
    db.exec("PRAGMA writable_schema=ON");
    db.prepare("INSERT INTO sqlite_schema VALUES ('table','conversations_fts','conversations_fts',0,?)").run(declaration);
    db.exec("PRAGMA writable_schema=OFF");
    return false;
  }
}

const stringField = (field, value) => {
  const bytes = Buffer.from(value);
  assert.ok(bytes.length < 128);
  return Buffer.concat([Buffer.of(field * 8 + 2, bytes.length), bytes]);
};

test("summary stores remain unchanged when annotations are written", async t => {
  const { desktop } = await isolated(t);
  await mkdir(desktop.dir, { recursive: true });
  const file = join(desktop.dir, "conversation_summaries.db");
  const cache = join(desktop.dir, "agyhub_summaries_proto.pb");
  const preview = "keep this preview";
  const title = '改名 "新"';
  const pack = name => Buffer.concat([stringField(1, preview), stringField(9, "keep summary field"),
    stringField(15, Buffer.concat([stringField(1, name), stringField(2, "keep nested")]))]);
  const entry = (id, data) => stringField(1, Buffer.concat([stringField(1, id), stringField(2, data)]));
  const untouched = entry(acpId, pack("keep other"));
  const untitled = stringField(1, preview);
  const newlyTitled = Buffer.concat([untitled, stringField(15, stringField(1, title))]);
  const db = summaries(file);
  db.prepare("INSERT INTO conversation_summaries (conversation_id,title,preview,raw_summary) VALUES (?,?,?,?)")
    .run(desktopId, "old", preview, pack("old"));
  db.prepare("INSERT INTO conversation_summaries (conversation_id,title,preview,raw_summary) VALUES (?,?,?,?)")
    .run(manualId, "", preview, untitled);
  const hasFTS = seedSearchIndex(db, "old");
  db.close();
  await writeFile(cache, Buffer.concat([entry(desktopId, pack("old")), untouched, entry(manualId, untitled)]));
  assert.equal(writeTitle(desktop.dir, desktopId, title), true);
  assert.equal(writeTitle(desktop.dir, manualId, title, ""), true);
  const verify = new DatabaseSync(file, { readOnly: true });
  const query = verify.prepare("SELECT title,preview,raw_summary FROM conversation_summaries WHERE conversation_id = ?");
  const record = query.get(desktopId);
  assert.equal(record.title, "old");
  assert.equal(record.preview, preview);
  assert.deepEqual(Buffer.from(record.raw_summary), pack("old"));
  assert.equal(query.get(manualId).preview, preview);
  assert.deepEqual(Buffer.from(query.get(manualId).raw_summary), untitled);
  if (hasFTS) assert.equal(verify.prepare("SELECT title FROM conversations_fts").get().title, "old");
  else assert.throws(() => verify.prepare("SELECT title FROM conversations_fts").get(), /no such module: fts5/);
  verify.close();
  assert.deepEqual(await readFile(cache), Buffer.concat([entry(desktopId, pack("old")), untouched, entry(manualId, untitled)]));
});

test("explicit transcript root rejects traversal and junctions without participating in native lookup", async t => {
  const { temp, desktop } = await isolated(t);
  const external = { dir: join(temp, "explicit") };
  const path = await transcript(external, acpId, Date.now());
  const input = { conversationId: acpId, transcriptPath: path };
  assert.equal(identify(input), undefined);
  assert.equal(locateNative(acpId), undefined);
  assert.equal(identify(input, external.dir).appDataDir, external.dir);
  assert.equal(identify({ ...input, transcriptPath: dirname(path) + "/../logs/transcript.jsonl" }, external.dir), undefined);
  await transcript(desktop, acpId, Date.now());
  assert.equal(locateNative(acpId).appDataDir, desktop.dir);
  const escaped = await transcript({ dir: join(temp, "other") }, manualId, Date.now());
  const nativeDir = join(external.dir, "brain", manualId);
  await symlink(dirname(dirname(dirname(escaped))), nativeDir, process.platform === "win32" ? "junction" : "dir");
  assert.throws(() => identify({ conversationId: manualId, transcriptPath: transcriptPath(external.dir, manualId) }, external.dir), /redirected/);
  const linkedBase = join(temp, "redirected-base");
  await symlink(external.dir, linkedBase, process.platform === "win32" ? "junction" : "dir");
  assert.throws(() => safeStat(linkedBase, join(linkedBase, "missing")), /redirected/);
  const throughLink = join(linkedBase, "brain", acpId);
  assert.throws(() => safeStat(throughLink, join(throughLink, "missing")), /redirected/);
});

test("desktop observer processes only settled native desktop turns", async t => {
  const { temp, desktop } = await isolated(t);
  const now = Date.now(), at = now - 100;
  await transcript(desktop, desktopId, at);
  await transcript({ dir: join(temp, "explicit") }, acpId, at);
  const file = join(desktop.dir, "conversation_summaries.db");
  const db = summaries(file);
  db.prepare("INSERT INTO conversation_summaries VALUES (?,?,?,?,?,?,?,?,?)")
    .run(desktopId, "", "preview", null, "CASCADE_RUN_STATUS_RUNNING", 0, 7, new Date(now).toISOString(), 3);
  assert.equal(readDesktopSettlements(desktop, now - 1000).length, 0);
  db.exec("UPDATE conversation_summaries SET status = 'CASCADE_RUN_STATUS_IDLE'");
  db.close();

  const submitted = [], jobs = [];
  const rpc = async (method, params) => {
    if (method === "event.submit") {
      submitted.push(params);
      return { accepted: true };
    }
    if (method === "title.claim") return { candidate: { id: "fixture", title: "desktop title", baseTitle: "", revision: submitted.at(-1).revision } };
    return { accepted: true };
  };
  const observer = createObserver(rpc, { started: now - 1000, process: async (_input, identified, state, _rpc, options) => {
    assert.equal(await options.canWrite(), true);
    jobs.push(state);
    await rpc("event.submit", state);
    assert.equal(writeTitle(identified.appDataDir, identified.sessionId, "desktop title"), true);
    return true;
  } });
  t.after(observer.stop);
  await observer.scan();
  await new Promise(resolve => setImmediate(resolve));
  await observer.scan();
  assert.equal(jobs.length, 1);
  assert.deepEqual(submitted.map(event => [event.sessionId, event.orcaSessionId, event.nativeHandle]), [[desktopId, undefined, undefined]]);
  assert.equal(readTitle(desktop.dir, desktopId), "desktop title");
});
