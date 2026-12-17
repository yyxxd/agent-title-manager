import { join } from "node:path";
import { pathToFileURL } from "node:url";

const [dir, home, sessionId, revision, orcaId, expectedScope, token] = process.argv.slice(1);
const load = file => import(pathToFileURL(join(dir, file)).href);
const { findCodex, withAppServer } = await load("app-server.mjs");
const { bridge, readRuntime, sourceScope } = await load("client.mjs");
const { handleCodex } = await load("index.mjs");
const runtime = readRuntime(pathToFileURL(join(dir, "index.mjs")));
const callBridge = bridge(runtime);
const rpc = (method, params, signal) => callBridge(method, method === "event.submit" ?
  { ...params, recoveryToken: token } : params, signal);
let done = false;
if (sourceScope(home) === expectedScope) {
  process.env.CODEX_HOME = home;
  process.env.ORCA_AGENT_SESSION_ID = orcaId;
  const eligibility = await rpc("event.eligibility", { agent: "codex", sessionId, revision, sourceScope: expectedScope });
  done = eligibility?.locked === true;
  if (!eligibility?.scopeUnverified && !done && Number.isSafeInteger(eligibility?.epoch)) {
    const binary = findCodex(runtime.codexPath);
    done = (await handleCodex("stop", { session_id: sessionId, turn_id: revision }, rpc,
      work => withAppServer(binary, work), { timeout: 1800, protectionEpoch: eligibility.epoch })) === true;
  }
}
process.stdout.write(JSON.stringify(done));
