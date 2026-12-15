import { errorText, isAbortError } from '../rpc';
import type {
  AgentFilter, EntryFilter, RecordFilter, SessionCursor, SessionListResponse,
  SessionRecordsQueryParams, StateFilter,
} from './types';

export function buildSessionRecordsParams(input: {
  view?: RecordFilter; entry: EntryFilter; agent: AgentFilter; state: StateFilter;
  sourceId: string; query: string; before?: SessionCursor; limit?: number;
}): SessionRecordsQueryParams {
  const params: SessionRecordsQueryParams = { limit: input.limit ?? 50 };
  if (input.view && input.view !== 'all') params.view = input.view;
  if (input.agent) params.agent = input.agent;
  if (input.entry) params.entry = input.entry;
  if (input.sourceId.trim()) params.sourceId = input.sourceId.trim();
  if (input.state) params.state = input.state;
  const trimmedQuery = input.query.trim().slice(0, 256);
  if (trimmedQuery) params.query = trimmedQuery;
  if (input.before) params.before = input.before;
  return params;
}

export type RecordsSnapshot = {
  view: RecordFilter;
  entry: EntryFilter;
  agent: AgentFilter;
  state: StateFilter;
  sourceId: string;
  query: string;
  debouncedQuery: string;
  cursors: SessionCursor[];
  data?: SessionListResponse;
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
  fetchRecords: (params: SessionRecordsQueryParams, options?: RecordsFetchOptions) => Promise<SessionListResponse>;
  getCached?: (params: SessionRecordsQueryParams) => { data?: SessionListResponse; fresh: boolean } | undefined;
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

  const initialView: RecordFilter = deps.initialFilter ?? 'all';
  const initialCached = deps.getCached?.(
    buildSessionRecordsParams({ view: initialView, entry: '', agent: '', state: '', sourceId: '', query: '' }),
  );

  let state: RecordsSnapshot = {
    view: initialView,
    entry: '',
    agent: '',
    state: '',
    sourceId: '',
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

  function updateFilter<K extends 'view' | 'entry' | 'agent' | 'state' | 'sourceId'>(
    key: K,
    value: RecordsSnapshot[K],
  ) {
    if (state[key] === value && state.cursors.length === 0) return;
    setState({ [key]: value, cursors: [], hasUpdates: false } as Partial<RecordsSnapshot>);
    loadCurrent();
  }

  function loadCurrent(force = false, silent = false) {
    if (disposed) return;
    abortActive();
    const params = buildSessionRecordsParams({
      view: state.view,
      entry: state.entry,
      agent: state.agent,
      state: state.state,
      sourceId: state.sourceId,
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
        setState({ error: errorText(err), loading: false });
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
      if (deps.shouldMarkRead?.() ?? true) markAllReadAsync();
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
    selectView: (next: RecordFilter) => updateFilter('view', next),
    selectEntry: (next: EntryFilter) => updateFilter('entry', next),
    selectAgent: (next: AgentFilter) => updateFilter('agent', next),
    selectState: (next: StateFilter) => updateFilter('state', next),
    selectSourceId: (next: string) => updateFilter('sourceId', next.trim()),
    setQuery: (next: string) => {
      clearDebounce();
      const trimmed = next.trim().slice(0, 256);
      if (trimmed === '') {
        const changed = state.debouncedQuery !== '' || state.cursors.length > 0;
        setState({ query: next, debouncedQuery: '', cursors: [], hasUpdates: false });
        if (changed) loadCurrent();
        return;
      }
      setState({ query: next, cursors: [] });
      debounceTimer = setTimeout(() => {
        debounceTimer = undefined;
        if (disposed) return;
        if (state.debouncedQuery !== trimmed) {
          setState({ debouncedQuery: trimmed, cursors: [], hasUpdates: false });
          loadCurrent();
        }
      }, debounceMs);
    },
    clearQuery: () => {
      clearDebounce();
      const hadQuery = state.debouncedQuery !== '' || state.cursors.length > 0;
      setState({ query: '', debouncedQuery: '', cursors: [], hasUpdates: false });
      if (hadQuery) loadCurrent();
    },
    resetFilters: () => {
      clearDebounce();
      setState({
        view: 'all', entry: '', agent: '', state: '', sourceId: '',
        query: '', debouncedQuery: '', cursors: [], hasUpdates: false,
      });
      loadCurrent();
    },
    refresh: () => {
      clearDebounce();
      const trimmed = state.query.trim().slice(0, 256);
      setState({ debouncedQuery: trimmed, cursors: [], hasUpdates: false });
      loadCurrent(true);
    },
    nextPage: () => {
      const next = state.data?.next;
      if (!next) return;
      const prev = state.cursors.at(-1);
      const sameCursor = prev && prev.firstSeenAt === next.firstSeenAt && prev.sessionKey === next.sessionKey;
      setState({ cursors: sameCursor ? state.cursors : [...state.cursors, next] });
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
      if (typeof payload?.unread === 'number' && payload.unread > 0) markAllReadAsync();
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
      if (state.cursors.length === 0 && !paused) loadCurrent(false, true);
    },
  };
}
