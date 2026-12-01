import { closeSync, fstatSync, openSync, readSync } from "node:fs";
import { basename, join } from "node:path";
import { safeStat, sameFileIdentity } from "./paths.mjs";

export function readStored(root, file, limit) {
  const info = safeStat(root, file);
  if (!info) return undefined;
  if (!info.isFile() || info.nlink !== 1) throw new Error("Invalid Antigravity file");
  const fd = openSync(file, "r");
  try {
    const stat = fstatSync(fd);
    if (!stat.isFile() || stat.nlink !== 1 || stat.size > limit || !sameFileIdentity(info, stat)) {
      throw new Error("Antigravity file changed or exceeded its size limit");
    }
    const buffer = Buffer.alloc(stat.size + 1);
    let read = 0;
    while (read < buffer.length) {
      const count = readSync(fd, buffer, read, buffer.length - read, read);
      if (!count) break;
      read += count;
    }
    if (read !== stat.size) throw new Error("Antigravity file changed while reading");
    return buffer.subarray(0, read);
  } finally { closeSync(fd); }
}

export function openDatabase(root, name) {
  const file = join(root, name);
  const info = safeStat(root, file);
  if (!info) return undefined;
  if (!info.isFile() || info.nlink !== 1) throw new Error("Invalid Antigravity database");
  for (const suffix of ["-wal", "-shm", "-journal"]) {
    const sidecar = safeStat(root, file + suffix);
    if (sidecar && (!sidecar.isFile() || sidecar.nlink !== 1)) throw new Error("Invalid database sidecar");
  }
  const Database = process.getBuiltinModule?.("node:sqlite")?.DatabaseSync;
  if (!Database) throw new Error("Antigravity requires Node SQLite support");
  return new Database(file, { readOnly: true, timeout: 200 });
}
