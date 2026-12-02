import { closeSync, mkdirSync, openSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { randomUUID } from "node:crypto";
import { safeID, safeStat } from "./paths.mjs";

const TTL = 70_000;
const leaseDir = root => join(root, ".atm-hook-leases");
const leaseFile = (root, id) => join(leaseDir(root), id + ".json");

function validRoot(root) {
  try { return safeStat(root, root)?.isDirectory() === true; }
  catch { return false; }
}

function validPath(root, file, directory = false) {
  try {
    const info = safeStat(root, file);
    return info && (directory ? info.isDirectory() : info.isFile()) ? info : undefined;
  } catch {
    return undefined;
  }
}

function readLease(root, id) {
  if (!validRoot(root) || !validPath(root, leaseDir(root), true)) return;
  const file = leaseFile(root, id);
  if (!validPath(root, file)) return;
  try {
    const lease = JSON.parse(readFileSync(file, "utf8"));
    if (!safeID(lease.revision) || typeof lease.nonce !== "string" ||
        !Number.isSafeInteger(lease.expiresAt) || !Number.isSafeInteger(lease.pid)) return;
    return lease;
  } catch {
    return;
  }
}

function processAlive(pid) {
  try { process.kill(pid, 0); return true; }
  catch { return false; }
}

function removeLease(root, id) {
  const file = leaseFile(root, id);
  if (!validPath(root, file)) return false;
  unlinkSync(file);
  return true;
}

export function acquireLease(root, id, revision, now = Date.now()) {
  if (!safeID(id) || !safeID(revision) || !validRoot(root)) return;
  const directory = leaseDir(root);
  try { mkdirSync(directory, { recursive: true, mode: 0o700 }); }
  catch { return; }
  if (!validPath(root, directory, true)) return;
  const file = leaseFile(root, id);
  for (let attempt = 0; attempt < 2; attempt++) {
    const existing = readLease(root, id);
    if (existing && existing.expiresAt > now && processAlive(existing.pid)) return;
    if (existing || validPath(root, file)) {
      try { removeLease(root, id); } catch { return; }
    }
    const lease = { pid: process.pid, revision, expiresAt: now + TTL, nonce: randomUUID() };
    let fd;
    try {
      fd = openSync(file, "wx", 0o600);
      writeFileSync(fd, JSON.stringify(lease), "utf8");
      closeSync(fd);
      if (!validPath(root, file)) return;
      return { nonce: lease.nonce };
    } catch (error) {
      if (fd !== undefined) closeSync(fd);
      if (error?.code !== "EEXIST") return;
    }
  }
}

export function hasLease(root, id, now = Date.now()) {
  const lease = readLease(root, id);
  return Boolean(lease && lease.expiresAt > now && processAlive(lease.pid));
}

export function releaseLease(root, id, handle) {
  if (!safeID(id) || typeof handle?.nonce !== "string") return false;
  const lease = readLease(root, id);
  if (!lease || lease.nonce !== handle.nonce) return false;
  return removeLease(root, id);
}

export const leaseTTL = TTL;
