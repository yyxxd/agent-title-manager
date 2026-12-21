// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Records } from '../Records';
import { pageCache } from '../lib/pageCache';
import {
  nativeStatusInfo,
  sessionAuthorizedActions,
  sessionDetailTitleRows,
  sessionIssueSummary,
  sessionPrimaryBadge,
  sessionTitleDisplay,
} from './sessionMessages';
import type { SessionDetailResponse, SessionListResponse, SessionRecord } from './types';

const flush = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
};

describe('Records Orca-only native not_synced & multi-title differentiation', () => {
  let host: HTMLDivElement;
  let rpcCalls: { method: string; params: Record<string, unknown> }[];
  let sessions: SessionRecord[];

  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    pageCache.clear();
    host = document.createElement('div');
    document.body.append(host);
    rpcCalls = [];

    sessions = [
      {
        sessionKey: 'agy-orca-only-1',
        firstSeenAt: 1797290104000,
        lastSeenAt: 1797290204000,
        agent: 'antigravity',
        entry: 'orca',
        historical: false,
        generation: 1,
        verified: true,
        revision: 'rev-1',
        state: 'ready',
        reason: '',
        title: '原生旧草稿标题',
        orcaTitle: '这是一条用于验证多端标题分离展示的超长 Orca 会话标题内容',
        protection: '',
        locked: false,
        eventId: 'evt-agy-1',
        namingStatus: 'kept',
        namingReason: '',
        nativeStatus: 'not_synced',
        orcaStatus: 'synced',
        actions: [],
      },
      {
        sessionKey: 'agy-locked-disabled-unlock',
        firstSeenAt: 1797290000000,
        lastSeenAt: 1797290050000,
        agent: 'antigravity',
        entry: 'orca',
        historical: false,
        generation: 2,
        verified: true,
        revision: 'rev-2',
        state: 'ready',
        reason: '',
        title: '',
        orcaTitle: '锁定中的 Orca 标题',
        protection: '',
        locked: true,
        eventId: 'evt-agy-lock',
        namingStatus: 'kept',
        namingReason: '',
        nativeStatus: 'not_synced',
        orcaStatus: 'synced',
        actions: [{ kind: 'unlock', eventId: '' }],
      },
      {
        sessionKey: 'codex-double-synced',
        firstSeenAt: 1797289000000,
        lastSeenAt: 1797289500000,
        agent: 'codex',
        entry: 'orca',
        historical: false,
        generation: 1,
        verified: true,
        revision: 'rev-3',
        state: 'ready',
        reason: '',
        title: '双端同步标题一致',
        orcaTitle: '双端同步标题一致',
        protection: '',
        locked: false,
        eventId: 'evt-codex-1',
        namingStatus: 'applied',
        namingReason: '',
        nativeStatus: 'confirmed',
        orcaStatus: 'synced',
        actions: [],
      },
    ];

    window.wails = {
      Call: {
        ByName: vi.fn((_name: string, ...args: unknown[]) => {
          const method = typeof args[0] === 'string' ? args[0] : '';
          const body = typeof args[1] === 'string' ? args[1] : '{}';
          const params = JSON.parse(body) as Record<string, unknown>;
          rpcCalls.push({ method, params });
          if (method === 'records.sessions.list') {
            const resp: SessionListResponse = { items: sessions, total: sessions.length, attentionCount: 0 };
            return Promise.resolve(resp);
          }
          if (method === 'records.sessions.detail') {
            const target = sessions.find((s) => s.sessionKey === params.sessionKey) ?? sessions[0];
            const detail: SessionDetailResponse = {
              session: target,
              bindings: [{ generation: target.generation, nativeId: 'nat-1', startedAt: target.firstSeenAt, endedAt: null }],
              changes: [],
              attempts: [],
            };
            return Promise.resolve(detail);
          }
          if (method === 'records.sources.health') return Promise.resolve([]);
          if (method === 'records.markRead') return Promise.resolve({ accepted: true });
          return Promise.reject(new Error(`unexpected rpc ${method}`));
        }),
      },
    };
  });

  afterEach(() => {
    vi.restoreAllMocks();
    delete window.wails;
    host.remove();
  });

  it('shows 原生未同步, separates orcaTitle from native title, disables lock action without eventId, and avoids sync prompts', async () => {
    const root = createRoot(host);

    act(() => {
      root.render(<Records onOpened={vi.fn()} onChanged={vi.fn()} />);
    });
    await flush();

    const rows = Array.from(host.querySelectorAll('.record-item'));
    expect(rows).toHaveLength(3);

    const agyRowText = rows[0].textContent ?? '';
    expect(agyRowText).toContain('Orca 标题');
    expect(agyRowText).toContain('这是一条用于验证多端标题分离展示的超长 Orca 会话标题内容');
    expect(agyRowText).toContain('原生标题：原生旧草稿标题');
    expect(agyRowText).toContain('Orca 已同步');
    expect(agyRowText).toContain('原生未同步');
    expect(agyRowText).not.toContain('原生 未同步');
    expect(agyRowText).not.toContain('仅已同步至 Orca，原生标题未同步');
    expect(agyRowText).not.toContain('重试');
    expect(agyRowText).not.toContain('补同步');
    expect(rows[0].querySelectorAll('.pill-warning')).toHaveLength(1);

    // 手动锁优先保留「已锁定」，且缺失 eventId 的解锁按钮保持禁用。
    const lockedRowText = rows[1].textContent ?? '';
    expect(lockedRowText).toContain('已锁定');
    expect(lockedRowText).toContain('原生 未同步');
    const unlockBtn = rows[1].querySelector<HTMLButtonElement>('button:not(.record-expand-btn)');
    expect(unlockBtn?.textContent).toBe('解锁');
    expect(unlockBtn?.disabled).toBe(true);
    unlockBtn?.click();
    expect(rpcCalls.some((c) => c.method === 'records.unlock')).toBe(false);

    // 其他端双端同步成功保留原有正常语义。
    const codexRowText = rows[2].textContent ?? '';
    expect(codexRowText).toContain('原生 已确认');
    expect(codexRowText).toContain('Orca 已同步');
    expect(codexRowText).toContain('已命名');
    expect(codexRowText).not.toContain('原生未同步');

    // 展开第一行验证详情字段严格区分 Orca 标题与原生标题。
    const expandBtn = rows[0].querySelector<HTMLButtonElement>('button[aria-label="展开详情"]');
    act(() => {
      expandBtn?.click();
    });
    await flush();

    const detailText = rows[0].querySelector('.record-detail')?.textContent ?? '';
    expect(detailText).toContain('Orca 标题');
    expect(detailText).toContain('原生标题');
    expect(detailText).toContain('原生旧草稿标题');
    expect(detailText).toContain('Orca · 原生未同步');
    expect(detailText).toContain('原生端未同步');
    expect(detailText).toContain('Orca 端已同步');
    expect(detailText).toContain('已更新 Orca 标题');
    expect(detailText).not.toContain('保持原标题');

    act(() => root.unmount());
  });

  it.each([0, 2])('separates the prior receipt from a protected follow-up in row and detail (%i)', async (index) => {
    const row: SessionRecord = {
      ...sessions[index], state: 'protected', reason: 'ingress_protected', orcaStatus: 'unobserved',
      inboxReason: 'conditional_write_unavailable', namingReason: 'skipped_protected', priorOrcaWrite: true,
      nativeStatus: index === 0 ? 'not_synced' : 'legacy_applied',
    };
    sessions = [row];
    const root = createRoot(host);
    try {
      act(() => root.render(<Records onOpened={vi.fn()} onChanged={vi.fn()} />));
      await flush();
      const main = host.querySelector('.record-main')!;
      expect(main.textContent).toContain('已保护');
      expect(main.textContent).toContain('上次 Orca 改名已确认');
      expect(main.textContent).toContain('本轮未更新');
      act(() => main.querySelector<HTMLButtonElement>('button[aria-label="展开详情"]')!.click());
      await flush();
      const detail = host.querySelector('.record-detail')!;
      expect(detail.textContent).toContain('上次 Orca 改名已确认');
      expect(detail.textContent).toContain('本轮未自动命名');
      expect(detail.textContent).toContain('Orca 端本轮未写入');
      expect(host.textContent).not.toMatch(/暂不支持|已同步|已命名|保持原标题|已手动锁定|重试同步/);
    } finally {
      act(() => root.unmount());
    }
  });

  it('shows an invalid model response in the list and expanded detail when no write started', async () => {
    sessions = [{
      ...sessions[0], state: 'failed', namingStatus: 'failed', failure: { code: 'invalid_response' },
      orcaTitle: undefined, nativeStatus: 'unobserved', orcaStatus: 'unobserved',
    }];
    const root = createRoot(host);
    try {
      act(() => root.render(<Records onOpened={vi.fn()} onChanged={vi.fn()} />));
      await flush();
      const main = host.querySelector('.record-main')!;
      expect(main.textContent).toContain('命名失败');
      expect(main.textContent).toContain('模型返回的内容无法识别');
      act(() => main.querySelector<HTMLButtonElement>('button[aria-label="展开详情"]')!.click());
      await flush();
      const detail = host.querySelector('.record-detail')!;
      expect(detail.textContent).toContain('处理说明模型返回的内容无法识别');
      expect(host.textContent).not.toMatch(/已保护|暂不支持|检测到已有标题|手动锁定|已同步|重试同步/);
    } finally {
      act(() => root.unmount());
    }
  });

  it('keeps state semantics driven by projection fields rather than agent name and preserves lock/stale/rebind priority', () => {
    expect(nativeStatusInfo('not_synced')).toEqual({ label: '未同步', tone: 'warning' });

    const codexOrcaOnly: SessionRecord = {
      ...sessions[0],
      agent: 'codex',
      title: '',
      orcaTitle: '梳理会话鉴权与回读边界',
    };
    expect(sessionPrimaryBadge(codexOrcaOnly)).toEqual({ label: '原生未同步', tone: 'warning' });
    expect(sessionIssueSummary(codexOrcaOnly)).toBeNull();
    expect(sessionTitleDisplay(codexOrcaOnly)).toEqual({
      headline: '梳理会话鉴权与回读边界',
      hasTitle: true,
      originTag: 'Orca 标题',
      nativeSubline: undefined,
    });
    expect(sessionDetailTitleRows(codexOrcaOnly)).toEqual([
      { label: 'Orca 标题', value: '梳理会话鉴权与回读边界', isTitle: true },
      { label: '原生标题', value: '未同步（无原标题）', isMuted: true },
    ]);

    const lockedAgy = sessions[1];
    expect(sessionPrimaryBadge(lockedAgy)).toEqual({ label: '已锁定', tone: 'warning' });
    expect(sessionIssueSummary(lockedAgy)).toEqual({ text: '已手动锁定，暂停自动命名', tone: 'warning' });
    expect(sessionAuthorizedActions(lockedAgy).map((a) => [a.kind, a.disabled])).toEqual([['unlock', true]]);

    const doubleConfirmedAgy: SessionRecord = { ...sessions[2], agent: 'antigravity' };
    expect(sessionPrimaryBadge(doubleConfirmedAgy)).toEqual({ label: '已命名', tone: 'neutral' });
    expect(sessionDetailTitleRows(doubleConfirmedAgy)).toEqual([{ label: '完整标题', value: '双端同步标题一致', isTitle: true }]);

    const missingTitles: SessionRecord = { ...sessions[0], title: '', orcaTitle: undefined };
    expect(sessionTitleDisplay(missingTitles)).toEqual({ headline: '会话标题尚未生成', hasTitle: false });
    expect(sessionPrimaryBadge(missingTitles)).toEqual({ label: '原生未同步', tone: 'warning' });

    expect(sessionPrimaryBadge({ ...sessions[0], orcaStatus: 'stale' })).toEqual({ label: '已就绪', tone: 'neutral' });
    expect(sessionPrimaryBadge({ ...sessions[2], orcaStatus: 'stale' })).toEqual({ label: '已命名', tone: 'neutral' });
    expect(sessionPrimaryBadge({ ...sessions[0], recoveryStatus: 'binding_changed' })).toEqual({
      label: '绑定已变化',
      tone: 'warning',
    });
  });
});
