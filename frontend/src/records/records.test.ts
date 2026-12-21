import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Attempt } from '../rpc';
import { attemptTierNote, decisionMessages, failureMessages } from './messages';
import { buildSessionRecordsParams, createRecordsController } from './recordsController';
import type { SessionListResponse, SessionRecord, SessionRecordsQueryParams } from './types';

const makeSession = (patch: Partial<SessionRecord> = {}): SessionRecord => ({
  sessionKey: '6NPM7NH5KFD4YF3CQ9Q63TAT5C',
  firstSeenAt: 1797290104000,
  lastSeenAt: 1797290104000,
  agent: 'codex',
  entry: 'native',
  sourceId: 'a'.repeat(64),
  historical: false,
  generation: 1,
  verified: true,
  revision: 'rev-1',
  state: 'ready',
  reason: '',
  title: '优化记录页加载速度',
  protection: '',
  locked: false,
  namingStatus: 'applied',
  namingReason: '',
  nativeStatus: 'confirmed',
  orcaStatus: 'synced',
  ...patch,
});

const makeList = (
  items: SessionRecord[],
  next?: { firstSeenAt: number; sessionKey: string },
  total = items.length,
  attentionCount = 0,
): SessionListResponse => ({
  items,
  total,
  attentionCount,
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

describe('buildSessionRecordsParams', () => {
  it('builds orthogonal filters and preserves opaque cursor', () => {
    const params = buildSessionRecordsParams({
      view: 'attention',
      entry: 'orca',
      agent: 'claude',
      state: 'awaiting_content',
      sourceId: '  ' + 'b'.repeat(64) + '  ',
      query: '  hello  ',
      before: { firstSeenAt: 100, sessionKey: 'key-1' },
    });
    expect(params).toEqual({
      limit: 50,
      view: 'attention',
      entry: 'orca',
      agent: 'claude',
      state: 'awaiting_content',
      sourceId: 'b'.repeat(64),
      query: 'hello',
      before: { firstSeenAt: 100, sessionKey: 'key-1' },
    });
  });

  it('sends the default conversation view without empty filters or cursor', () => {
    const params = buildSessionRecordsParams({
      view: 'conversations',
      entry: '',
      agent: '',
      state: '',
      sourceId: '',
      query: '   ',
    });
    expect(params).toEqual({ limit: 50, view: 'conversations' });
  });
});

describe('legacy failure/decision copy checks', () => {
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
});

describe('createRecordsController', () => {
  it('debounces search input and clears immediately', async () => {
    vi.useFakeTimers();
    const calls: SessionRecordsQueryParams[] = [];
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
    expect(calls[2].query).toBeUndefined();
    ctrl.dispose();
  });

  it('retains previous data while loading, resets cursor on filter change, and ignores out-of-order responses', async () => {
    const req1 = deferred<SessionListResponse>();
    const req2 = deferred<SessionListResponse>();
    let count = 0;
    const ctrl = createRecordsController({
      fetchRecords: () => (++count === 1 ? req1.promise : req2.promise),
      markRead: () => Promise.resolve({ accepted: true }),
      onOpened: vi.fn(),
    });

    ctrl.start();
    ctrl.selectAgent('codex');

    const newer = makeList([makeSession({ sessionKey: 'new', title: '最新记录' })], {
      firstSeenAt: 100,
      sessionKey: 'new',
    });
    req2.resolve(newer);
    await Promise.resolve();
    expect(ctrl.getSnapshot().data?.items[0].sessionKey).toBe('new');
    expect(ctrl.getSnapshot().loading).toBe(false);

    req1.resolve(makeList([makeSession({ sessionKey: 'old', title: '过期记录' })]));
    await Promise.resolve();
    expect(ctrl.getSnapshot().data?.items[0].sessionKey).toBe('new');

    ctrl.nextPage();
    expect(ctrl.getSnapshot().cursors).toHaveLength(1);
    ctrl.selectView('attention');
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    expect(ctrl.getSnapshot().view).toBe('attention');
    ctrl.selectEntry('orca');
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    ctrl.selectState('awaiting_content');
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    ctrl.selectSourceId('c'.repeat(64));
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    ctrl.dispose();
  });

  it.each(['onRecordsChanged', 'onNamesUpdated', 'onFocusVisible'] as const)(
    'refreshes existing data silently on %s',
    async (event) => {
      const request = deferred<SessionListResponse>();
      const original = makeList([makeSession({ state: 'awaiting_content' })]);
      const updated = makeList([makeSession({ state: 'ready' })]);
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

  it('auto-refreshes page 1 on records:changed and shows banner on page 2+', async () => {
    const calls: SessionRecordsQueryParams[] = [];
    const markRead = vi.fn(() => Promise.resolve({ accepted: true }));
    const onOpened = vi.fn();
    const cursor = { firstSeenAt: 500, sessionKey: 'cursor-10' };
    const ctrl = createRecordsController({
      fetchRecords: (params) => {
        calls.push(params);
        return Promise.resolve(makeList([makeSession()], cursor));
      },
      markRead,
      onOpened,
    });

    ctrl.start();
    await Promise.resolve();
    expect(calls).toHaveLength(1);
    expect(markRead).toHaveBeenCalledTimes(1);
    expect(onOpened).toHaveBeenCalledWith(0);

    ctrl.onRecordsChanged({ unread: 2 });
    await Promise.resolve();
    expect(calls).toHaveLength(2);
    expect(ctrl.getSnapshot().hasUpdates).toBe(false);
    expect(markRead).toHaveBeenCalledTimes(2);

    ctrl.nextPage();
    await Promise.resolve();
    expect(ctrl.getSnapshot().cursors).toHaveLength(1);
    const beforeEventCalls = calls.length;

    ctrl.onRecordsChanged({ unread: 1 });
    expect(calls).toHaveLength(beforeEventCalls);
    expect(ctrl.getSnapshot().hasUpdates).toBe(true);
    expect(ctrl.getSnapshot().cursors).toHaveLength(1);

    ctrl.onNamesUpdated();
    await Promise.resolve();
    expect(calls).toHaveLength(beforeEventCalls + 1);
    expect(calls.at(-1)?.before).toEqual(cursor);

    ctrl.refresh();
    await Promise.resolve();
    expect(ctrl.getSnapshot().cursors).toHaveLength(0);
    expect(ctrl.getSnapshot().hasUpdates).toBe(false);
    ctrl.dispose();
  });
});
