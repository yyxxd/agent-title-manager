import { formatTime } from '../rpc';
import { decisionMessages, failureMessages, formatCompactTime, type PillTone } from './messages';
import { recoveryStatusBadge } from './recoveryMessages';
import {
  entryLabels,
  inboxReasonMessages,
  namingStatusLabels,
  nativeStatusMeta,
  orcaStatusMeta,
  reconcileMeta,
  registryReasonMessages,
  sessionStateLabels,
  sourceHealthMeta,
  type SideTone,
} from './sessionLabels';
import type { SessionActionKind, SessionRecord } from './types';

export type { SideTone };

export const entryLabel = (entry: string) => (Object.hasOwn(entryLabels, entry) ? entryLabels[entry] : '未知入口');

export const sessionStateLabel = (state: string) =>
  Object.hasOwn(sessionStateLabels, state) ? sessionStateLabels[state] : '未知状态';

export function registryReasonText(reason?: string): string | undefined {
  const code = reason?.trim() ?? '';
  if (!code) return undefined;
  return Object.hasOwn(registryReasonMessages, code) ? registryReasonMessages[code] : '处理状态待确认';
}

export function namingStatusLabel(status?: string): string {
  const code = status?.trim() ?? '';
  if (!code) return '尚无命名记录';
  return Object.hasOwn(namingStatusLabels, code) ? namingStatusLabels[code] : '状态更新中';
}

export function resolveLegacyCodeText(code?: string): string | undefined {
  const value = code?.trim() ?? '';
  if (!value) return undefined;
  if (Object.hasOwn(inboxReasonMessages, value)) return inboxReasonMessages[value];
  if (value.startsWith('legacy_retry_deadline:')) {
    const inner = resolveLegacyCodeText(value.slice('legacy_retry_deadline:'.length));
    return inner ? `${inner}（已过重试时限）` : '历史入队事件已过重试时限';
  }
  if (Object.hasOwn(failureMessages, value)) return failureMessages[value];
  if (Object.hasOwn(decisionMessages, value)) return decisionMessages[value];
  if (Object.hasOwn(registryReasonMessages, value)) return registryReasonMessages[value];
  return undefined;
}

function structuredFailureText(failure?: SessionRecord['failure']): string | undefined {
  if (!failure?.code) return undefined;
  if (failure.code === 'title_too_long' && failure.length !== undefined && failure.limit !== undefined) {
    return `标题超过长度上限（${failure.length}/${failure.limit} 字）`;
  }
  return resolveLegacyCodeText(failure.code) ?? failureMessages.naming_failed;
}

export function protectionText(item: Pick<SessionRecord, 'locked' | 'protection'>): string | undefined {
  if (item.locked) return '已手动锁定，暂停自动命名';
  const code = item.protection?.trim() ?? '';
  if (!code) return undefined;
  return resolveLegacyCodeText(code) ?? '检测到受保护标题，暂停自动覆盖';
}

export const nativeStatusInfo = (status?: string): { label: string; tone: SideTone } => {
  const code = status?.trim() ?? '';
  if (!code) return nativeStatusMeta.unobserved;
  return Object.hasOwn(nativeStatusMeta, code) ? nativeStatusMeta[code] : { label: '状态未知', tone: 'neutral' };
};

export const orcaStatusInfo = (status?: string): { label: string; tone: SideTone } => {
  const code = status?.trim() ?? '';
  if (!code) return orcaStatusMeta.unobserved;
  return Object.hasOwn(orcaStatusMeta, code) ? orcaStatusMeta[code] : { label: '状态未知', tone: 'neutral' };
};

export const sourceHealthInfo = (status?: string): { label: string; tone: PillTone | 'success' } => {
  const code = status?.trim() ?? '';
  return Object.hasOwn(sourceHealthMeta, code) ? sourceHealthMeta[code] : { label: '状态未知', tone: 'neutral' };
};

export const reconcileStatusInfo = (status?: string): { label: string; tone: PillTone | 'success' } => {
  const code = status?.trim() ?? '';
  return Object.hasOwn(reconcileMeta, code) ? reconcileMeta[code] : { label: '处理中', tone: 'neutral' };
};

export const isOrcaOnlySynced = (item: Pick<SessionRecord, 'orcaStatus' | 'nativeStatus'>): boolean =>
  item.orcaStatus === 'synced' && item.nativeStatus === 'not_synced';

