import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { authorizeWrite, authorizedWriteCurrent, bridge, fingerprint } from "../shared/client.mjs";
import { register } from "../pi/index.js";

test("canary native authorization is revoked before the deferred physical write", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-canary-permit-"));
  const config = join(root, "config.json");
  const previousConfig = process.env.ATM_CANARY_CONFIG;
  const previousPipe = process.env.ATM_CANARY_PIPE;
  process.env.ATM_CANARY_CONFIG = config;
  process.env.ATM_CANARY_PIPE = "fixture";
  assert.throws(() => bridge({ bridgePath: join(root, "atm-bridge.exe") }), /canary bridge/);
  t.after(async () => {
    if (previousConfig === undefined) delete process.env.ATM_CANARY_CONFIG;
    else process.env.ATM_CANARY_CONFIG = previousConfig;
    if (previousPipe === undefined) delete process.env.ATM_CANARY_PIPE;
    else process.env.ATM_CANARY_PIPE = previousPipe;
    await rm(root, { recursive: true, force: true });
  });
  const payload = "{}";
  await writeFile(config, payload);
  const sha256 = createHash("sha256").update(payload).digest("hex");
  const state = { agent: "pi", sessionId: "fixture", revision: "test", currentTitle: "", sourceScope: "scope" };
  const candidate = { id: "fixture-claim", writeToken: "fixture-permit" };
  const allow = (permit) => async (_method, params) => {
    assert.equal(params.nativeWriteProtocol, 2);
    return { status: "authorized", canary: permit };
  };
  assert.equal(await authorizeWrite(allow(undefined), state, candidate), false);
  assert.equal(await authorizeWrite(allow({ sha256, expiresAt: Date.now() - 1 }), state, candidate), false);
  assert.equal(await authorizeWrite(allow({ sha256, expiresAt: Date.now() + 2000 }), state, candidate), true);
  await writeFile(config, "{ revoked: true }");
  assert.equal(authorizedWriteCurrent(candidate), false);
});

test("canary Pi offers a settled reopened round once and never refreshes its submission", async t => {
  const key = "ATM_CANARY_AUTOMATION";
  const old = process.env[key];
  process.env[key] = "1";
  process.env.ATM_CANARY_PIPE = "fixture";
  t.after(() => {
    if (old === undefined) delete process.env[key];
    else process.env[key] = old;
    delete process.env.ATM_CANARY_PIPE;
  });
  const hooks = new Map();
  const pi = { on: (name, fn) => hooks.set(name, fn), getSessionName: () => "" };
  const ctx = { cwd: tmpdir(), isIdle: () => true, ui: { notify: () => {} },
    sessionManager: {
      getSessionId: () => "fixture", getSessionFile: () => join(tmpdir(), "fixture.jsonl"), getLeafId: () => "setting",
      getBranch: () => [{ id: "leaf", type: "message", message: { role: "user", content: "Review fixture" } },
        { id: "setting", type: "thinking_level_change" }],
    },
  };
  let offers = 0;
  const claim = [];
  register(pi, async (method, params) => {
    if (method === "event.submit") {
      offers++;
      assert.equal(params.revision, fingerprint("leaf", [{ role: "user", text: "Review fixture" }]));
      return { accepted: true };
    }
    if (method === "event.eligibility") return { epoch: 0, observationVersion: "" };
    if (method === "title.claim") { claim.shift()(); return { status: "applied" }; }
  });
  for (let replay = 0; replay < 2; replay++) {
    const done = new Promise(resolve => claim.push(resolve));
    hooks.get("session_start")({}, ctx);
    await done;
  }
  assert.equal(offers, 1);
});
