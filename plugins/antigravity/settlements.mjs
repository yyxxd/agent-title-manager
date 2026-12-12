import { renameSync, unlinkSync, writeFileSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { join } from "node:path";
import { diagnostic } from "./diagnostics.mjs";
import { safeStat } from "./paths.mjs";
import { readStored } from "./summaries.mjs";

export function settlementStart(profile, partition, now = Date.now()) {
  if (!profile || !/^[a-z-]+-[0-9a-f]{64}$/.test(partition) || !safeStat(profile, profile)?.isDirectory()) {
    throw new Error("Invalid settlement checkpoint directory");
  }
  const file = join(profile, `settlement-v1-${partition}.start`);
  const stored = readStored(profile, file, 32);
  if (stored) {
    const value = Number(stored.toString("utf8"));
    if (!Number.isSafeInteger(value) || value <= 0) throw new Error("Invalid settlement checkpoint");
    return value;
  }
  try { writeFileSync(file, String(now), { flag: "wx", flush: true }); }
  catch (error) {
    if (error.code !== "EEXIST") throw error;
    return settlementStart(profile, partition, now);
  }
  return now;
}

export function settlementCursor(profile, partition) {
  const started = settlementStart(profile, partition);
  const file = join(profile, `settlement-v1-${partition}.page`);
  let after = readStored(profile, file, 128)?.toString("utf8") ?? "";
  if (!/^[a-z0-9-]{0,128}$/i.test(after)) throw new Error("Invalid settlement page checkpoint");
  return { started, after, advance(next) {
    if (next === after) return;
    if (!/^[a-z0-9-]{0,128}$/i.test(next)) throw new Error("Invalid settlement page position");
    if (!safeStat(profile, profile)?.isDirectory()) throw new Error("Missing settlement checkpoint directory");
    const temp = file + "." + randomUUID() + ".tmp";
    writeFileSync(temp, next, { flag: "wx", flush: true });
    try { renameSync(temp, file); }
    finally {
      try { unlinkSync(temp); }
      catch (error) { if (error.code !== "ENOENT") throw error; }
    }
    after = next;
  } };
}

export function observeSettlements({ started, after = "", advance, read, current, match, change, process, pageSize = 4 }) {
  const jobs = new Map(), seen = new Map();
  let stopped = false, scanning;
  async function page() {
    if (jobs.size >= 4) return;
    try {
      const { rows, next } = await read(started, after, Math.min(pageSize, 4 - jobs.size));
      after = next;
      try { advance?.(next); }
      catch (error) { diagnostic("observer.checkpoint.failed", error); }
      for (const row of rows) {
        if (stopped) return;
        try {
          const key = row.key ?? row.native;
          if (jobs.has(key)) continue;
          const version = change(row);
          const ready = match(row, started);
          if (!ready) continue;
          const { identified, state } = ready;
          const proof = JSON.stringify([version, state.revision]);
          if (seen.get(key) === proof) continue;
          const controller = new AbortController();
          jobs.set(key, controller);
          const canWrite = async () => {
            if (stopped || controller.signal.aborted) return false;
            const latest = await current(row, started);
            return Boolean(!stopped && !controller.signal.aborted && latest && change(latest) === version);
          };
          void Promise.resolve().then(() => !controller.signal.aborted &&
            process(row, identified, state, { signal: controller.signal, canWrite }))
            .then(handled => {
              if (!handled || controller.signal.aborted) return;
              seen.delete(key);
              seen.set(key, proof);
              if (seen.size > 256) seen.delete(seen.keys().next().value);
            })
            .catch(error => { if (!controller.signal.aborted) diagnostic("observer.turn.failed", error); })
            .finally(() => jobs.delete(key));
        } catch (error) { diagnostic("observer.session.invalid", error); }
      }
    } catch (error) { diagnostic("observer.scan.failed", error); }
  }
  return { scan: () => {
    if (stopped) return;
    scanning ??= page().finally(() => { scanning = undefined; });
    return scanning;
  }, stop: () => {
    stopped = true;
    for (const controller of jobs.values()) controller.abort();
  } };
}
