import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { syncPluginAutoUpdate, usePluginAutoUpdateEvents } from '../pluginAutoUpdate';
import {
  rpc,
  type Plugin,
  type PluginListResponse,
  type RecordCounts,
  type Settings,
} from '../rpc';
import { CACHE_KEYS, STALE_TIME, invalidateRecordsRelated } from './cacheKeys';
import { pageCache } from './pageCache';

const subscribePlugins = (listener: () => void) => pageCache.subscribe(CACHE_KEYS.plugins, listener);
const getPluginsSnapshot = () => pageCache.getData<PluginListResponse>(CACHE_KEYS.plugins);

const subscribeSettings = (listener: () => void) => pageCache.subscribe(CACHE_KEYS.settings, listener);
const getSettingsSnapshot = () => pageCache.getData<Settings>(CACHE_KEYS.settings);

const subscribeCounts = (listener: () => void) => pageCache.subscribe(CACHE_KEYS.recordCounts, listener);
const getCountsSnapshot = () => pageCache.getData<RecordCounts>(CACHE_KEYS.recordCounts);

const EMPTY_PLUGINS: Plugin[] = [];

export function useShellData() {
  const pluginsResponse = useSyncExternalStore(subscribePlugins, getPluginsSnapshot);
  const settings = useSyncExternalStore(subscribeSettings, getSettingsSnapshot);
  const counts = useSyncExternalStore(subscribeCounts, getCountsSnapshot);
  const [unreadOverride, setUnreadOverride] = useState<number | undefined>();

  const countsSeq = useRef(0);
  const shellAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    if (pluginsResponse?.autoUpdate) {
      syncPluginAutoUpdate(pluginsResponse.autoUpdate);
    }
  }, [pluginsResponse?.autoUpdate]);

  const setUnread = useCallback((nextUnread: number) => {
    ++countsSeq.current;
    setUnreadOverride(nextUnread);
    pageCache.update<RecordCounts>(CACHE_KEYS.recordCounts, (current) =>
      current.unread === nextUnread ? current : { ...current, unread: nextUnread },
    );
  }, []);

  const refreshPlugins = useCallback((force = true) => {
    if (force) pageCache.invalidate(CACHE_KEYS.plugins);
    void pageCache
      .fetch(
        CACHE_KEYS.plugins,
        (signal) => rpc<PluginListResponse>('plugins.list', {}, { signal }),
        { staleTimeMs: STALE_TIME.plugins, force },
      )
      .then((res) => {
        syncPluginAutoUpdate(res.autoUpdate);
      })
      .catch(() => undefined);
  }, []);

  const refreshCounts = useCallback((force = false) => {
    const seq = ++countsSeq.current;
    void pageCache
      .fetch(
        CACHE_KEYS.recordCounts,
        (signal) => rpc<RecordCounts>('records.counts', { grouped: true }, { signal }),
        { staleTimeMs: STALE_TIME.recordCounts, force },
      )
      .then((res) => {
        if (seq === countsSeq.current) {
          setUnreadOverride(res.unread ?? 0);
        }
      })
      .catch(() => undefined);
  }, []);

  const refreshShell = useCallback((force = false) => {
    if (force) {
      shellAbortRef.current?.abort();
    } else {
      const pluginsReady = pageCache.isFresh(CACHE_KEYS.plugins, STALE_TIME.plugins) || pageCache.hasInflight(CACHE_KEYS.plugins);
      const settingsReady = pageCache.isFresh(CACHE_KEYS.settings, STALE_TIME.settings) || pageCache.hasInflight(CACHE_KEYS.settings);
      const countsReady = pageCache.isFresh(CACHE_KEYS.recordCounts, STALE_TIME.recordCounts) || pageCache.hasInflight(CACHE_KEYS.recordCounts);
      if (pluginsReady && settingsReady && countsReady) return;
    }

    const controller = new AbortController();
    if (force) shellAbortRef.current = controller;
    else if (!shellAbortRef.current || shellAbortRef.current.signal.aborted) shellAbortRef.current = controller;
    const seq = ++countsSeq.current;

    void Promise.allSettled([
      pageCache.fetch(
        CACHE_KEYS.plugins,
        (signal) => rpc<PluginListResponse>('plugins.list', {}, { signal }),
        { signal: controller.signal, staleTimeMs: STALE_TIME.plugins, force },
      ),
      pageCache.fetch(
        CACHE_KEYS.settings,
        (signal) => rpc<Settings>('settings.get', {}, { signal }),
        { signal: controller.signal, staleTimeMs: STALE_TIME.settings, force },
      ),
      pageCache.fetch(
        CACHE_KEYS.recordCounts,
        (signal) => rpc<RecordCounts>('records.counts', { grouped: true }, { signal }),
        { signal: controller.signal, staleTimeMs: STALE_TIME.recordCounts, force },
      ),
    ]).then(([pluginsRes, , countsRes]) => {
      if (controller.signal.aborted) return;
      if (pluginsRes.status === 'fulfilled') {
        syncPluginAutoUpdate(pluginsRes.value.autoUpdate);
      }
      if (countsRes.status === 'fulfilled' && seq === countsSeq.current) {
        setUnreadOverride(countsRes.value.unread ?? 0);
      }
    });
  }, []);

  const onSettingsSaved = useCallback((persisted: Settings) => {
    pageCache.set(CACHE_KEYS.settings, persisted);
  }, []);

  const onRecordsMutated = useCallback(() => {
    invalidateRecordsRelated();
    refreshCounts(true);
  }, [refreshCounts]);

  const handleAutoUpdateEvent = useCallback(() => {
    refreshPlugins(true);
  }, [refreshPlugins]);

  usePluginAutoUpdateEvents(handleAutoUpdateEvent);

  useEffect(() => {
    const events = window.wails?.Events;
    if (!events) return;
    const stopChanged = events.On('records:changed', ({ data }) => {
      invalidateRecordsRelated();
      const payload = data as { unread?: number } | undefined;
      if (typeof payload?.unread === 'number') {
        setUnread(payload.unread);
      }
    });
    const stopNames = events.On('records:names-updated', () => {
      pageCache.invalidatePrefix('records.list:');
      pageCache.invalidatePrefix('records.sessions.');
    });
    const stopSources = events.On('records:sources-changed', () => {
      pageCache.invalidate(CACHE_KEYS.sourcesHealth);
      pageCache.invalidatePrefix('records.sessions.');
    });
    return () => {
      stopChanged?.();
      stopNames?.();
      stopSources?.();
    };
  }, [setUnread]);

  useEffect(() => {
    refreshShell(false);
    return () => {
      shellAbortRef.current?.abort();
    };
  }, [refreshShell]);

  return {
    plugins: pluginsResponse?.items ?? EMPTY_PLUGINS,
    settings,
    unread: unreadOverride ?? counts?.unread ?? 0,
    setUnread,
    refreshShell,
    refreshPlugins,
    onSettingsSaved,
    onRecordsMutated,
  };
}
