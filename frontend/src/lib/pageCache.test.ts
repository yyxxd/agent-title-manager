import { describe, expect, it, vi } from 'vitest';
import { createAbortError, isAbortError } from '../rpc';
import { createPageCache } from './pageCache';

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

describe('createPageCache', () => {
  it('returns cached data within staleTimeMs and refetches after expiration', async () => {
    let clock = 1_000;
    const cache = createPageCache({ defaultStaleTimeMs: 10_000, now: () => clock });
    const fetcher = vi.fn()
      .mockResolvedValueOnce({ version: 1 })
      .mockResolvedValueOnce({ version: 2 });

    await expect(cache.fetch('settings.get', fetcher)).resolves.toEqual({ version: 1 });
    expect(fetcher).toHaveBeenCalledTimes(1);

    clock += 5_000;
    await expect(cache.fetch('settings.get', fetcher)).resolves.toEqual({ version: 1 });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(cache.peek('settings.get')).toEqual({ data: { version: 1 }, fresh: true, updatedAt: 1_000 });

    clock += 6_000;
    expect(cache.peek('settings.get')).toEqual({ data: { version: 1 }, fresh: false, updatedAt: 1_000 });
    await expect(cache.fetch('settings.get', fetcher)).resolves.toEqual({ version: 2 });
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it('deduplicates concurrent inflight fetches for the same key', async () => {
    const cache = createPageCache();
    const pending = deferred<string>();
    const fetcher = vi.fn(() => pending.promise);

    const req1 = cache.fetch('plugins.list', fetcher);
    const req2 = cache.fetch('plugins.list', fetcher);
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(cache.hasInflight('plugins.list')).toBe(true);

    pending.resolve('ready');
    await expect(Promise.all([req1, req2])).resolves.toEqual(['ready', 'ready']);
    expect(cache.hasInflight('plugins.list')).toBe(false);
  });

  it('aborts shared fetch only when all consumers abort', async () => {
    const cache = createPageCache();
    let sharedSignal: AbortSignal | undefined;
    const pending = deferred<string>();
    const fetcher = vi.fn((signal: AbortSignal) => {
      sharedSignal = signal;
      return pending.promise;
    });

    const c1 = new AbortController();
    const c2 = new AbortController();
    const p1 = cache.fetch('plugins.list', fetcher, { signal: c1.signal });
    const p2 = cache.fetch('plugins.list', fetcher, { signal: c2.signal });

    c1.abort();
    await expect(p1).rejects.toSatisfy(isAbortError);
    expect(sharedSignal?.aborted).toBe(false);
    expect(cache.hasInflight('plugins.list')).toBe(true);

    pending.resolve('shared-ok');
    await expect(p2).resolves.toBe('shared-ok');
    expect(cache.getData('plugins.list')).toBe('shared-ok');

    // 唯一消费者取消时应立即中止底层请求。
    let soloSignal: AbortSignal | undefined;
    const soloPending = deferred<string>();
    const soloController = new AbortController();
    const solo = cache.fetch(
      'stats.daily:2026-12-02',
      (signal) => {
        soloSignal = signal;
        return soloPending.promise;
      },
      { signal: soloController.signal },
    );
    soloController.abort();
    await expect(solo).rejects.toSatisfy(isAbortError);
    expect(soloSignal?.aborted).toBe(true);
    expect(cache.hasInflight('stats.daily:2026-12-02')).toBe(false);
    soloPending.reject(createAbortError());
  });

  it('prevents stale inflight responses from overwriting newer set or invalidated cache', async () => {
    const cache = createPageCache();
    const slow = deferred<{ model: string }>();
    const listener = vi.fn();
    const unsubscribe = cache.subscribe('settings.get', listener);

    const slowFetch = cache.fetch('settings.get', () => slow.promise);
    cache.set('settings.get', { model: 'new-model' });
    expect(listener).toHaveBeenCalledTimes(1);

    slow.resolve({ model: 'old-model' });
    await slowFetch;
    expect(cache.getData('settings.get')).toEqual({ model: 'new-model' });

    // invalidatePrefix 后保留旧值用于瞬时渲染，但标记为非新鲜并递增失效计数。
    cache.set('records.list:a', [1]);
    cache.set('records.list:b', [2]);
    cache.set('desktop.get', { startup: true });
    const listListener = vi.fn();
    const stopList = cache.subscribe('records.list:a', listListener);

    cache.invalidatePrefix('records.list:');
    expect(cache.peek('records.list:a').data).toEqual([1]);
    expect(cache.peek('records.list:a').fresh).toBe(false);
    expect(cache.getInvalidationCount('records.list:a')).toBe(1);
    expect(listListener).toHaveBeenCalledTimes(1);
    expect(cache.isFresh('desktop.get')).toBe(true);

    unsubscribe();
    stopList();
  });

  it('updates cached entries in place and evicts oldest idle entries beyond maxEntries', () => {
    const cache = createPageCache({ maxEntries: 2 });
    const listener = vi.fn();
    const stop = cache.subscribe('records.counts', listener);

    cache.set('records.counts', { unread: 3 });
    expect(cache.update<{ unread: number }>('records.counts', (cur) => ({ ...cur, unread: 0 }))).toBe(true);
    expect(cache.getData('records.counts')).toEqual({ unread: 0 });
    expect(listener).toHaveBeenCalledTimes(2);

    cache.set('k1', 1);
    cache.set('k2', 2);
    // records.counts 仍有订阅者不会被淘汰，最旧的无订阅条目 k1 会被淘汰。
    expect(cache.size()).toBe(2);
    expect(cache.getData('records.counts')).toEqual({ unread: 0 });
    expect(cache.getData('k1')).toBeUndefined();
    expect(cache.getData('k2')).toBe(2);
    stop();
  });

  it('notifies subscribers on repeated invalidations while stale and aborts superseded inflight fetches', async () => {
    const cache = createPageCache();
    cache.set('stats.daily:2026-12-02', { renames: 1 });

    const signals: AbortSignal[] = [];
    const req1 = deferred<{ renames: number }>();
    const req2 = deferred<{ renames: number }>();
    let fetchCount = 0;

    const listener = vi.fn();
    const stop = cache.subscribe('stats.daily:2026-12-02', listener);

    // 第 1 次 invalidate：条目进入 stale 并通知订阅者，随后发起第 1 次重拉。
    cache.invalidate('stats.daily:2026-12-02');
    expect(cache.getInvalidationCount('stats.daily:2026-12-02')).toBe(1);
    expect(listener).toHaveBeenCalledTimes(1);

    const firstFetch = cache.fetch('stats.daily:2026-12-02', (signal) => {
      signals.push(signal);
      fetchCount += 1;
      return req1.promise;
    });
    expect(fetchCount).toBe(1);
    expect(signals[0].aborted).toBe(false);

    // 第 1 次重拉仍在途且条目仍为 stale 时，第 2 次 invalidate 必须继续通知订阅者并中止第 1 次请求。
    cache.invalidate('stats.daily:2026-12-02');
    expect(cache.getInvalidationCount('stats.daily:2026-12-02')).toBe(2);
    expect(listener).toHaveBeenCalledTimes(2);
    expect(signals[0].aborted).toBe(true);
    expect(cache.hasInflight('stats.daily:2026-12-02')).toBe(false);

    // 第 1 次请求即使稍后 reject AbortError 或 resolve 旧值，均不能产生异常或覆盖新数据。
    req1.reject(createAbortError());
    await expect(firstFetch).rejects.toSatisfy(isAbortError);

    // 订阅者响应第 2 次通知发起最新拉取并拿到最新数据。
    const secondFetch = cache.fetch('stats.daily:2026-12-02', (signal) => {
      signals.push(signal);
      fetchCount += 1;
      return req2.promise;
    });
    expect(fetchCount).toBe(2);
    expect(signals[1].aborted).toBe(false);

    req2.resolve({ renames: 3 });
    await expect(secondFetch).resolves.toEqual({ renames: 3 });
    expect(cache.getData('stats.daily:2026-12-02')).toEqual({ renames: 3 });
    expect(cache.isFresh('stats.daily:2026-12-02')).toBe(true);

    // set / invalidatePrefix 移除无 signal 消费者的在途请求时，同样应同步 abort 其 controller。
    let setSignal: AbortSignal | undefined;
    const setPending = deferred<string>();
    const setReq = cache.fetch('plugins.list', (signal) => {
      setSignal = signal;
      return setPending.promise;
    });
    cache.set('plugins.list', 'direct');
    expect(setSignal?.aborted).toBe(true);
    setPending.reject(createAbortError());
    await expect(setReq).rejects.toSatisfy(isAbortError);
    expect(cache.getData('plugins.list')).toBe('direct');

    let prefixSignal: AbortSignal | undefined;
    const prefixPending = deferred<string>();
    const prefixReq = cache.fetch('records.list:p1', (signal) => {
      prefixSignal = signal;
      return prefixPending.promise;
    });
    cache.invalidatePrefix('records.list:');
    expect(prefixSignal?.aborted).toBe(true);
    prefixPending.reject(createAbortError());
    await expect(prefixReq).rejects.toSatisfy(isAbortError);

    stop();
  });
});
