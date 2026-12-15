import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { lstat, mkdir, readFile, realpath } from "node:fs/promises";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, relative, sep } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { pathToFileURL } from "node:url";
import { register } from "../../plugins/pi/index.js";

const [modulePath, expectedHash] = process.argv.slice(2);
const root = process.env.ATM_TEST_ISOLATION_ROOT;
assert.ok(root && isAbsolute(root) && modulePath && isAbsolute(modulePath));
assert.equal(process.env.PI_OFFLINE, "1");
assert.equal(homedir(), process.env.USERPROFILE);
for (const name of ["HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "PI_CODING_AGENT_DIR"]) {
  const path = process.env[name];
  const rel = path && relative(root, path);
  assert.ok(rel && !isAbsolute(rel) && rel !== ".." && !rel.startsWith(".." + sep), name);
  assert.equal(await realpath(path), path);
}
for (const key of Object.keys(process.env)) {
  assert.ok(!/API_KEY|AUTH_TOKEN|AGENT_SESSION_ID|NODE_OPTIONS/i.test(key), key);
}
assert.equal(createHash("sha256").update(await readFile(modulePath)).digest("hex"), expectedHash.toLowerCase());
assert.ok((await lstat(modulePath)).isFile());

const { SessionManager, CURRENT_SESSION_VERSION } = await import(pathToFileURL(modulePath).href);
assert.equal(CURRENT_SESSION_VERSION, 3);
const cwd = join(root, "pi-project");
const sessionDir = join(process.env.PI_CODING_AGENT_DIR, "sessions", "acceptance");
await mkdir(cwd);
await mkdir(sessionDir, { recursive: true });
const session = SessionManager.create(cwd, sessionDir);
const timestamp = Date.now();
session.appendMessage({ role: "user", content: [{ type: "text", text: "Inspect fixture path." }], timestamp });
session.appendMessage({
  role: "assistant", content: [{ type: "text", text: "The fixture path is valid." }], timestamp,
  api: "fixture", provider: "fixture", model: "fixture", stopReason: "stop",
});
const file = session.getSessionFile();
assert.equal(dirname(file), sessionDir);
const sessionId = session.getSessionId();
const title = "Pi offline fixture title";
const methods = new Map();
let writes = 0;
let claims = 0;
let authorizations = 0;
let receipts = 0;
let observed = 0;
let resolveReceipt;
const receipt = new Promise(resolve => { resolveReceipt = resolve; });
const pi = {
  on(name, handler) { methods.set(name, handler); },
  getSessionName() { return session.getSessionName(); },
  setSessionName(name) { writes++; session.appendSessionInfo(name); },
};
const ctx = { cwd, sessionManager: session, isIdle: () => true, ui: { notify() {} } };
register(pi, async (method, params) => {
  assert.equal(params.sessionId, sessionId);
  if (method === "session.observe") { observed++; return { accepted: true }; }
  if (method === "event.submit") return { accepted: true };
  if (method === "title.claim") {
    if (params.writeToken) {
      assert.equal(params.writeToken, "pi-test-permit");
      assert.equal(params.nativeWriteProtocol, 1);
      authorizations++;
      return { status: "authorized" };
    }
    claims++;
    if (receipts) return { status: "none" };
    return { candidate: { id: "fixture", title, baseTitle: "", revision: params.revision, writeToken: "pi-test-permit" } };
  }
  assert.equal(method, "title.ack");
  assert.equal(params.observedTitle, title);
  assert.equal(params.writeToken, "pi-test-permit");
  receipts++;
  resolveReceipt();
  return { accepted: true };
}, undefined, true);
try {
  methods.get("session_start")({}, ctx);
  await Promise.race([receipt, delay(4000, undefined, { ref: false }).then(() => { throw new Error("Pi receipt timed out"); })]);
  assert.equal(SessionManager.open(file).getSessionName(), title);
  methods.get("session_start")({}, ctx);
  assert.equal(claims, 1); // The reopen path first awaits native synchronization.
  for (let attempts = 0; claims < 2 && attempts < 20; attempts++) await delay(25);
  assert.equal(claims, 2);
  assert.equal(writes, 1);
  assert.equal(authorizations, 1);
  assert.equal(receipts, 1);
  assert.equal(observed, 2);
  assert.equal(SessionManager.open(file).getSessionName(), title);
} finally {
  methods.get("session_shutdown")();
}
console.log("Pi SessionManager v3 + ATM extension: two claims, one authorized disk write, one receipt and independent reopen verified");
