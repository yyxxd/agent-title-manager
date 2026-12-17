import { describe, expect, it } from 'vitest';
import {
  entryLabel,
  formatCompactTimeMs,
  fullTimeMsTooltip,
  namingStatusLabel,
  nativeStatusInfo,
  orcaStatusInfo,
  registryReasonText,
  sessionAuthorizedActions,
  sessionIssueSummary,
  sessionPrimaryBadge,
  sessionStateLabel,
  sessionTitleText,
  sourceHealthInfo,
} from './sessionMessages';
import type { SessionRecord } from './types';

const makeSession = (patch: Partial<SessionRecord> = {}): SessionRecord => ({
  sessionKey: '6NPM7NH5KFD4YF3CQ9Q63TAT5C',
  firstSeenAt: 1797290104000,
  lastSeenAt: 1797290104000,
  agent: 'claude',
  entry: 'native',
  sourceId: 'a'.repeat(64),
  historical: false,
  generation: 1,
  verified: true,
  revision: 'rev-1',
  state: 'ready',
  reason: '',
  title: '优化会话记录列表',
  protection: '',
  locked: false,
  namingStatus: 'applied',
  namingReason: '',
  nativeStatus: 'confirmed',
  orcaStatus: 'synced',
  ...patch,
});

describe('sessionMessages contract mapping', () => {
  it('maps all states and entries to concise Chinese without leaking raw codes', () => {
    const states = [
      'discovered',
      'awaiting_content',
      'ready',
      'protected',
      'cancelled',
      'failed',
      'format_error',
      'identity_unverified',
    ];
    for (const state of states) {
      const label = sessionStateLabel(state);
      expect(label).not.toBe(state);
      expect(label).not.toMatch(/[a-z_]{4,}/);
    }
    expect(sessionStateLabel('unexpected_future_state')).toBe('未知状态');
    expect(entryLabel('native')).toBe('原生');
    expect(entryLabel('orca')).toBe('Orca');
    expect(entryLabel('bot')).toBe('Bot');
    expect(entryLabel('unknown_entry')).toBe('未知入口');
  });

  it('maps all allowlisted reasons and hides unknown raw codes', () => {
    const reasons = [
      'source_unavailable',
      'permission_denied',
      'timeout',
      'format_changed',
      'identity_conflict',
      'path_unverified',
      'content_pending',
      'cancelled',
      'provider_failed',
      'manual_lock',
      'legacy_unverified',
      'write_unconfirmed',
      'backlog',
      'ingress_failed',
      'ingress_protected',
    ];
    for (const reason of reasons) {
      const text = registryReasonText(reason);
      expect(text).toBeTruthy();
      expect(text).not.toContain(reason);
    }
    expect(registryReasonText('')).toBeUndefined();
    expect(registryReasonText('raw_internal_code')).toBe('处理状态待确认');
  });

  it('shows exact failure and protection reasons for eventless inbox records', () => {
    const inboxTimedOut = makeSession({
      state: 'failed',
      reason: 'legacy_unverified',
      eventId: undefined,
      namingStatus: '',
      namingReason: 'timeout',
    });
    expect(sessionIssueSummary(inboxTimedOut)).toEqual({ text: '生成标题超时，可稍后重试', tone: 'danger' });

    const inboxDeadline = makeSession({
      state: 'failed',
      reason: 'legacy_unverified',
      eventId: undefined,
      namingStatus: '',
      namingReason: 'legacy_retry_deadline:request_failed',
    });
    expect(sessionIssueSummary(inboxDeadline)).toEqual({
      text: '模型服务连接失败（已过重试时限）',
      tone: 'danger',
    });

    const inboxBareFail = makeSession({
      state: 'failed',
      reason: 'ingress_failed',
      eventId: undefined,
      namingStatus: '',
      namingReason: 'terminal_failed',
      inboxReason: 'external_forward_failed',
    });
    expect(sessionIssueSummary(inboxBareFail)).toEqual({
      text: '入队转发失败，未生成命名记录',
      tone: 'danger',
    });

    const inboxProtected = makeSession({
      state: 'protected',
      reason: 'ingress_protected',
      eventId: undefined,
      namingStatus: '',
      protection: '',
      namingReason: 'skipped_protected',
      inboxReason: 'observation_scope_unverified',
    });
    expect(sessionIssueSummary(inboxProtected)).toEqual({
      text: '会话来源作用域未通过核验',
      tone: 'warning',
    });

    const sanitizedSyncError = makeSession({
      orcaStatus: 'failed',
      syncError: 'write_unconfirmed',
    });
    expect(sessionIssueSummary(sanitizedSyncError)).toEqual({
      text: '标题写入尚未收到宿主确认',
      tone: 'danger',
    });
    expect(orcaStatusInfo('readback_required')).toEqual({ label: '待读回确认', tone: 'warning' });
    expect(orcaStatusInfo('recheck_required')).toEqual({ label: '待复核', tone: 'warning' });
    expect(sourceHealthInfo('disabled')).toEqual({ label: '已停用', tone: 'neutral' });
  });

  it('surfaces awaiting_content, cancelled, format_error, identity_unverified, and side failures clearly', () => {
    const awaiting = makeSession({ state: 'awaiting_content', reason: 'content_pending', title: '', namingStatus: '' });
    expect(sessionTitleText(awaiting)).toBe('未命名 · 等待对话正文');
    expect(sessionPrimaryBadge(awaiting)).toEqual({ label: '待正文', tone: 'accent' });

    const cancelled = makeSession({ state: 'cancelled', reason: 'cancelled', title: '' });
    expect(sessionTitleText(cancelled)).toBe('未命名 · 已取消');
    expect(sessionPrimaryBadge(cancelled)).toEqual({ label: '已取消', tone: 'neutral' });

    const formatErr = makeSession({ state: 'format_error', reason: 'format_changed', title: '' });
    expect(sessionPrimaryBadge(formatErr)).toEqual({ label: '格式异常', tone: 'danger' });
    expect(sessionIssueSummary(formatErr)).toEqual({ text: '会话数据格式变化，无法解析', tone: 'danger' });

    const identityErr = makeSession({ state: 'identity_unverified', reason: 'identity_conflict' });
    expect(sessionPrimaryBadge(identityErr)).toEqual({ label: '绑定异常', tone: 'danger' });
    expect(sessionIssueSummary(identityErr)).toEqual({ text: '检测到账号或会话身份冲突', tone: 'danger' });

    const nativeFail = makeSession({ nativeStatus: 'failed', orcaStatus: 'synced' });
    expect(sessionPrimaryBadge(nativeFail)).toEqual({ label: '原生写入失败', tone: 'danger' });
    expect(nativeStatusInfo('failed')).toEqual({ label: '写入失败', tone: 'danger' });
    expect(orcaStatusInfo('synced')).toEqual({ label: '已同步', tone: 'success' });
    expect(namingStatusLabel('')).toBe('尚无命名记录');
  });

  it('never infers a receipt from a name, or lets an old receipt override a lock, pending read or failure', () => {
    const row = makeSession({
      entry: 'orca', state: 'protected', reason: 'ingress_protected', orcaStatus: 'unobserved',
      inboxReason: 'conditional_write_unavailable', orcaTitle: '优化会话记录列表',
    });
    expect(sessionIssueSummary(row)?.text).toContain('暂不支持');
    row.priorOrcaWrite = true;
    expect(sessionIssueSummary({ ...row, locked: true })?.text).toContain('已手动锁定');
    expect(sessionIssueSummary({ ...row, orcaStatus: 'readback_required' })?.text).toContain('不会重复发送');
    expect(sessionIssueSummary({ ...row, state: 'failed', inboxReason: 'external_forward_failed' })?.text).toContain('转发失败');
    expect(sessionIssueSummary({ ...row, state: 'ready', inboxReason: '', namingStatus: 'kept', namingReason: 'model_keep' })).toBeNull();
  });

  it('authorizes actions strictly from session.actions and never infers from status or eventId', () => {
    expect(
      sessionAuthorizedActions(
        makeSession({ eventId: 'evt-1', orcaStatus: 'failed', locked: true, state: 'protected', actions: undefined }),
      ),
    ).toEqual([]);
    expect(
      sessionAuthorizedActions(makeSession({ eventId: 'evt-1', orcaStatus: 'failed', actions: [] })),
    ).toEqual([]);

    const oldRetryNewKeep = makeSession({
      eventId: 'evt-new-keep',
      namingStatus: 'kept',
      orcaStatus: 'unchanged',
      actions: [{ kind: 'retry', eventId: 'evt-old-sync-fail' }],
    });
    expect(sessionAuthorizedActions(oldRetryNewKeep)).toEqual([
      {
        kind: 'retry',
        eventId: 'evt-old-sync-fail',
        label: '重试此前失败',
        title: '当前轮次未改名，此操作将重试之前失败的 Orca 同步',
        primary: true,
        disabled: false,
      },
    ]);

    const missingIdDisabled = makeSession({
      actions: [
        { kind: 'retry', eventId: '' },
        { kind: 'unknown_kind', eventId: 'evt-x' },
      ],
    });
    expect(sessionAuthorizedActions(missingIdDisabled)).toEqual([
      { kind: 'retry', eventId: '', label: '重试同步', primary: true, disabled: true },
    ]);
  });

  it('treats zero or invalid numeric timestamps as absent', () => {
    expect(formatCompactTimeMs(0)).toBe('');
    expect(formatCompactTimeMs(-1)).toBe('');
    expect(formatCompactTimeMs(undefined)).toBe('');
    expect(fullTimeMsTooltip(0)).toBeUndefined();
    expect(fullTimeMsTooltip(1797290104000)).toMatch(/202/);
  });
});

it('keeps an unconfirmed send separate from a manual lock', () => {
  const pending = makeSession({ entry: 'orca', orcaStatus: 'readback_required', state: 'protected', namingStatus: 'candidate' });
  expect(sessionPrimaryBadge(pending).label).toBe('待核实');
  expect(sessionIssueSummary(pending)?.text).toContain('不会重复发送');
  expect(sessionPrimaryBadge({ ...pending, locked: true }).label).toBe('已锁定');
});
