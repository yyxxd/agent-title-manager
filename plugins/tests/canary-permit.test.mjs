import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { authorizeWrite, authorizedWriteCurrent, bridge } from "../shared/client.mjs";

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
