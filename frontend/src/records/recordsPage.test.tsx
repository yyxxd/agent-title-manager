// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Records } from '../Records';
import { pageCache } from '../lib/pageCache';
import { toast } from '../toast';
import type {
  SessionDetailResponse,
  SessionListResponse,
  SessionReconcile,
  SessionRecord,
  SessionSourceHealth,
} from './types';

const sourceA = 'a'.repeat(64);

const flush = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
};

describe('Records page integration with mocked RPC and events', () => {
  let host: HTMLDivElement;
  let listeners: Map<string, Set<(event: { data: unknown }) => void>>;
  let rpcCalls: { method: string; params: Record<string, unknown> }[];
  let listResponse: SessionListResponse;
  let detailResponse: SessionDetailResponse;
  let healthResponse: SessionSourceHealth[];
  let reconcileResponse: SessionReconcile;

  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    pageCache.clear();
    host = document.createElement('div');
    document.body.append(host);
    listeners = new Map();
    rpcCalls = [];

    const oldRetryBehindKeep: SessionRecord = {
      sessionKey: '6NPM7NH5KFD4YF3CQ9Q63TAT5C',
      firstSeenAt: 1797290104000,
      lastSeenAt: 1797290104000,
      agent: 'claude',
      entry: 'native',
      sourceId: sourceA,
      historical: false,
      generation: 0,
      verified: false,
      revision: 'r1',
      state: 'ready',
      reason: '',
      title: '排查记录页异常',
      protection: '',
      locked: false,
      eventId: 'evt-new-kept',
      namingStatus: 'kept',
      namingReason: '',
      nativeStatus: 'confirmed',
      orcaStatus: 'unchanged',
      actions: [{ kind: 'retry', eventId: 'evt-old-failed' }],
      suggestedTitle: '候选优化标题',
    };

    const eventlessInboxFail: SessionRecord = {
      sessionKey: 'legacy-inbox-fail',
      firstSeenAt: 1797285000000,
      lastSeenAt: 1797285000000,
      agent: 'pi',
      entry: 'native',
      historical: true,
      generation: 0,
      verified: false,
      revision: '',
      state: 'failed',
      reason: 'legacy_unverified',
      title: '',
      protection: '',
      locked: false,
      namingStatus: '',
      namingReason: 'timeout',
      nativeStatus: 'unobserved',
      orcaStatus: 'unobserved',
    };

    const legacyProtected: SessionRecord = {
      sessionKey: 'legacy-abc123',
      firstSeenAt: 1797280000000,
      lastSeenAt: 1797280100000,
      agent: 'codex',
      entry: 'orca',
      historical: true,
      generation: 2,
      verified: true,
      revision: 'r2',
      state: 'protected',
      reason: 'legacy_unverified',
      title: '候选新标题',
      protection: 'orca_title_protected',
      locked: false,
      eventId: 'evt-legacy-1',
      namingStatus: 'applied',
      namingReason: '',
      nativeStatus: 'confirmed',
      orcaStatus: 'protected',
      actions: [{ kind: 'adopt', eventId: 'evt-legacy-adopt' }],
    };

    listResponse = { items: [oldRetryBehindKeep, eventlessInboxFail, legacyProtected], total: 3, attentionCount: 2 };
    detailResponse = {
      session: legacyProtected,
      attempts: [
        {
          provider: 'codex',
          model: 'gpt-5',
          status: 'completed',
          inputTokens: 120,
          outputTokens: 16,
          startedAt: '2026-12-01T10:00:00Z',
        },
      ],
      bindings: [
        { generation: 2, nativeId: 'codex-new', startedAt: 1797280050000, endedAt: null },
        { generation: 1, nativeId: 'codex-old', startedAt: 1797280000000, endedAt: 1797280040000 },
      ],
      changes: [
        { id: 'chg-1', from: '旧标题', title: '候选新标题', source: 'auto', at: '2026-12-01T10:00:00Z' },
      ],
    };
    healthResponse = [
      {
        sourceId: sourceA,
        agent: 'claude',
        entry: 'native',
        status: 'alert',
        checkpointVersion: 3,
        lastSuccessAt: 0,
        lastFailureAt: 1797290100000,
        consecutiveFailures: 2,
        reason: 'timeout',
        nextRetryAt: 1797290200000,
        alertKey: 'ak-claude-1',
        pending: 1,
        oldestPendingAt: 1797290104000,
      },
      {
        sourceId: 'b'.repeat(64),
        agent: 'pi',
        entry: 'native',
        status: 'disabled',
        checkpointVersion: 1,
        lastSuccessAt: 0,
        lastFailureAt: 0,
        consecutiveFailures: 0,
        reason: '',
        nextRetryAt: 0,
        alertKey: '',
        pending: 0,
        oldestPendingAt: 0,
      },
    ];
    reconcileResponse = {
      requestId: '5HGB7WRR5RJEOM4T32BVCXTJJT',
      sourceId: sourceA,
      status: 'queued',
      requestedAt: 1797290110000,
      updatedAt: 1797290110000,
      reason: '',
    };

    window.wails = {
      Call: {
        ByName: vi.fn((_name: string, ...args: unknown[]) => {
          const method = typeof args[0] === 'string' ? args[0] : '';
          const body = typeof args[1] === 'string' ? args[1] : '{}';
          const params = JSON.parse(body) as Record<string, unknown>;
          rpcCalls.push({ method, params });
          if (method === 'records.sessions.list') return Promise.resolve(listResponse);
          if (method === 'records.sessions.detail') return Promise.resolve(detailResponse);
          if (method === 'records.sources.health') return Promise.resolve(healthResponse);
          if (method === 'records.reconcile') return Promise.resolve(reconcileResponse);
          if (method === 'records.reconcile.status') return Promise.resolve(reconcileResponse);
          if (method === 'records.markRead') return Promise.resolve({ accepted: true });
          if (method === 'sync.retry' || method === 'sync.adopt') return Promise.resolve({ accepted: true });
          return Promise.reject(new Error(`unexpected rpc ${method}`));
        }),
      },
      Events: {
        On: (name: string, cb: (event: { data: unknown }) => void) => {
          let set = listeners.get(name);
          if (!set) {
            set = new Set();
            listeners.set(name, set);
          }
          set.add(cb);
          return () => set?.delete(cb);
        },
      },
    };
  });

  afterEach(() => {
    delete window.wails;
    host.remove();
  });

  function emitWails(name: string, data: unknown) {
    for (const cb of listeners.get(name) ?? []) cb({ data });
  }

  it('uses per-action eventId, shows inbox failure & attempts, and handles alert recovery', async () => {
    const root = createRoot(host);

    act(() => {
      root.render(<Records onOpened={vi.fn()} onChanged={vi.fn()} />);
    });
    await flush();

    expect(host.textContent).toContain('建议标题：候选优化标题');
    expect(host.textContent).toContain('生成标题超时，可稍后重试');
    expect(host.textContent).toContain('需关注');
    expect(host.textContent).toContain('已停用');
    expect(host.textContent).not.toContain(sourceA);
    expect(host.textContent).not.toContain('ak-claude-1');

    // 停用来源的对账按钮保持禁用。
    const disabledReconcileBtn = Array.from(host.querySelectorAll('button[title="来源已停用"]'))[0] as HTMLButtonElement | undefined;
    expect(disabledReconcileBtn?.disabled).toBe(true);

    for (const [label, view] of [['对话', 'conversations'], ['历史补采', 'history'], ['临时观察', 'observations']]) {
      const tab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find(b => b.textContent === label);
      act(() => tab!.click());
      await flush();
      expect(tab?.getAttribute('aria-selected')).toBe('true');
      expect(rpcCalls).toContainEqual({ method: 'records.sessions.list', params: { limit: 50, view } });
    }
    const attentionTab = Array.from(host.querySelectorAll('button[role="tab"]')).find((b) => b.textContent?.includes('需关注')) as HTMLButtonElement | undefined;
    expect(attentionTab?.textContent).toContain('2');
    act(() => attentionTab?.click());
    await flush();
    expect(rpcCalls).toContainEqual({ method: 'records.sessions.list', params: { limit: 50, view: 'attention' } });

    const retryBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent === '重试此前失败');
    act(() => {
      retryBtn?.click();
    });
    await flush();
    expect(rpcCalls).toContainEqual({ method: 'sync.retry', params: { id: 'evt-old-failed' } });

    // 展开详情：验证 bindings、changes、以及原有历史消耗 attempts 均渲染。
    const expandButtons = Array.from(host.querySelectorAll('button[aria-label="展开详情"]'));
    act(() => {
      (expandButtons[2] as HTMLButtonElement).click();
    });
    await flush();
    expect(rpcCalls).toContainEqual({
      method: 'records.sessions.detail',
      params: { sessionKey: 'legacy-abc123' },
    });
    expect(host.textContent).toContain('第 2 代');
    expect(host.textContent).toContain('gpt-5');
    expect(host.textContent).toContain('入 120 / 出 16');

    // 重复告警不产生多余 alert 横幅，恢复事件清除横幅。
    act(() => {
      emitWails('records:sources-changed', { reason: 'records.source.alert', unread: 0 });
    });
    await flush();
    expect(host.querySelectorAll('[role="alert"]')).toHaveLength(1);

    healthResponse = [{ ...healthResponse[0], status: 'healthy', alertKey: '', reason: '', consecutiveFailures: 0 }];
    act(() => {
      emitWails('records:sources-changed', { reason: 'records.source.recovered', unread: 0 });
    });
    await flush();
    expect(host.querySelectorAll('[role="alert"]')).toHaveLength(0);

    // 确认采用新标题使用 adopt action 自己的 eventId。
    const toastSpy = vi.spyOn(toast, 'success');
    const adoptBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent === '采用新标题');
    act(() => {
      adoptBtn?.click();
    });
    await flush();
    const confirmBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent === '确认覆盖');
    act(() => {
      confirmBtn?.click();
    });
    await flush();
    expect(rpcCalls).toContainEqual({ method: 'sync.adopt', params: { id: 'evt-legacy-adopt' } });
    expect(toastSpy).toHaveBeenCalledWith('已提交采用新标题，等待同步至 Orca');
    toastSpy.mockRestore();

    act(() => root.unmount());
  });
});
