import { errorText, isAbortError, type RecordCursor, type RecordList } from '../rpc';
import type { AgentFilter, RecordFilter } from './messages';

export type RecordsQueryParams = {
  limit: number;
  filter: RecordFilter;
  agent?: Exclude<AgentFilter, ''>;
  query: string;
  before?: RecordCursor;
  grouped: true;
};

export function buildRecordsParams(input: {
  filter: RecordFilter;
  agent: AgentFilter;
  query: string;
  before?: RecordCursor;
  limit?: number;
}): RecordsQueryParams {
  const params: RecordsQueryParams = {
    limit: input.limit ?? 50,
    filter: input.filter,
    query: input.query.trim(),
    grouped: true,
  };
  if (input.agent) params.agent = input.agent;
  if (input.before) params.before = input.before;
  return params;
}

export type RecordsSnapshot = {
  filter: RecordFilter;
  agent: AgentFilter;
  query: string;
  debouncedQuery: string;
  cursors: RecordCursor[];
  data?: RecordList;
  error?: string;
  loading: boolean;
  hasUpdates: boolean;
};

export type RecordsFetchOptions = {
  signal?: AbortSignal;
  force?: boolean;
};

export type RecordsControllerDeps = {
  initialFilter?: RecordFilter;
  fetchRecords: (params: RecordsQueryParams, options?: RecordsFetchOptions) => Promise<RecordList>;
  getCached?: (params: RecordsQueryParams) => { data?: RecordList; fresh: boolean } | undefined;
  shouldMarkRead?: () => boolean;
  markRead: () => Promise<{ accepted: boolean }>;
  onOpened: (unread: number) => void;
  debounceMs?: number;
  focusThrottleMs?: number;
  now?: () => number;
};

