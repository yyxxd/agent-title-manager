import { describe, expect, it, vi } from 'vitest';
import { createAbortError, type RecordItem, type RecordList } from '../rpc';
import { createRecordsController } from './recordsController';

const makeItem = (patch: Partial<RecordItem> = {}): RecordItem => ({
  id: 'rec-1',
  agent: 'codex',
  sessionId: 'sess-1',
  title: '优化切页记录缓存',
  status: 'applied',
  updatedAt: '2026-12-02T10:00:00Z',
  attempts: [],
  ...patch,
});

const makeList = (items: RecordItem[]): RecordList => ({
  items,
  counts: { total: items.length, unread: 0, attention: 0, failed: 0, syncFailed: 0, protected: 0 },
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

describe('recordsController abort and cache behavior', () => {
  it('aborts in-flight requests on filter change and dispose without surfacing AbortError', async () => {
    const signals: (AbortSignal | undefined)[] = [];
    const req1 = deferred<RecordList>();
    const req2 = deferred<RecordList>();
    const ctrl = createRecordsController({
      fetchRecords: (_params, options) => {
        signals.push(options?.signal);
        return signals.length === 1 ? req1.promise : req2.promise;
      },
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });

    ctrl.start();
    expect(signals[0]?.aborted).toBe(false);

    ctrl.selectAgent('claude');
    expect(signals[0]?.aborted).toBe(true);
    expect(signals[1]?.aborted).toBe(false);
    req1.reject(createAbortError());
    await Promise.resolve();
    expect(ctrl.getSnapshot().error).toBeUndefined();

    ctrl.dispose();
    expect(signals[1]?.aborted).toBe(true);
    req2.reject(createAbortError());
    await Promise.resolve();
    expect(ctrl.getSnapshot().error).toBeUndefined();
  });

  it('renders cached records immediately and skips fetch when cache is fresh', async () => {
    const cachedList = makeList([makeItem({ id: 'cached-1', title: '缓存记录' })]);
    const fetchRecords = vi.fn(() => Promise.resolve(makeList([makeItem({ id: 'fresh-2', title: '新记录' })])));
    const markRead = vi.fn(() => Promise.resolve({ accepted: true }));

    const freshCtrl = createRecordsController({
      getCached: () => ({ data: cachedList, fresh: true }),
      shouldMarkRead: () => false,
      fetchRecords,
      markRead,
      onOpened: vi.fn(),
    });
    expect(freshCtrl.getSnapshot().data).toEqual(cachedList);
    expect(freshCtrl.getSnapshot().loading).toBe(false);
    freshCtrl.start();
    expect(fetchRecords).not.toHaveBeenCalled();
    expect(markRead).not.toHaveBeenCalled();
    freshCtrl.dispose();

    const staleCtrl = createRecordsController({
      getCached: () => ({ data: cachedList, fresh: false }),
      shouldMarkRead: () => false,
      fetchRecords,
      markRead,
      onOpened: vi.fn(),
    });
    expect(staleCtrl.getSnapshot().data).toEqual(cachedList);
    staleCtrl.start();
    expect(fetchRecords).toHaveBeenCalledTimes(1);
    await Promise.resolve();
    expect(staleCtrl.getSnapshot().data?.items[0].id).toBe('fresh-2');
    staleCtrl.dispose();
  });
});