export const isProtectedFollowUp = (item: SessionRecord): boolean =>
  item.priorOrcaWrite === true && item.state === 'protected' && item.reason === 'ingress_protected' &&
  item.inboxReason === 'conditional_write_unavailable' && item.orcaStatus === 'unobserved' &&
  !item.locked && !item.protection && !item.failure;

export function sessionInboxNote(item: SessionRecord): string | undefined {
  if (isProtectedFollowUp(item)) return '上次 Orca 改名已确认。本轮未更新，无法核实自动改名条件。';
  if (item.state === 'failed' && item.namingStatus === 'failed' && !item.inboxReason &&
      !item.locked && !item.protection && item.orcaStatus === 'unobserved') {
    return structuredFailureText(item.failure);
  }
  if (item.inboxReason === 'conditional_write_unavailable' && item.orcaStatus === 'readback_required') {
    return 'Orca 改名结果尚未确认，不会重复发送。请核对会话标题。';
  }
  return resolveLegacyCodeText(item.inboxReason);
}

export const sessionOrcaInfo = (item: SessionRecord) =>
  isProtectedFollowUp(item) ? { label: '本轮未写入', tone: 'warning' } : orcaStatusInfo(item.orcaStatus);

export type SessionTitleDisplay = {
  headline: string;
  hasTitle: boolean;
  originTag?: string;
  nativeSubline?: string;
};

export function sessionTitleText(item: Pick<SessionRecord, 'title' | 'orcaTitle' | 'state'>): string {
  const title = item.title.trim();
  const orcaTitle = item.orcaTitle?.trim() ?? '';
  if (orcaTitle) return orcaTitle;
  if (title) return title;
  if (item.state === 'awaiting_content') return '未命名 · 等待对话正文';
  if (item.state === 'discovered') return '未命名 · 已发现会话';
  if (item.state === 'cancelled') return '未命名 · 已取消';
  if (item.state === 'format_error') return '未命名 · 格式异常';
  if (item.state === 'identity_unverified') return '未命名 · 绑定异常';
  return '会话标题尚未生成';
}

export function sessionTitleDisplay(
  item: Pick<SessionRecord, 'title' | 'orcaTitle' | 'state'>,
): SessionTitleDisplay {
  const nativeTitle = item.title.trim();
  const orcaTitle = item.orcaTitle?.trim() ?? '';
  if (orcaTitle) {
    const distinctFromNative = orcaTitle !== nativeTitle;
    return {
      headline: orcaTitle,
      hasTitle: true,
      originTag: distinctFromNative ? 'Orca 标题' : undefined,
      nativeSubline: distinctFromNative && nativeTitle ? `原生标题：${nativeTitle}` : undefined,
    };
  }
  if (nativeTitle) return { headline: nativeTitle, hasTitle: true };
  return { headline: sessionTitleText(item), hasTitle: false };
}

export function sessionDetailTitleRows(
  item: Pick<SessionRecord, 'title' | 'orcaTitle' | 'nativeStatus' | 'state'>,
): { label: string; value: string; isTitle?: boolean; isMuted?: boolean }[] {
  const nativeTitle = item.title.trim();
  const orcaTitle = item.orcaTitle?.trim() ?? '';
  if (orcaTitle && (orcaTitle !== nativeTitle || item.nativeStatus === 'not_synced')) {
    return [
      { label: 'Orca 标题', value: orcaTitle, isTitle: true },
      {
        label: '原生标题',
        value: nativeTitle || (item.nativeStatus === 'not_synced' ? '未同步（无原标题）' : '尚未生成'),
        isMuted: !nativeTitle,
      },
    ];
  }
  return [{ label: '完整标题', value: sessionTitleText(item), isTitle: true }];
}

