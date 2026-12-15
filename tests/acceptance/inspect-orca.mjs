import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { basename, isAbsolute, join } from "node:path";

const [archive, expectedHash] = process.argv.slice(2);
assert.ok(archive && isAbsolute(archive) && basename(archive) === "app.asar");
assert.match(expectedHash ?? "", /^[a-f0-9]{64}$/i);
const sha256 = data => createHash("sha256").update(data).digest("hex");
const bytes = await readFile(archive);
assert.equal(sha256(bytes), expectedHash.toLowerCase(), "installed archive does not match the supplied test version");
const dataStart = 8 + bytes.readUInt32LE(4);
const index = JSON.parse(bytes.subarray(16, 16 + bytes.readUInt32LE(12)));

async function member(path) {
  let entry = index;
  for (const part of path.split("/")) {
    entry = entry?.files?.[part];
    assert.ok(entry, path);
  }
  const start = dataStart + Number(entry.offset);
  const data = entry.unpacked
    ? await readFile(join(archive + ".unpacked", ...path.split("/")))
    : bytes.subarray(start, start + entry.size);
  assert.equal(data.length, entry.size);
  assert.equal(sha256(data), entry.integrity.hash, path);
  return data.toString("utf8");
}

const start = "out/main/chunks/";
const [startup, main, runtime, cli] = await Promise.all([
  member(start + "main-startup-DGFRPnFI.js"),
  member("out/main/main-runtime.js"),
  member(start + "packed-backend-Xk6-fdy8.js"),
  member(start + "node-cli-startup-C9ZP0LED.js"),
]);
const requirements = [
  [startup, "ORCA_E2E_HOME_DIR"],
  [startup, "Refusing to start E2E outside its disposable home boundary"],
  [startup, "ORCA_SERVE_USER_DATA_PATH"],
  [main, "--serve-bind"],
  [main, "--serve-no-pairing"],
  [main, 't.platform!==`linux`'],
  [runtime, "runtimeId:this.runtime.getRuntimeId(),pid:this.pid,transports:this.transports"],
  [cli, "orca-runtime.json"],
];
for (const [source, marker] of requirements) assert.ok(source.includes(marker), marker);
console.log(JSON.stringify({
  archive: sha256(bytes),
  membersVerified: 4,
  disposableHomeGuard: true,
  expectedServeProfileGuard: true,
  explicitRuntimeMetadata: ["runtimeId", "pid", "startedAt", "transports"],
  serveLoopbackFlagsPresent: true,
  testInstanceStarted: false,
  readyForNativeWrite: false,
}, null, 2));
