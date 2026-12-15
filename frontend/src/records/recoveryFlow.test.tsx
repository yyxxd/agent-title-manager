// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Records } from '../Records';
import { pageCache } from '../lib/pageCache';
import { toast } from '../toast';
import type { SessionDetailResponse, SessionListResponse, SessionRecord } from './types';

const flush = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
};

describe('Records recovery transitions across two refresh rounds', () => {
  let host: HTMLDivElement;
  let listeners: Map<string, Set<(event: { data: unknown }) => void>>;
  let rpcCalls: { method: string; params: Record<string, unknown> }[];
  let currentSession: SessionRecord;
  let retryAccepted: boolean;

  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    pageCache.clear();
    host = document.createElement('div');
    document.body.append(host);
    listeners = new Map();
    rpcCalls = [];
    retryAccepted = true;

    currentSession = {
      sessionKey: 'rec-flow-1',
      firstSeenAt: 1797290104000,
      lastSeenAt: 1797290104000,
      agent: 'claude',
      entry: 'native',
      historical: false,
      generation: 1,
      verified: true,
      revision: 'rev-1',
      state: 'ready',
      reason: '',
      title: '恢复阶段标题',
      protection: '',
      locked: false,
      eventId: 'evt-rec-1',
      namingStatus: 'claimed',
      namingReason: '',
      nativeStatus: 'claimed',
      orcaStatus: 'unobserved',
      recoveryStatus: 'awaiting_native_host',
      actions: [],
    };

    window.wails = {
      Call: {
        ByName: vi.fn((_name: string, ...args: unknown[]) => {
          const method = typeof args[0] === 'string' ? args[0] : '';
          const body = typeof args[1] === 'string' ? args[1] : '{}';
          const params = JSON.parse(body) as Record<string, unknown>;
          rpcCalls.push({ method, params });
          if (method === 'records.sessions.list') {
            const resp: SessionListResponse = { items: [currentSession], total: 1, attentionCount: 1 };
            return Promise.resolve(resp);
          }
          if (method === 'records.sessions.detail') {
            const detail: SessionDetailResponse = {
              session: currentSession,
              bindings: [],
              changes: [],
              attempts: [],
            };
            return Promise.resolve(detail);
          }
          if (method === 'records.sources.health') return Promise.resolve([]);
          if (method === 'records.markRead') return Promise.resolve({ accepted: true });
          if (method === 'sync.retry') return Promise.resolve({ accepted: retryAccepted });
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
    vi.restoreAllMocks();
    delete window.wails;
    host.remove();
  });

  function emitWails(name: string, data: unknown) {
    for (const cb of listeners.get(name) ?? []) cb({ data });
  }

  it('tracks awaiting_native_host -> native_readback_pending -> orca_failed across two records:changed refreshes', async () => {
    const root = createRoot(host);
    act(() => {
      root.render(<Records onOpened={vi.fn()} onChanged={vi.fn()} />);
    });
    await flush();

    // 初始：awaiting_native_host（Claude）清晰展示且无误操作按钮。
    expect(host.textContent).toContain('待 Claude Hook');
    expect(host.textContent).toContain('等待下一次 Claude Hook 写入标题');
    expect(host.textContent).not.toContain('已就绪');
    expect(Array.from(host.querySelectorAll('button')).some((b) => b.textContent === '重试同步')).toBe(false);

    // 展开详情以同步观测两轮刷新后详情字段也随列表更新。
    const expandBtn = host.querySelector<HTMLButtonElement>('button[aria-label="展开详情"]');
    act(() => {
      expandBtn?.click();
    });
    await flush();
    expect(host.textContent).toContain('恢复状态');

    // 第一轮刷新：转为 native_readback_pending（仍不能显示已就绪/已命名）。
    currentSession = {
      ...currentSession,
      namingStatus: 'applied',
      nativeStatus: 'readback_pending',
      recoveryStatus: 'native_readback_pending',
    };
    act(() => {
      emitWails('records:changed', { unread: 0, reason: 'records.recovery' });
    });
    await flush();
    expect(host.textContent).toContain('待原生读回');
    expect(host.textContent).toContain('已提交写回，等待原生宿主读回确认');
    expect(host.textContent).not.toContain('已就绪');

    // 第二轮刷新：转为 orca_failed，并按 actions 出现授权的“重试同步”按钮。
    currentSession = {
      ...currentSession,
      nativeStatus: 'confirmed',
      orcaStatus: 'failed',
      syncError: 'source_unavailable',
      recoveryStatus: 'orca_failed',
      actions: [{ kind: 'retry', eventId: 'evt-rec-1' }],
    };
    act(() => {
      emitWails('records:changed', { unread: 1, reason: 'records.recovery' });
    });
    await flush();
    expect(host.textContent).toContain('Orca 同步失败');
    expect(host.textContent).toContain('会话来源暂不可用');

    const successSpy = vi.spyOn(toast, 'success');
    const errorSpy = vi.spyOn(toast, 'error');

    const retryBtn = Array.from(host.querySelectorAll('button')).find((b) => b.textContent === '重试同步');
    expect(retryBtn).toBeDefined();

    // 仅受理未真正入队（accepted: false）时不得提示成功。
    retryAccepted = false;
    act(() => {
      retryBtn?.click();
    });
    await flush();
    expect(successSpy).not.toHaveBeenCalled();
    expect(errorSpy).toHaveBeenCalledWith('记录状态已更新，请刷新后查看。');

    // 后端受理排队（accepted: true）时仅提示已提交排队，不宣称已完成同步。
    retryAccepted = true;
    const retryBtnAfter = Array.from(host.querySelectorAll('button')).find((b) => b.textContent === '重试同步');
    act(() => {
      retryBtnAfter?.click();
    });
    await flush();
    expect(rpcCalls).toContainEqual({ method: 'sync.retry', params: { id: 'evt-rec-1' } });
    expect(successSpy).toHaveBeenCalledWith('已提交重试同步，等待同步至 Orca');
    expect(successSpy).not.toHaveBeenCalledWith('已重新同步至 Orca');

    act(() => root.unmount());
  });
});
