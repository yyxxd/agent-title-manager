import { useEffect, useRef, useSyncExternalStore } from 'react';
import { rpc, type RecordList } from '../rpc';
import type { RecordFilter } from './messages';
import { createRecordsController } from './recordsController';

export function useRecords({
  initialFilter = 'all',
  pauseAutoRefresh = false,
  onOpened,
}: {
  initialFilter?: RecordFilter;
  pauseAutoRefresh?: boolean;
  onOpened: (unread: number) => void;
}) {
  const onOpenedRef = useRef(onOpened);
  onOpenedRef.current = onOpened;

  const controllerRef = useRef<ReturnType<typeof createRecordsController> | null>(null);
  if (!controllerRef.current) {
    controllerRef.current = createRecordsController({
      initialFilter,
      fetchRecords: (params) => rpc<RecordList>('records.list', params),
      markRead: () => rpc<{ accepted: boolean }>('records.markRead'),
      onOpened: (unread) => onOpenedRef.current(unread),
    });
  }
  const controller = controllerRef.current;

  useEffect(() => {
    controller.setPaused(pauseAutoRefresh);
  }, [controller, pauseAutoRefresh]);

  useEffect(() => {
    controller.start();
    const events = window.wails?.Events;
    const stopChanged = events?.On('records:changed', ({ data }) => {
      controller.onRecordsChanged(data as { unread?: number } | undefined);
    });
    const stopNames = events?.On('records:names-updated', () => {
      controller.onNamesUpdated();
    });
    const onVisible = () => controller.onFocusVisible(document.visibilityState === 'visible');
    window.addEventListener('focus', onVisible);
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      stopChanged?.();
      stopNames?.();
      window.removeEventListener('focus', onVisible);
      document.removeEventListener('visibilitychange', onVisible);
      controller.dispose();
    };
  }, [controller]);

  const snapshot = useSyncExternalStore(controller.subscribe, controller.getSnapshot);

  return {
    filter: snapshot.filter,
    agent: snapshot.agent,
    query: snapshot.query,
    page: snapshot.cursors.length + 1,
    hasPrev: snapshot.cursors.length > 0,
    hasNext: Boolean(snapshot.data?.next),
    data: snapshot.data,
    error: snapshot.error,
    loading: snapshot.loading,
    initialLoading: snapshot.loading && !snapshot.data,
    hasUpdates: snapshot.hasUpdates,
    selectFilter: controller.selectFilter,
    selectAgent: controller.selectAgent,
    setQuery: controller.setQuery,
    clearQuery: controller.clearQuery,
    resetFilters: controller.resetFilters,
    refresh: controller.refresh,
    nextPage: controller.nextPage,
    prevPage: controller.prevPage,
  };
}
