import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Attempt, RecordItem, RecordList } from '../rpc';
import {
  attemptTierNote,
  decisionMessages,
  failureMessages,
  failureText,
  recordIssueSummary,
  recordPrimaryBadge,
  rowDisplayTime,
} from './messages';
import { buildRecordsParams, createRecordsController, type RecordsQueryParams } from './recordsController';

const makeItem = (patch: Partial<RecordItem> = {}): RecordItem => ({
  id: 'rec-1',
  agent: 'codex',
  sessionId: 'sess-1',
  title: '优化记录页加载速度',
  status: 'applied',
  updatedAt: '2026-11-30T10:00:00Z',
  checkedAt: '2026-11-30T10:05:00Z',
  attempts: [],
  ...patch,
});

const makeList = (items: RecordItem[], next?: { updated: number; rowId: number }): RecordList => ({
  items,
  counts: { total: items.length, unread: 0, attention: 0, failed: 0, syncFailed: 0, protected: 0 },
  next,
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
  vi.useRealTimers();
});

describe('buildRecordsParams', () => {
  it('builds orthogonal filter and agent params without withNames', () => {
    const params = buildRecordsParams({
      filter: 'attention',
      agent: 'claude',
      query: '  hello  ',
      before: { updated: 100, rowId: 5 },
    });
    expect(params).toEqual({
      limit: 50,
      filter: 'attention',
      agent: 'claude',
      query: 'hello',
      before: { updated: 100, rowId: 5 },
      grouped: true,
    });
    expect('withNames' in params).toBe(false);
  });

  it('omits empty agent and undefined cursor', () => {
    const params = buildRecordsParams({ filter: 'all', agent: '', query: '' });
    expect(params).toEqual({ limit: 50, filter: 'all', query: '', grouped: true });
    expect('agent' in params).toBe(false);
    expect('before' in params).toBe(false);
  });
});

describe('records messages and classification', () => {
  it('never marks normal skip reasons as danger or issue summary', () => {
    for (const reason of ['throttled', 'model_keep_goal', 'confirmation_only', 'duplicate_turn', 'same_title']) {
      const item = makeItem({ status: 'kept', reason });
      expect(recordIssueSummary(item)).toBeNull();
      expect(recordPrimaryBadge(item).tone).toBe('neutral');
    }
  });

  it('classifies failures as danger and locked/protected as warning', () => {
    const failed = makeItem({
      status: 'failed',
      failure: { code: 'title_too_long', length: 36, limit: 24 },
    });
    expect(failureText(failed)).toBe('标题超过长度上限（36/24 字）');
    expect(recordIssueSummary(failed)).toEqual({ text: '标题超过长度上限（36/24 字）', tone: 'danger' });
    expect(recordPrimaryBadge(failed)).toEqual({ label: '命名失败', tone: 'danger' });

    const syncFailed = makeItem({ syncStatus: 'failed', syncError: '连接超时' });
    expect(recordIssueSummary(syncFailed)).toEqual({ text: '连接超时', tone: 'danger' });
    expect(recordPrimaryBadge(syncFailed)).toEqual({ label: '同步失败', tone: 'danger' });

    const locked = makeItem({ locked: true });
    expect(recordIssueSummary(locked)?.tone).toBe('warning');
    expect(recordPrimaryBadge(locked)).toEqual({ label: '已锁定', tone: 'warning' });
  });

  it('uses plain user-facing copy free of engineering jargon', () => {
    const allTexts = [...Object.values(failureMessages), ...Object.values(decisionMessages)].join('\n');
    expect(allTexts).not.toContain('Unicode');
    expect(allTexts).not.toContain('基线未验证');
    expect(allTexts).not.toContain('当前接口无法安全写入候选标题');
    expect(allTexts).not.toContain('部分回报');
  });

  it('hides default/unknown tiers and highlights non-default or downgraded tiers', () => {
    const base: Attempt = { provider: 'codex', model: 'gpt-5', status: 'completed' };
    expect(attemptTierNote({ ...base, requestedTier: 'standard', actualTier: 'unknown' })).toBeUndefined();
    expect(attemptTierNote({ ...base, requestedTier: '', actualTier: 'unknown' })).toBeUndefined();
    expect(attemptTierNote({ ...base, requestedTier: 'high', actualTier: 'medium' })).toBe('档位 high → medium');
    expect(attemptTierNote({ ...base, requestedTier: 'fast', actualTier: 'unknown' })).toBe('档位 fast');
  });

  it('falls back to checkedAt when changedAt is absent', () => {
    const item = makeItem({ changedAt: undefined, checkedAt: '2026-11-30T11:00:00Z' });
    expect(rowDisplayTime(item, 'changes')).toBe('2026-11-30T11:00:00Z');
  });
});

