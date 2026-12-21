import { useEffect, useRef, useSyncExternalStore } from 'react';
import { CACHE_KEYS, sessionsListKey, STALE_TIME } from '../lib/cacheKeys';
import { pageCache } from '../lib/pageCache';
import { rpc } from '../rpc';
import { createRecordsController } from './recordsController';
import type { RecordFilter, SessionListResponse } from './types';

export function useRecords({
  initialFilter = 'conversations',
  pauseAutoRefresh = false,
  unread,
  onOpened,
}: {
  initialFilter?: RecordFilter;
  pauseAutoRefresh?: boolean;
  unread?: number;
  onOpened: (unread: number) => void;
}) {
  const onOpenedRef = useRef(onOpened);
  onOpenedRef.current = onOpened;
  const unreadRef = useRef(unread);
  unreadRef.current = unread;

  const controllerRef = useRef<ReturnType<typeof createRecordsController> | null>(null);
  if (!controllerRef.current) {
    controllerRef.current = createRecordsController({
      initialFilter,
      getCached: (params) => pageCache.peek<SessionListResponse>(sessionsListKey(params), STALE_TIME.records),
      shouldMarkRead: () =>
        (unreadRef.current ?? 1) > 0 || !pageCache.isFresh(CACHE_KEYS.recordCounts, STALE_TIME.recordCounts),
      fetchRecords: (params, options) =>
        pageCache.fetch(
          sessionsListKey(params),
          (signal) => rpc<SessionListResponse>('records.sessions.list', params, { signal }),
          { signal: options?.signal, force: options?.force, staleTimeMs: STALE_TIME.records },
        ),
      markRead: () => rpc<{ accepted: boolean }>('records.markRead'),
      onOpened: (nextUnread) => onOpenedRef.current(nextUnread),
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
    view: snapshot.view,
    entry: snapshot.entry,
    agent: snapshot.agent,
    state: snapshot.state,
    sourceId: snapshot.sourceId,
    query: snapshot.query,
    page: snapshot.cursors.length + 1,
    hasPrev: snapshot.cursors.length > 0,
    hasNext: Boolean(snapshot.data?.next),
    attentionCount: snapshot.data?.attentionCount ?? 0,
    data: snapshot.data,
    error: snapshot.error,
    loading: snapshot.loading,
    initialLoading: snapshot.loading && !snapshot.data,
    hasUpdates: snapshot.hasUpdates,
    selectView: controller.selectView,
    selectEntry: controller.selectEntry,
    selectAgent: controller.selectAgent,
    selectState: controller.selectState,
    selectSourceId: controller.selectSourceId,
    setQuery: controller.setQuery,
    clearQuery: controller.clearQuery,
    resetFilters: controller.resetFilters,
    refresh: controller.refresh,
    nextPage: controller.nextPage,
    prevPage: controller.prevPage,
  };
}
