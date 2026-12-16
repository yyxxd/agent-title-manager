import { useEffect, useRef, useSyncExternalStore } from 'react';
import { CACHE_KEYS, STALE_TIME } from '../lib/cacheKeys';
import { pageCache } from '../lib/pageCache';
import { rpc } from '../rpc';
import { toast } from '../toast';
import { createSourcesController } from './sourcesController';
import type { SessionReconcile, SessionSourceHealth } from './types';

export function useSourceHealth({ onReconcileSettled }: { onReconcileSettled?: () => void } = {}) {
  const settledRef = useRef(onReconcileSettled);
  settledRef.current = onReconcileSettled;

  const controllerRef = useRef<ReturnType<typeof createSourcesController> | null>(null);
  if (!controllerRef.current) {
    controllerRef.current = createSourcesController({
      fetchHealth: (options) =>
        pageCache.fetch(
          CACHE_KEYS.sourcesHealth,
          (signal) => rpc<SessionSourceHealth[]>('records.sources.health', {}, { signal }),
          { signal: options?.signal, force: options?.force, staleTimeMs: STALE_TIME.records },
        ),
      requestReconcile: (sourceId) => rpc<SessionReconcile>('records.reconcile', { sourceId }),
      fetchReconcileStatus: (requestId, options) =>
        rpc<SessionReconcile>('records.reconcile.status', { requestId }, { signal: options?.signal }),
      onAlertToast: (message) => toast.error(message),
      onRecoveryToast: (message) => toast.success(message),
      onActionSuccess: (message) => toast.success(message),
      onActionError: (message) => toast.error(message),
      onReconcileSettled: () => settledRef.current?.(),
    });
  }
  const controller = controllerRef.current;

  useEffect(() => {
    controller.start();
    const events = window.wails?.Events;
    const stopSources = events?.On('records:sources-changed', ({ data }) => {
      controller.onSourcesChanged(data as { reason?: string } | undefined);
    });
    const stopChanged = events?.On('records:changed', ({ data }) => {
      controller.onRecordsChanged(data as { reason?: string } | undefined);
    });
    return () => {
      stopSources?.();
      stopChanged?.();
      controller.dispose();
    };
  }, [controller]);

  const snapshot = useSyncExternalStore(controller.subscribe, controller.getSnapshot);

  return {
    sources: snapshot.sources,
    loading: snapshot.loading,
    error: snapshot.error,
    visibleAlerts: snapshot.visibleAlerts,
    reconciles: snapshot.reconciles,
    submittingSourceIds: snapshot.submittingSourceIds,
    refresh: controller.refresh,
    reconcile: controller.reconcile,
    checkReconcileStatus: controller.checkReconcileStatus,
    dismissAlert: controller.dismissAlert,
  };
}