describe('createRecordsController', () => {
  it('debounces search input and clears immediately', async () => {
    vi.useFakeTimers();
    const calls: RecordsQueryParams[] = [];
    const ctrl = createRecordsController({
      fetchRecords: (params) => {
        calls.push(params);
        return Promise.resolve(makeList([]));
      },
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });
    ctrl.start();
    await vi.runAllTimersAsync();
    expect(calls).toHaveLength(1);

    ctrl.setQuery('a');
    ctrl.setQuery('ab');
    ctrl.setQuery('abc');
    await vi.advanceTimersByTimeAsync(249);
    expect(calls).toHaveLength(1);

    await vi.advanceTimersByTimeAsync(1);
    expect(calls).toHaveLength(2);
    expect(calls[1].query).toBe('abc');

    ctrl.clearQuery();
    await Promise.resolve();
    expect(calls).toHaveLength(3);
    expect(calls[2].query).toBe('');
    ctrl.dispose();
  });

  it('retains previous data while loading and ignores out-of-order responses', async () => {
    const req1 = deferred<RecordList>();
    const req2 = deferred<RecordList>();
    let count = 0;
    const ctrl = createRecordsController({
      fetchRecords: () => (++count === 1 ? req1.promise : req2.promise),
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });

    ctrl.start();
    ctrl.selectAgent('codex');

    const newer = makeList([makeItem({ id: 'new', title: '最新记录' })]);
    req2.resolve(newer);
    await Promise.resolve();
    expect(ctrl.getSnapshot().data?.items[0].id).toBe('new');
    expect(ctrl.getSnapshot().loading).toBe(false);

    // 较早发出的慢请求晚返回，不能覆盖最新数据。
    req1.resolve(makeList([makeItem({ id: 'old', title: '过期记录' })]));
    await Promise.resolve();
    expect(ctrl.getSnapshot().data?.items[0].id).toBe('new');

    // 再次切换筛选时保留旧列表不闪白。
    const req3 = deferred<RecordList>();
    const ctrl2 = createRecordsController({
      fetchRecords: () => (count++ === 2 ? Promise.resolve(newer) : req3.promise),
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });
    ctrl2.start();
    await Promise.resolve();
    ctrl2.selectFilter('locked');
    expect(ctrl2.getSnapshot().loading).toBe(true);
    expect(ctrl2.getSnapshot().data).toEqual(newer);
    ctrl.dispose();
    ctrl2.dispose();
  });

  it.each(['onRecordsChanged', 'onNamesUpdated', 'onFocusVisible'] as const)(
    'refreshes existing data silently on %s',
    async (event) => {
      const request = deferred<RecordList>();
      const original = makeList([makeItem({ status: 'running' })]);
      const updated = makeList([makeItem({ status: 'applied' })]);
      const ctrl = createRecordsController({
        fetchRecords: vi.fn(() => request.promise).mockResolvedValueOnce(original),
        markRead: () => Promise.resolve({ accepted: true }),
        onOpened: vi.fn(),
      });
      ctrl.start();
      await Promise.resolve();

      const loading: boolean[] = [];
      ctrl.subscribe(() => loading.push(ctrl.getSnapshot().loading));
      if (event === 'onFocusVisible') ctrl.onFocusVisible(true);
      else ctrl[event]();
      expect(ctrl.getSnapshot()).toMatchObject({ data: original, loading: false });

      request.resolve(updated);
      await Promise.resolve();
      expect(ctrl.getSnapshot()).toMatchObject({ data: updated, loading: false });
      expect(loading).not.toContain(true);
      ctrl.dispose();
    },
  );

  it('shows loading while an event refresh has no initial data', async () => {
    const request = deferred<RecordList>();
    const ctrl = createRecordsController({
      fetchRecords: () => request.promise,
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });
    ctrl.onRecordsChanged();
    expect(ctrl.getSnapshot().loading).toBe(true);
    expect(ctrl.getSnapshot().data).toBeUndefined();
    request.resolve(makeList([]));
    await Promise.resolve();
    expect(ctrl.getSnapshot().loading).toBe(false);
    ctrl.dispose();
  });

  it('auto-refreshes page 1 on records:changed and shows banner on page 2+', async () => {
    const calls: RecordsQueryParams[] = [];
    const markRead = vi.fn(() => Promise.resolve({ accepted: true }));
    const onOpened = vi.fn();
    const cursor = { updated: 500, rowId: 10 };
    const ctrl = createRecordsController({
      fetchRecords: (params) => {
        calls.push(params);
        return Promise.resolve(makeList([makeItem()], cursor));
      },
      markRead,
      onOpened,
    });

    ctrl.start();
    await Promise.resolve();
    expect(calls).toHaveLength(1);
    expect(markRead).toHaveBeenCalledTimes(1);
    expect(onOpened).toHaveBeenCalledWith(0);

    // 第 1 页收到 records:changed -> 静默刷新并异步标已读。
    ctrl.onRecordsChanged({ unread: 2 });
    await Promise.resolve();
    expect(calls).toHaveLength(2);
    expect(ctrl.getSnapshot().hasUpdates).toBe(false);
    expect(markRead).toHaveBeenCalledTimes(2);

    // 翻到第 2 页后收到 records:changed -> 不强制跳转，展示更新提示条。
    ctrl.nextPage();
    await Promise.resolve();
    expect(ctrl.getSnapshot().cursors).toHaveLength(1);
    const beforeEventCalls = calls.length;

    ctrl.onRecordsChanged({ unread: 1 });
    expect(calls).toHaveLength(beforeEventCalls);
    expect(ctrl.getSnapshot().hasUpdates).toBe(true);
    expect(ctrl.getSnapshot().cursors).toHaveLength(1);

    // records:names-updated 在第 2 页也应静默刷新并保留当前游标。
    ctrl.onNamesUpdated();
    await Promise.resolve();
    expect(calls).toHaveLength(beforeEventCalls + 1);
    expect(calls.at(-1)?.before).toEqual(cursor);

    // 点击提示条刷新 -> 回到第 1 页并清除提示。
    ctrl.refresh();
    await Promise.resolve();
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    expect(ctrl.getSnapshot().hasUpdates).toBe(false);
    ctrl.dispose();
  });
});