export function sessionPrimaryBadge(item: SessionRecord): { label: string; tone: PillTone } {
  const rec = recoveryStatusBadge(item);
  if (item.state === 'format_error' || item.recoveryStatus === 'format_error') return { label: '格式异常', tone: 'danger' };
  if (item.state === 'identity_unverified') return { label: '绑定异常', tone: 'danger' };
  if (item.locked) return { label: '已锁定', tone: 'warning' };
  if (item.orcaStatus === 'readback_required') return { label: '待核实', tone: 'warning' };
  if (item.state === 'cancelled') return { label: '已取消', tone: 'neutral' };
  if (item.orcaStatus === 'protected' && item.actions?.some((a) => a.kind === 'adopt')) {
    return { label: '待确认', tone: 'warning' };
  }
  if (item.state === 'protected' || Boolean(item.protection) || item.orcaStatus === 'protected' || item.recoveryStatus === 'protected') {
    return { label: '已保护', tone: 'warning' };
  }
  if (item.recoveryStatus === 'binding_changed') return { label: '绑定已变化', tone: 'warning' };
  if (
    item.state === 'failed' || item.recoveryStatus === 'delivery_failed' || item.recoveryStatus === 'naming_failed' ||
    item.namingStatus === 'failed' || item.namingStatus === 'interrupted'
  ) {
    return { label: item.recoveryStatus === 'delivery_failed' ? '投递失败' : '命名失败', tone: 'danger' };
  }
  if (item.nativeStatus === 'failed') return { label: '原生写入失败', tone: 'danger' };
  if (item.orcaStatus === 'failed' || item.recoveryStatus === 'orca_failed') return { label: 'Orca 同步失败', tone: 'danger' };
  if (item.nativeStatus === 'invalidated') return { label: '绑定失效', tone: 'warning' };
  if (item.orcaStatus === 'blocked') return { label: '同步受阻', tone: 'warning' };
  if (isOrcaOnlySynced(item)) return { label: '原生未同步', tone: 'warning' };
  if (rec && item.recoveryStatus !== 'completed' && item.recoveryStatus !== 'kept') {
    return { label: rec.label, tone: rec.tone === 'success' ? 'accent' : rec.tone };
  }
  if (item.state === 'awaiting_content') return { label: '待正文', tone: 'accent' };
  if (
    item.namingStatus === 'running' || item.orcaStatus === 'writing' ||
    item.nativeStatus === 'claimed' || item.nativeStatus === 'readback_pending'
  ) return { label: '处理中', tone: 'accent' };
  if (item.namingStatus === 'needs_review') return { label: '待确认', tone: 'warning' };
  if (item.recoveryStatus === 'kept' && !item.namingStatus) return { label: '保持原标题', tone: 'neutral' };
  if (item.namingStatus === 'applied') return { label: '已命名', tone: 'neutral' };
  if (item.namingStatus === 'manual_change') return { label: '手动改名', tone: 'neutral' };
  if (item.namingStatus === 'observed_change') return { label: '外部改名', tone: 'neutral' };
  if (item.state === 'ready') return { label: '已就绪', tone: 'neutral' };
  if (item.state === 'discovered') return { label: '已发现', tone: 'neutral' };
  return { label: '已记录', tone: 'neutral' };
}

function hasCrossRoundRetry(item: Pick<SessionRecord, 'actions' | 'eventId' | 'namingStatus'>): boolean {
  const repId = item.eventId?.trim() ?? '';
  if (item.actions?.some((a) => a.kind === 'retry' && repId && a.eventId.trim() && a.eventId.trim() !== repId)) {
    return true;
  }
  return item.namingStatus === 'kept' && Boolean(item.actions?.some((a) => a.kind === 'retry'));
}

