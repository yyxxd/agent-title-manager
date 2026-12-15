import { agentName } from '../rpc';
import { entryLabel, registryReasonText } from './sessionMessages';
import type { SessionSourceHealth } from './types';

export type SourceAlertItem = {
  dedupeKey: string;
  sourceId: string;
  agent: string;
  entry: string;
  reasonText: string;
};

export type SourceAlertTracker = {
  sync: (sources: SessionSourceHealth[], options?: { emitAlertToasts?: boolean }) => {
    visibleAlerts: SourceAlertItem[];
    newAlertMessages: string[];
    recoveredMessages: string[];
  };
  dismiss: (dedupeKey: string) => SourceAlertItem[];
  getVisibleAlerts: () => SourceAlertItem[];
};

export function sourceAlertKey(source: SessionSourceHealth): string {
  const raw = source.alertKey.trim();
  if (raw) return raw;
  return `${source.sourceId}:${source.reason || 'alert'}`;
}

export function createSourceAlertTracker(): SourceAlertTracker {
  const activeBySource = new Map<string, SourceAlertItem>();
  const notifiedKeys = new Set<string>();
  const dismissedKeys = new Set<string>();

  function getVisibleAlerts(): SourceAlertItem[] {
    const seenKeys = new Set<string>();
    const result: SourceAlertItem[] = [];
    for (const alert of activeBySource.values()) {
      if (dismissedKeys.has(alert.dedupeKey) || seenKeys.has(alert.dedupeKey)) continue;
      seenKeys.add(alert.dedupeKey);
      result.push(alert);
    }
    return result;
  }

  return {
    getVisibleAlerts,

    dismiss(dedupeKey: string) {
      dismissedKeys.add(dedupeKey);
      return getVisibleAlerts();
    },

    sync(sources: SessionSourceHealth[], options?: { emitAlertToasts?: boolean }) {
      const emitAlertToasts = options?.emitAlertToasts ?? false;
      const newAlertMessages: string[] = [];
      const recoveredMessages: string[] = [];
      const currentAlertSourceIds = new Set<string>();

      for (const source of sources) {
        if (source.status !== 'alert') continue;
        currentAlertSourceIds.add(source.sourceId);
        const dedupeKey = sourceAlertKey(source);
        const reasonText = registryReasonText(source.reason) ?? '来源扫描连续异常';
        const prev = activeBySource.get(source.sourceId);

        if (prev && prev.dedupeKey !== dedupeKey) {
          dismissedKeys.delete(prev.dedupeKey);
          notifiedKeys.delete(prev.dedupeKey);
        }

        const item: SourceAlertItem = {
          dedupeKey,
          sourceId: source.sourceId,
          agent: source.agent,
          entry: source.entry,
          reasonText,
        };
        activeBySource.set(source.sourceId, item);

        if (!notifiedKeys.has(dedupeKey)) {
          notifiedKeys.add(dedupeKey);
          if (emitAlertToasts) {
            newAlertMessages.push(`${agentName(source.agent)}（${entryLabel(source.entry)}）：${reasonText}`);
          }
        }
      }

      for (const [sourceId, prevAlert] of activeBySource.entries()) {
        if (currentAlertSourceIds.has(sourceId)) continue;
        activeBySource.delete(sourceId);
        dismissedKeys.delete(prevAlert.dedupeKey);
        notifiedKeys.delete(prevAlert.dedupeKey);

        const source = sources.find((item) => item.sourceId === sourceId);
        if (source && source.status !== 'alert' && !source.alertKey.trim()) {
          recoveredMessages.push(`${agentName(source.agent)}（${entryLabel(source.entry)}）来源已恢复正常`);
        }
      }

      return {
        visibleAlerts: getVisibleAlerts(),
        newAlertMessages,
        recoveredMessages,
      };
    },
  };
}
