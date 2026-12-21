import type { SessionActionKind, SessionRecord } from './types';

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