export function sessionIssueSummary(
  item: SessionRecord,
): { text: string; tone: 'danger' | 'warning' | 'neutral' } | null {
  const specificReason = item.reason !== 'legacy_unverified' ? registryReasonText(item.reason) : undefined;
  const inboxText = sessionInboxNote(item);
  const namingNote = resolveLegacyCodeText(item.namingReason);
  const rec = recoveryStatusBadge(item);
  if (item.state === 'format_error' || item.recoveryStatus === 'format_error') {
    return { text: specificReason ?? rec?.summary ?? '会话数据格式变化，无法解析', tone: 'danger' };
  }
  if (item.state === 'identity_unverified') return { text: specificReason ?? '会话身份未通过核验，已暂停处理', tone: 'danger' };
  const prot = protectionText(item);
  if (prot) return { text: prot, tone: 'warning' };
  if (item.orcaStatus === 'readback_required') {
    return { text: 'Orca 改名结果尚未确认，不会重复发送。请核对会话标题。', tone: 'warning' };
  }
  if (item.state === 'cancelled') return { text: specificReason ?? '会话已取消处理', tone: 'neutral' };
  if (item.orcaStatus === 'protected') {
    return { text: item.orcaTitleOrigin === 'manual' ? 'Orca 标题已手动修改，已暂停覆盖' : '已保留 Orca 中的现有标题', tone: 'warning' };
  }
  if (item.state === 'protected' || item.recoveryStatus === 'protected') {
    return { text: inboxText ?? namingNote ?? specificReason ?? rec?.summary ?? '检测到已有标题，已暂停自动覆盖', tone: 'warning' };
  }
  if (item.recoveryStatus === 'binding_changed') return { text: rec?.summary ?? '会话归属绑定已变化，已停止本次恢复', tone: 'warning' };
  if (
    item.state === 'failed' || item.recoveryStatus === 'delivery_failed' || item.recoveryStatus === 'naming_failed' ||
    item.namingStatus === 'failed' || item.namingStatus === 'interrupted'
  ) {
    const fallback = !item.eventId && !item.namingStatus ? '入队处理失败，未生成命名记录' : rec?.summary ?? '自动命名未完成，可稍后重试';
    return { text: structuredFailureText(item.failure) ?? inboxText ?? namingNote ?? specificReason ?? fallback, tone: 'danger' };
  }
  if (item.nativeStatus === 'failed') return { text: specificReason ?? '原生端标题写入失败', tone: 'danger' };
  if (item.orcaStatus === 'failed' || item.recoveryStatus === 'orca_failed') {
    const hasRetry = Boolean(item.actions?.some((a) => a.kind === 'retry'));
    const base = resolveLegacyCodeText(item.syncError) ?? (item.recoveryStatus === 'orca_failed' ? '原生已完成，Orca 标题同步失败' : 'Orca 标题同步失败');
    if (hasCrossRoundRetry(item)) {
      return { text: `本轮保持原标题；此前 ${base}，可重试之前失败的同步`, tone: 'danger' };
    }
    return { text: hasRetry ? `${base}，可点击重试` : base, tone: 'danger' };
  }
  if (item.nativeStatus === 'invalidated') return { text: '原生端会话绑定已失效', tone: 'warning' };
  if (item.orcaStatus === 'blocked') return { text: '两端标题不一致，暂无法自动同步', tone: 'warning' };
  if (isOrcaOnlySynced(item)) return null;
  if (rec?.summary && item.recoveryStatus !== 'completed') return { text: rec.summary, tone: 'neutral' };
  if (item.state === 'awaiting_content') return { text: specificReason ?? '等待首轮对话正文写入', tone: 'neutral' };
  return null;
}

export type SessionQuickAction = {
  kind: SessionActionKind;
  eventId: string;
  label: string;
  title?: string;
  primary: boolean;
  disabled: boolean;
};

export function sessionAuthorizedActions(item: Pick<SessionRecord, 'actions' | 'locked' | 'eventId'>): SessionQuickAction[] {
  if (!Array.isArray(item.actions) || item.actions.length === 0) return [];
  const repId = item.eventId?.trim() ?? '';
  const seen = new Set<SessionActionKind>();
  const result: SessionQuickAction[] = [];
  for (const action of item.actions) {
    if (action.kind !== 'retry' && action.kind !== 'rebind' && action.kind !== 'adopt' && action.kind !== 'unlock') continue;
    const kind: SessionActionKind = action.kind;
    if (seen.has(kind)) continue;
    seen.add(kind);
    const eventId = typeof action.eventId === 'string' ? action.eventId.trim() : '';
    const crossRoundRetry = kind === 'retry' && Boolean(repId && eventId && eventId !== repId);
    const label =
      kind === 'retry' ? (crossRoundRetry ? '重试此前失败' : '重试同步') : kind === 'rebind' ? '补同步' : kind === 'adopt' ? '采用新标题' : item.locked ? '解锁' : '允许命名';
    result.push({
      kind,
      eventId,
      label,
      title: crossRoundRetry ? '当前轮次未改名，此操作将重试之前失败的 Orca 同步' : undefined,
      primary: kind === 'retry' || kind === 'rebind',
      disabled: eventId === '',
    });
  }
  return result;
}

export function formatCompactTimeMs(ms?: number | null, now = new Date()): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '';
  return formatCompactTime(new Date(ms).toISOString(), now);
}

export function fullTimeMsTooltip(ms?: number | null): string | undefined {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return undefined;
  return formatTime(new Date(ms).toISOString());
}
