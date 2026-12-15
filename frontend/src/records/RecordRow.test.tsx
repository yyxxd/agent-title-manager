// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { RecordRow } from './RecordRow';
import type { SessionQuickAction } from './sessionMessages';
import type { SessionRecord } from './types';

const baseSession: SessionRecord = {
  sessionKey: '6NPM7NH5KFD4YF3CQ9Q63TAT5C',
  firstSeenAt: 1797290104000,
  lastSeenAt: 1797290104000,
  agent: 'codex',
  entry: 'native',
  historical: false,
  generation: 1,
  verified: true,
  revision: 'rev-1',
  state: 'ready',
  reason: '',
  title: 'Target',
  protection: '',
  locked: false,
  namingStatus: 'applied',
  namingReason: '',
  nativeStatus: 'confirmed',
  orcaStatus: 'stale',
  eventId: 'evt-latest',
};

const actionButtons = (host: HTMLElement) =>
  Array.from(host.querySelectorAll('button')).filter((b) =>
    ['补同步', '重试同步', '重试此前失败', '采用新标题', '解锁', '允许命名'].includes(b.textContent ?? ''),
  );

it('hides unauthorized actions, disables missing eventId, and retries old eventId behind newer kept event', () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const onQuickAction = vi.fn<(action: SessionQuickAction, item: SessionRecord) => void>();
  const onToggleExpand = vi.fn();

  const renderRow = (patch: Partial<SessionRecord>, busy = false) => {
    act(() =>
      root.render(
        <RecordRow
          item={{ ...baseSession, ...patch }}
          expanded={false}
          busy={busy}
          onToggleExpand={onToggleExpand}
          onQuickAction={onQuickAction}
        />,
      ),
    );
    return actionButtons(host);
  };

  try {
    // 无 actions 授权时，即使状态为 failed / protected 且存在 eventId，也不渲染快捷操作按钮。
    expect(renderRow({ orcaStatus: 'failed', locked: true, state: 'protected', actions: undefined })).toEqual([]);
    expect(renderRow({ orcaStatus: 'failed', actions: [] })).toEqual([]);

    // 缺失 eventId 时安全禁用且不可触发。
    const disabledBtns = renderRow({ actions: [{ kind: 'retry', eventId: '   ' }] });
    expect(disabledBtns).toHaveLength(1);
    expect(disabledBtns[0].disabled).toBe(true);
    disabledBtns[0].click();
    expect(onQuickAction).not.toHaveBeenCalled();

    // 旧同步失败后新回合 kept：行状态为 kept/unchanged，但 retry 按钮独立使用旧失败事件 ID。
    const oldRetryBtns = renderRow({
      eventId: 'evt-new-keep',
      namingStatus: 'kept',
      orcaStatus: 'unchanged',
      actions: [
        { kind: 'retry', eventId: 'evt-old-sync-failed' },
        { kind: 'unlock', eventId: 'evt-lock-1' },
      ],
    });
    expect(oldRetryBtns.map((b) => b.textContent)).toEqual(['重试此前失败', '允许命名']);
    oldRetryBtns[0].click();
    oldRetryBtns[1].click();

    expect(onQuickAction.mock.calls.map(([action]) => [action.kind, action.eventId])).toEqual([
      ['retry', 'evt-old-sync-failed'],
      ['unlock', 'evt-lock-1'],
    ]);
    expect(onToggleExpand).not.toHaveBeenCalled();

    // busy 状态阻止点击。
    const busyBtns = renderRow({ actions: [{ kind: 'rebind', eventId: 'evt-bind' }] }, true);
    expect(busyBtns[0].disabled).toBe(true);
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it('preserves suggestedTitle, eventless inbox failure/protection reasons, and plain Chinese states', () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);

  try {
    act(() =>
      root.render(
        <div>
          <RecordRow
            item={{
              ...baseSession,
              sessionKey: 'k-await',
              state: 'awaiting_content',
              reason: 'content_pending',
              title: '',
              namingStatus: '',
              nativeStatus: 'unobserved',
              orcaStatus: 'unobserved',
              suggestedTitle: '候选摘要标题',
            }}
            expanded={false}
            busy={false}
            onToggleExpand={vi.fn()}
            onQuickAction={vi.fn()}
          />
          <RecordRow
            item={{
              ...baseSession,
              sessionKey: 'k-inbox-fail',
              state: 'failed',
              reason: 'legacy_unverified',
              eventId: undefined,
              namingStatus: '',
              namingReason: 'timeout',
              nativeStatus: 'unobserved',
              orcaStatus: 'unobserved',
            }}
            expanded={false}
            busy={false}
            onToggleExpand={vi.fn()}
            onQuickAction={vi.fn()}
          />
          <RecordRow
            item={{
              ...baseSession,
              sessionKey: 'k-inbox-prot',
              state: 'protected',
              reason: 'legacy_unverified',
              eventId: undefined,
              namingStatus: '',
              protection: 'unknown_protected',
              nativeStatus: 'unobserved',
              orcaStatus: 'unobserved',
            }}
            expanded={false}
            busy={false}
            onToggleExpand={vi.fn()}
            onQuickAction={vi.fn()}
          />
        </div>,
      ),
    );
    const text = host.textContent ?? '';
    expect(text).toContain('未命名 · 等待对话正文');
    expect(text).toContain('建议标题：候选摘要标题');
    expect(text).toContain('生成标题超时，可稍后重试');
    expect(text).toContain('检测到已有标题，已自动保护');
    expect(text).not.toContain('生成建议');
    expect(text).not.toContain('awaiting_content');
    expect(text).not.toContain('legacy_unverified');
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});
