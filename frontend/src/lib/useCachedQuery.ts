import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react';
import { errorText, isAbortError } from '../rpc';
import { pageCache } from './pageCache';

export type CachedQueryOptions = {
  staleTimeMs?: number;
  enabled?: boolean;
  retainPreviousKeyValue?: boolean;
};

export type CachedQueryResult<T> = {
  value: T | undefined;
  error: string | undefined;
  loading: boolean;
  refresh: () => void;
};

const noopSubscribe = () => () => undefined;
const undefinedSnapshot = () => undefined;
const zeroRevision = () => 0;

export function useCachedQuery<T>(
  key: string | null,
  fetcher: (signal: AbortSignal) => Promise<T>,
  options: CachedQueryOptions = {},
): CachedQueryResult<T> {
  const { staleTimeMs, enabled = true, retainPreviousKeyValue = false } = options;
  const activeKey = enabled ? key : null;

  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;

  const subscribe = useCallback(
    (listener: () => void) => (activeKey ? pageCache.subscribe(activeKey, listener) : noopSubscribe()),
    [activeKey],
  );
  const getValue = useCallback(
    () => (activeKey ? pageCache.getData<T>(activeKey) : undefinedSnapshot()),
    [activeKey],
  );
  const getInvalidationCount = useCallback(
    () => (activeKey ? pageCache.getInvalidationCount(activeKey) : zeroRevision()),
    [activeKey],
  );

  const cachedValue = useSyncExternalStore(subscribe, getValue);
  const invalidationCount = useSyncExternalStore(subscribe, getInvalidationCount);

  const lastValueRef = useRef<T | undefined>(cachedValue);
  if (cachedValue !== undefined) {
    lastValueRef.current = cachedValue;
  } else if (!retainPreviousKeyValue) {
    lastValueRef.current = undefined;
  }

  const [requestState, setRequestState] = useState<{
    key: string | null;
    loading: boolean;
    error?: string;
  }>({ key: activeKey, loading: false });

  const [forceTick, setForceTick] = useState(0);
  const handledForceRef = useRef(0);

  useEffect(() => {
    if (!activeKey) {
      setRequestState({ key: null, loading: false, error: undefined });
      return;
    }

    const force = forceTick > handledForceRef.current;
    if (force) handledForceRef.current = forceTick;

    if (!force && pageCache.isFresh(activeKey, staleTimeMs)) {
      setRequestState({ key: activeKey, loading: false, error: undefined });
      return;
    }

    const controller = new AbortController();
    setRequestState({ key: activeKey, loading: true, error: undefined });

    void pageCache
      .fetch(activeKey, (signal) => fetcherRef.current(signal), {
        signal: controller.signal,
        staleTimeMs,
        force,
      })
      .then(
        () => {
          if (controller.signal.aborted) return;
          setRequestState({ key: activeKey, loading: false, error: undefined });
        },
        (error: unknown) => {
          if (controller.signal.aborted || isAbortError(error)) return;
          setRequestState({ key: activeKey, loading: false, error: errorText(error) });
        },
      );

    return () => {
      controller.abort();
    };
  }, [activeKey, staleTimeMs, invalidationCount, forceTick]);

  const refresh = useCallback(() => {
    if (!activeKey) return;
    setForceTick((n) => n + 1);
  }, [activeKey]);

  const sameKey = requestState.key === activeKey;
  const value = cachedValue ?? (retainPreviousKeyValue ? lastValueRef.current : undefined);
  const needsInitialLoad = Boolean(
    activeKey && cachedValue === undefined && !pageCache.isFresh(activeKey, staleTimeMs) && (!sameKey || !requestState.error),
  );

  return {
    value,
    error: sameKey ? requestState.error : undefined,
    loading: Boolean(activeKey) && (sameKey ? requestState.loading : needsInitialLoad),
    refresh,
  };
}