export function createRecordsController(deps: RecordsControllerDeps) {
  const debounceMs = deps.debounceMs ?? 250;
  const focusThrottleMs = deps.focusThrottleMs ?? 300;
  const now = deps.now ?? (() => Date.now());

  const initialFilter = deps.initialFilter ?? 'all';
  const initialCached = deps.getCached?.(
    buildRecordsParams({ filter: initialFilter, agent: '', query: '' }),
  );

  let state: RecordsSnapshot = {
    filter: initialFilter,
    agent: '',
    query: '',
    debouncedQuery: '',
    cursors: [],
    data: initialCached?.data,
    loading: !(initialCached?.data && initialCached.fresh),
    hasUpdates: false,
  };

  let requestSeq = 0;
  let activeAbort: AbortController | null = null;
  let paused = false;
  let disposed = false;
  let lastFocusRefresh = 0;
  let debounceTimer: ReturnType<typeof setTimeout> | undefined;
  const listeners = new Set<() => void>();

  function emit() {
    for (const listener of listeners) listener();
  }

  function setState(patch: Partial<RecordsSnapshot>) {
    state = { ...state, ...patch };
    emit();
  }

  function clearDebounce() {
    if (debounceTimer !== undefined) {
      clearTimeout(debounceTimer);
      debounceTimer = undefined;
    }
  }

  function abortActive() {
    if (activeAbort) {
      activeAbort.abort();
      activeAbort = null;
    }
  }

  function markAllReadAsync() {
    deps.onOpened(0);
    void deps.markRead().catch(() => undefined);
  }

  function loadCurrent(force = false, silent = false) {
    if (disposed) return;
    abortActive();
    const params = buildRecordsParams({
      filter: state.filter,
      agent: state.agent,
      query: state.debouncedQuery,
      before: state.cursors.at(-1),
    });
    const cached = !force ? deps.getCached?.(params) : undefined;
    if (cached?.data !== undefined && cached.fresh) {
      ++requestSeq;
      setState({
        data: cached.data,
        error: undefined,
        loading: false,
        hasUpdates: state.cursors.length === 0 ? false : state.hasUpdates,
      });
      return;
    }

    const seq = ++requestSeq;
    const controller = new AbortController();
    activeAbort = controller;
    setState({
      data: cached?.data ?? state.data,
      loading: state.loading || !silent || state.data === undefined,
      error: undefined,
    });
    void deps.fetchRecords(params, { signal: controller.signal, force }).then(
      (result) => {
        if (disposed || seq !== requestSeq || controller.signal.aborted) return;
        if (activeAbort === controller) activeAbort = null;
        setState({
          data: result,
          error: undefined,
          loading: false,
          hasUpdates: state.cursors.length === 0 ? false : state.hasUpdates,
        });
      },
      (err: unknown) => {
        if (disposed || seq !== requestSeq || controller.signal.aborted || isAbortError(err)) return;
        if (activeAbort === controller) activeAbort = null;
        setState({
          error: errorText(err),
          loading: false,
        });
      },
    );
  }

  return {
    getSnapshot: () => state,
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    start: () => {
      if (deps.shouldMarkRead?.() ?? true) {
        markAllReadAsync();
      }
      loadCurrent(false);
    },
    dispose: () => {
      disposed = true;
      abortActive();
      clearDebounce();
      listeners.clear();
    },
    setPaused: (next: boolean) => {
      paused = next;
    },
    selectFilter: (next: RecordFilter) => {
      if (state.filter === next && state.cursors.length === 0) return;
      setState({ filter: next, cursors: [], hasUpdates: false });
      loadCurrent();
    },
    selectAgent: (next: AgentFilter) => {
      if (state.agent === next && state.cursors.length === 0) return;
      setState({ agent: next, cursors: [] });
      loadCurrent();
    },
    setQuery: (next: string) => {
      clearDebounce();
      const trimmed = next.trim();
      if (trimmed === '') {
        const changed = state.debouncedQuery !== '' || state.cursors.length > 0;
        setState({ query: next, debouncedQuery: '', cursors: [] });
        if (changed) loadCurrent();
        return;
      }
      setState({ query: next, cursors: [] });
      debounceTimer = setTimeout(() => {
        debounceTimer = undefined;
        if (disposed) return;
        if (state.debouncedQuery !== trimmed) {
          setState({ debouncedQuery: trimmed, cursors: [] });
          loadCurrent();
        }
      }, debounceMs);
    },
    clearQuery: () => {
      clearDebounce();
      const hadQuery = state.debouncedQuery !== '' || state.cursors.length > 0;
      setState({ query: '', debouncedQuery: '', cursors: [] });
      if (hadQuery) loadCurrent();
    },
    resetFilters: () => {
      clearDebounce();
      setState({ filter: 'all', agent: '', query: '', debouncedQuery: '', cursors: [], hasUpdates: false });
      loadCurrent();
    },
    refresh: () => {
      clearDebounce();
      const trimmed = state.query.trim();
      setState({ debouncedQuery: trimmed, cursors: [], hasUpdates: false });
      loadCurrent(true);
    },
    nextPage: () => {
      const next = state.data?.next;
      if (!next) return;
      setState({ cursors: state.cursors.at(-1) === next ? state.cursors : [...state.cursors, next] });
      loadCurrent();
    },
    prevPage: () => {
      if (state.cursors.length === 0) return;
      setState({ cursors: state.cursors.slice(0, -1) });
      loadCurrent();
    },
    onRecordsChanged: (payload?: { unread?: number }) => {
      if (disposed) return;
      if (state.cursors.length > 0 || paused) {
        if (!state.hasUpdates) setState({ hasUpdates: true });
        return;
      }
      loadCurrent(true, true);
      if (typeof payload?.unread === 'number' && payload.unread > 0) {
        markAllReadAsync();
      }
    },
    onNamesUpdated: () => {
      if (disposed) return;
      loadCurrent(true, true);
    },
    onFocusVisible: (visible: boolean) => {
      if (disposed || !visible) return;
      const current = now();
      if (current - lastFocusRefresh < focusThrottleMs) return;
      lastFocusRefresh = current;
      if (state.cursors.length === 0 && !paused) {
        loadCurrent(false, true);
      }
    },
  };
}
