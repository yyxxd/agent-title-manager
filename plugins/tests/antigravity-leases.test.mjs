import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { acquireLease, hasLease, leaseTTL, releaseLease } from "../antigravity/leases.mjs";

test("hook lease is non-sensitive, bounded, and removable", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const now = 1000;
  const handle = acquireLease(root, "session", "revision", now);
  assert.equal(Boolean(handle?.nonce), true);
  assert.equal(hasLease(root, "session", now + leaseTTL - 1), true);
  assert.equal(hasLease(root, "session", now + leaseTTL), false);
  const file = join(root, ".atm-hook-leases", "session.json");
  const content = await readFile(file, "utf8");
  assert.doesNotMatch(content, /token|address|csrf|secret/i);
  releaseLease(root, "session", handle);
  assert.equal(hasLease(root, "session", now), false);
});

test("only one concurrent acquisition succeeds and nonce protects release", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const [first, second] = await Promise.all([
    Promise.resolve().then(() => acquireLease(root, "session", "revision")),
    Promise.resolve().then(() => acquireLease(root, "session", "revision")),
  ]);
  const holder = first || second;
  assert.equal(Boolean(holder), true);
  assert.equal(releaseLease(root, "session", { nonce: "wrong" }), false);
  assert.equal(hasLease(root, "session"), true);
  assert.equal(releaseLease(root, "session", holder), true);
});

test("expired lease can be taken over", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const first = acquireLease(root, "session", "revision", 1000);
  assert.equal(Boolean(first), true);
  const next = acquireLease(root, "session", "revision-2", 1000 + leaseTTL + 1);
  assert.equal(Boolean(next), true);
  assert.equal(releaseLease(root, "session", first), false);
  assert.equal(releaseLease(root, "session", next), true);
});

test("lease rejects directory and target symlinks", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const external = await mkdtemp(join(tmpdir(), "atm-lease-outside-"));
  t.after(() => rm(external, { recursive: true, force: true }));
  const dir = join(root, ".atm-hook-leases");
  await symlink(external, dir, process.platform === "win32" ? "junction" : "dir");
  assert.equal(acquireLease(root, "session", "revision"), undefined);
  assert.equal(hasLease(root, "session"), false);
  await rm(dir, { recursive: true, force: true });

  await mkdir(dir);
  const target = join(external, "outside.json");
  await writeFile(target, JSON.stringify({ pid: process.pid, revision: "revision", expiresAt: Date.now() + leaseTTL, nonce: "outside" }));
  await symlink(target, join(dir, "session.json"), process.platform === "win32" ? "file" : undefined);
  assert.equal(hasLease(root, "session"), false);
  assert.equal(releaseLease(root, "session", { nonce: "outside" }), false);
  assert.equal(acquireLease(root, "session", "revision"), undefined);
  assert.equal((await readFile(target, "utf8")), JSON.stringify({ pid: process.pid, revision: "revision", expiresAt: JSON.parse(await readFile(target, "utf8")).expiresAt, nonce: "outside" }));
});

test("lease rejects unsafe identifiers", async t => {
  const root = await mkdtemp(join(tmpdir(), "atm-lease-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  assert.equal(acquireLease(root, "../escape", "revision"), undefined);
  assert.equal(hasLease(root, "../escape"), false);
});
