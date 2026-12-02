import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { acquireLease, hasLease, leaseTTL, releaseLease } from "../antigravity/leases.mjs";

test("hook lease is non-sensitive, bounded, and removable", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const now = 1000;
  assert.equal(acquireLease(root, "session", "revision", now), true);
  assert.equal(hasLease(root, "session", now + leaseTTL - 1), true);
  assert.equal(hasLease(root, "session", now + leaseTTL), false);
  const file = join(root, ".atm-hook-leases", "session.json");
  const content = await readFile(file, "utf8");
  assert.doesNotMatch(content, /token|address|csrf|secret/i);
  releaseLease(root, "session");
  assert.equal(hasLease(root, "session", now), false);
});

 test("lease rejects unsafe identifiers", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  assert.equal(acquireLease(root, "../escape", "revision"), false);
  assert.equal(hasLease(root, "../escape"), false);
});
