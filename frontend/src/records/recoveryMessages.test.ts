import { describe, expect, it } from 'vitest';
import { recoveryStatusBadge, recoveryStatusLabel } from './recoveryMessages';
import { sessionAuthorizedActions, sessionIssueSummary, sessionPrimaryBadge } from './sessionMessages';
import type { SessionRecord } from './types';

const makeSession = (patch: Partial<SessionRecord> = {}): SessionRecord => ({
  sessionKey: '6NPM7NH5KFD4YF3CQ9Q63TAT5C',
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
  title: '恢复流程测试标题',
  protection: '',
  locked: false,
  namingStatus: 'applied',
  namingReason: '',
  nativeStatus: 'claimed',
  orcaStatus: 'unobserved',
  ...patch,
});

describe('recoveryStatus enum mapping and precedence', () => {
  it('maps every backend recoveryStatus phase to concise Chinese without raw codes', () => {
    const phases = [
      'reading',
      'content_pending',
      'format_error',
      'queued',
      'delivery_retry',
      'delivery_failed',
      'protected',
      'naming_pending',
      'naming_failed',
      'kept',
      'awaiting_native_host',
      'native_readback_pending',
      'orca_readback_pending',
      'orca_failed',
      'binding_changed',
      'completed',
    ];
    for (const phase of phases) {
      const label = recoveryStatusLabel(phase, 'claude');
      expect(label).toBeTruthy();
      expect(label).not.toContain(phase);
      const badge = recoveryStatusBadge(makeSession({ recoveryStatus: phase }));
      expect(badge?.label).toBeTruthy();
      expect(badge?.label).not.toContain(phase);
    }
  });

  it('distinguishes Claude Hook vs Pi extension and never shows ready/applied while recovery is active or failed', () => {
    const claudeHook = makeSession({ recoveryStatus: 'awaiting_native_host', agent: 'claude' });
    expect(sessionPrimaryBadge(claudeHook)).toEqual({ label: '待 Claude Hook', tone: 'accent' });
    expect(sessionIssueSummary(claudeHook)?.text).toContain('Claude Hook');

    const piExt = makeSession({ recoveryStatus: 'awaiting_native_host', agent: 'pi' });
    expect(sessionPrimaryBadge(piExt)).toEqual({ label: '待 Pi 扩展恢复', tone: 'accent' });
    expect(sessionIssueSummary(piExt)?.text).toContain('Pi 扩展');

    const nativeReadback = makeSession({ recoveryStatus: 'native_readback_pending', state: 'ready', namingStatus: 'applied' });
    expect(sessionPrimaryBadge(nativeReadback)).toEqual({ label: '待原生读回', tone: 'accent' });
    expect(sessionIssueSummary(nativeReadback)?.text).toContain('原生宿主读回');

    const orcaReadback = makeSession({ recoveryStatus: 'orca_readback_pending', state: 'ready', namingStatus: 'applied' });
    expect(sessionPrimaryBadge(orcaReadback)).toEqual({ label: '待 Orca 读回', tone: 'accent' });

    const orcaFail = makeSession({
      recoveryStatus: 'orca_failed',
      orcaStatus: 'failed',
      syncError: 'source_unavailable',
      actions: [{ kind: 'retry', eventId: 'evt-orca-1' }],
    });
    expect(sessionPrimaryBadge(orcaFail)).toEqual({ label: 'Orca 同步失败', tone: 'danger' });
    expect(sessionIssueSummary(orcaFail)).toEqual({ text: '会话来源暂不可用，可点击重试', tone: 'danger' });

    const bindingChanged = makeSession({ recoveryStatus: 'binding_changed', state: 'ready' });
    expect(sessionPrimaryBadge(bindingChanged)).toEqual({ label: '绑定已变化', tone: 'warning' });
  });

  it('prioritizes lock and cancel over active recoveryStatus', () => {
    const lockedSession = makeSession({
      locked: true,
      protection: 'manual_locked',
      recoveryStatus: 'awaiting_native_host',
    });
    expect(sessionPrimaryBadge(lockedSession)).toEqual({ label: '已锁定', tone: 'warning' });
    expect(sessionIssueSummary(lockedSession)).toEqual({ text: '已手动锁定，暂停自动命名', tone: 'warning' });

    const cancelledSession = makeSession({
      state: 'cancelled',
      reason: 'cancelled',
      recoveryStatus: 'native_readback_pending',
    });
    expect(sessionPrimaryBadge(cancelledSession)).toEqual({ label: '已取消', tone: 'neutral' });
    expect(sessionIssueSummary(cancelledSession)).toEqual({ text: '会话已取消处理', tone: 'neutral' });
  });

  it('clarifies cross-round retry target without altering authorized eventId', () => {
    const crossRound = makeSession({
      eventId: 'evt-new-kept',
      namingStatus: 'kept',
      orcaStatus: 'failed',
      syncError: 'source_unavailable',
      actions: [{ kind: 'retry', eventId: 'evt-old-failed' }],
    });
    expect(sessionAuthorizedActions(crossRound)).toEqual([
      {
        kind: 'retry',
        eventId: 'evt-old-failed',
        label: '重试此前失败',
        title: '当前轮次未改名，此操作将重试之前失败的 Orca 同步',
        primary: true,
        disabled: false,
      },
    ]);
    expect(sessionIssueSummary(crossRound)).toEqual({
      text: '本轮保持原标题；此前 会话来源暂不可用，可重试之前失败的同步',
      tone: 'danger',
    });
  });
});
