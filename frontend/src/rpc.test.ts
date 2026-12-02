import { afterEach, describe, expect, it, vi } from 'vitest';
import { createAbortError, formatTime, isAbortError, recordCounts, rpc, type RecordItem } from './rpc';

const item = (patch: Partial<RecordItem>): RecordItem => ({
  id: 'id', agent: 'codex', sessionId: 'session', title: 'title', status: 'applied', updatedAt: '2026-01-01T00:00:00Z', attempts: [], ...patch,
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('recordCounts', () => {
  it('counts failures, sync failures and protected records', () => {
    const counts = recordCounts([item({ status: 'failed' }), item({ syncStatus: 'failed' }), item({ syncStatus: 'protected' })]);
    expect(counts).toEqual({ total: 3, unread: 3, attention: 3, failed: 1, syncFailed: 1, protected: 1 });
  });
});

describe('formatTime', () => {
  it('formats a valid timestamp for the user locale', () => {
    expect(formatTime('2026-01-02T03:04:05Z')).toMatch(/2026/);
  });
});

describe('rpc abort support', () => {
  it('identifies abort errors without matching regular errors', () => {
    expect(isAbortError(createAbortError())).toBe(true);
    expect(isAbortError(new DOMException('aborted', 'AbortError'))).toBe(true);
    expect(isAbortError(new Error('network failed'))).toBe(false);
    expect(isAbortError(null)).toBe(false);
  });

  it('rejects immediately without calling wails when signal is already aborted', async () => {
    const byName = vi.fn();
    vi.stubGlobal('window', { wails: { Call: { ByName: byName } } });
    const controller = new AbortController();
    controller.abort();

    await expect(rpc('plugins.list', {}, { signal: controller.signal })).rejects.toSatisfy(isAbortError);
    expect(byName).not.toHaveBeenCalled();
  });

  it('aborts an in-flight rpc call and ignores late settlement', async () => {
    const pending = deferred<{ ok: boolean }>();
    const byName = vi.fn(() => pending.promise);
    vi.stubGlobal('window', { wails: { Call: { ByName: byName } } });
    const controller = new AbortController();

    const call = rpc<{ ok: boolean }>('settings.get', {}, { signal: controller.signal });
    expect(byName).toHaveBeenCalledTimes(1);

    controller.abort();
    await expect(call).rejects.toSatisfy(isAbortError);

    // 底层慢请求晚返回或失败不应导致未处理异常。
    pending.reject(new Error('late error'));
    await Promise.resolve();
  });

  it('resolves normally when signal is not aborted', async () => {
    const byName = vi.fn(() => Promise.resolve({ items: [] }));
    vi.stubGlobal('window', { wails: { Call: { ByName: byName } } });
    const controller = new AbortController();

    await expect(rpc<{ items: unknown[] }>('plugins.list', {}, { signal: controller.signal })).resolves.toEqual({ items: [] });
  });
});
