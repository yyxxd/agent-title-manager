import { mkdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { safeID, safeStat } from "./paths.mjs";

const TTL = 70_000;
const leaseDir = root => join(root, ".atm-hook-leases");
const leaseFile = (root, id) => join(leaseDir(root), id + ".json");

export function acquireLease(root, id, revision, now = Date.now()) {
  if (!safeID(id) || !safeID(revision) || !safeStat(root, root)?.isDirectory()) return false;
  const file = leaseFile(root, id);
  const payload = JSON.stringify({ pid: process.pid, revision, expiresAt: now + TTL, nonce: randomUUID() });
  mkdirSync(leaseDir(root), { recursive: true, mode: 0o700 });
  writeFileSync(file, payload, { encoding: "utf8", mode: 0o600 });
  return true;
}

export function hasLease(root, id, now = Date.now()) {
  if (!safeID(id) || !safeStat(root, root)?.isDirectory()) return false;
  try {
    const lease = JSON.parse(readFileSync(leaseFile(root, id), "utf8"));
    return Number.isSafeInteger(lease.expiresAt) && lease.expiresAt > now && safeID(lease.revision);
  } catch {
    return false;
  }
}

export function releaseLease(root, id) {
  if (!safeID(id)) return;
  try { unlinkSync(leaseFile(root, id)); } catch (error) {
    if (error?.code !== "ENOENT") throw error;
  }
}

export const leaseTTL = TTL;
