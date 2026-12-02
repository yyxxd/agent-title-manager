import { createAbortError } from '../rpc';

export type CachePeek<T> = { data?: T; fresh: boolean; updatedAt: number };
export type FetchOptions = { signal?: AbortSignal; staleTimeMs?: number; force?: boolean };
export type PageCacheOptions = { defaultStaleTimeMs?: number; maxEntries?: number; now?: () => number };

type CacheEntry = { data?: unknown; updatedAt: number; stale: boolean; version: number; invalidations: number };
type InflightEntry = { version: number; controller: AbortController; consumers: Set<symbol>; promise: Promise<unknown> };

export function createPageCache(options: PageCacheOptions = {}) {
  const defaultStaleTimeMs = options.defaultStaleTimeMs ?? 15_000;
  const maxEntries = options.maxEntries ?? 100;
  const now = options.now ?? (() => Date.now());

  const entries = new Map<string, CacheEntry>();
  const inflight = new Map<string, InflightEntry>();
  const listeners = new Map<string, Set<() => void>>();

  function emit(key: string) {
    const subs = listeners.get(key);
    if (!subs) return;
    for (const listener of [...subs]) listener();
  }

  function touchEntry(key: string, entry: CacheEntry) {
    entries.delete(key);
    entries.set(key, entry);
    if (entries.size <= maxEntries) return;
    for (const candidate of entries.keys()) {
      if (candidate === key || inflight.has(candidate) || (listeners.get(candidate)?.size ?? 0) > 0) continue;
      entries.delete(candidate);
      if (entries.size <= maxEntries) break;
    }
  }

  function getOrCreate(key: string): CacheEntry {
    const existing = entries.get(key);
    if (existing) return existing;
    const created: CacheEntry = { updatedAt: 0, stale: true, version: 0, invalidations: 0 };
    touchEntry(key, created);
    return created;
  }

  function isFresh(key: string, staleTimeMs = defaultStaleTimeMs): boolean {
    const entry = entries.get(key);
    return Boolean(entry && entry.data !== undefined && !entry.stale && now() - entry.updatedAt < staleTimeMs);
  }

  function peek<T>(key: string, staleTimeMs = defaultStaleTimeMs): CachePeek<T> {
    const entry = entries.get(key);
    if (!entry || entry.data === undefined) return { data: undefined, fresh: false, updatedAt: 0 };
    return {
      data: entry.data as T,
      fresh: !entry.stale && now() - entry.updatedAt < staleTimeMs,
      updatedAt: entry.updatedAt,
    };
  }

  function dropInflight(key: string) {
    const task = inflight.get(key);
    if (!task) return;
    inflight.delete(key);
    task.controller.abort();
  }

  function set<T>(key: string, data: T): void {
    const prev = entries.get(key);
    touchEntry(key, {
      data,
      updatedAt: now(),
      stale: false,
      version: (prev?.version ?? 0) + 1,
      invalidations: prev?.invalidations ?? 0,
    });
    dropInflight(key);
    emit(key);
  }

  function update<T>(key: string, updater: (current: T) => T): boolean {
    const prev = entries.get(key);
    if (!prev || prev.data === undefined) return false;
    const nextData = updater(prev.data as T);
    if (Object.is(nextData, prev.data)) return false;
    touchEntry(key, { ...prev, data: nextData, version: prev.version + 1 });
    emit(key);
    return true;
  }

  function invalidateEntry(key: string) {
    const prev = entries.get(key);
    if (prev) {
      prev.stale = true;
      prev.version += 1;
      prev.invalidations += 1;
    }
    dropInflight(key);
    if (prev) emit(key);
  }

  function invalidatePrefix(prefix: string): void {
    for (const key of [...entries.keys()]) {
      if (key.startsWith(prefix)) invalidateEntry(key);
    }
    for (const key of [...inflight.keys()]) {
      if (key.startsWith(prefix)) dropInflight(key);
    }
  }

  function clear(): void {
    for (const task of inflight.values()) task.controller.abort();
    inflight.clear();
    entries.clear();
    for (const key of [...listeners.keys()]) emit(key);
  }

  function subscribe(key: string, listener: () => void): () => void {
    let subs = listeners.get(key);
    if (!subs) {
      subs = new Set();
      listeners.set(key, subs);
    }
    subs.add(listener);
    return () => {
      const current = listeners.get(key);
      if (!current) return;
      current.delete(listener);
      if (current.size === 0) listeners.delete(key);
    };
  }

  function fetch<T>(
    key: string,
    fetcher: (signal: AbortSignal) => Promise<T>,
    opts: FetchOptions = {},
  ): Promise<T> {
    const { signal, staleTimeMs = defaultStaleTimeMs, force = false } = opts;
    if (signal?.aborted) return Promise.reject(createAbortError(signal.reason));
    if (!force && isFresh(key, staleTimeMs)) return Promise.resolve(entries.get(key)!.data as T);

    const entry = getOrCreate(key);
    let task = !force ? inflight.get(key) : undefined;
    if (task && task.version !== entry.version) {
      dropInflight(key);
      task = undefined;
    }

    if (!task) {
      if (force) {
        dropInflight(key);
        entry.version += 1;
      }
      const reqVersion = entry.version;
      const controller = new AbortController();
      const consumers = new Set<symbol>();
      const startFetch = () => {
        try {
          return Promise.resolve(fetcher(controller.signal));
        } catch (err) {
          return Promise.reject(err instanceof Error ? err : new Error(String(err)));
        }
      };
      const sharedPromise = startFetch()
        .then((value) => {
          const latest = entries.get(key);
          if (latest && latest.version === reqVersion && !controller.signal.aborted) {
            touchEntry(key, {
              data: value,
              updatedAt: now(),
              stale: false,
              version: reqVersion,
              invalidations: latest.invalidations,
            });
            emit(key);
          }
          return value;
        })
        .finally(() => {
          if (inflight.get(key)?.promise === sharedPromise) inflight.delete(key);
        });
      // 防止全部消费者取消后共享 Promise 产生 unhandled rejection。
      sharedPromise.catch(() => undefined);
      task = { version: reqVersion, controller, consumers, promise: sharedPromise };
      inflight.set(key, task);
    }

    const consumerId = Symbol('consumer');
    const activeTask = task;
    activeTask.consumers.add(consumerId);

    const releaseConsumer = () => {
      activeTask.consumers.delete(consumerId);
      if (activeTask.consumers.size === 0) {
        if (inflight.get(key) === activeTask) inflight.delete(key);
        activeTask.controller.abort();
      }
    };

    if (!signal) {
      return activeTask.promise.finally(() => {
        activeTask.consumers.delete(consumerId);
      }) as Promise<T>;
    }

    return new Promise<T>((resolve, reject) => {
      const cleanup = () => signal.removeEventListener('abort', onAbort);
      const onAbort = () => {
        cleanup();
        releaseConsumer();
        reject(createAbortError(signal.reason));
      };
      signal.addEventListener('abort', onAbort, { once: true });
      activeTask.promise.then(
        (value) => {
          activeTask.consumers.delete(consumerId);
          if (signal.aborted) return;
          cleanup();
          resolve(value as T);
        },
        (error: unknown) => {
          activeTask.consumers.delete(consumerId);
          if (signal.aborted) return;
          cleanup();
          reject(error instanceof Error ? error : new Error(String(error)));
        },
      );
    });
  }

  return {
    isFresh,
    peek,
    getData: <T>(key: string) => entries.get(key)?.data as T | undefined,
    getInvalidationCount: (key: string) => entries.get(key)?.invalidations ?? 0,
    set,
    update,
    invalidate: invalidateEntry,
    invalidatePrefix,
    clear,
    subscribe,
    fetch,
    hasInflight: (key: string) => inflight.has(key),
    size: () => entries.size,
  };
}

export const pageCache = createPageCache();
