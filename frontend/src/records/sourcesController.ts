import { errorText, isAbortError } from '../rpc';
import { createSourceAlertTracker, type SourceAlertItem } from './sourceAlerts';
import type { SessionReconcile, SessionSourceHealth } from './types';

export type SourcesSnapshot = {
  sources: SessionSourceHealth[];
  loading: boolean;
  error?: string;
  visibleAlerts: SourceAlertItem[];
  reconciles: Record<string, SessionReconcile>;
  submittingSourceIds: Record<string, boolean>;
};

export type SourcesControllerDeps = {
  fetchHealth: (options?: { signal?: AbortSignal; force?: boolean }) => Promise<SessionSourceHealth[]>;
  requestReconcile: (sourceId: string) => Promise<SessionReconcile>;
  fetchReconcileStatus: (requestId: string, options?: { signal?: AbortSignal }) => Promise<SessionReconcile>;
  onAlertToast?: (message: string) => void;
  onRecoveryToast?: (message: string) => void;
  onActionSuccess?: (message: string) => void;
  onActionError?: (message: string) => void;
  onReconcileSettled?: () => void;
};

export function createSourcesController(deps: SourcesControllerDeps) {
  const tracker = createSourceAlertTracker();
  let state: SourcesSnapshot = {
    sources: [],
    loading: true,
    visibleAlerts: [],
    reconciles: {},
    submittingSourceIds: {},
  };

  let disposed = false;
  let healthSeq = 0;
  let healthAbort: AbortController | null = null;
  let statusAbort: AbortController | null = null;
  const listeners = new Set<() => void>();

  function emit() {
    for (const listener of listeners) listener();
  }

  function setState(patch: Partial<SourcesSnapshot>) {
    state = { ...state, ...patch };
    emit();
  }

  function activeReconciles(): SessionReconcile[] {
    return Object.values(state.reconciles).filter(
      (item) => item.status === 'queued' || item.status === 'running',
    );
  }

  function loadHealth(options?: { force?: boolean; silent?: boolean; emitAlertToasts?: boolean }) {
    if (disposed) return;
    healthAbort?.abort();
    const controller = new AbortController();
    healthAbort = controller;
    const seq = ++healthSeq;
    const silent = options?.silent ?? state.sources.length > 0;

    if (!silent) {
      setState({ loading: true, error: undefined });
    }

    void deps.fetchHealth({ signal: controller.signal, force: options?.force ?? false }).then(
      (items) => {
        if (disposed || seq !== healthSeq || controller.signal.aborted) return;
        if (healthAbort === controller) healthAbort = null;
        const list = Array.isArray(items) ? items : [];
        const synced = tracker.sync(list, { emitAlertToasts: options?.emitAlertToasts ?? false });
        setState({
          sources: list,
          loading: false,
          error: undefined,
          visibleAlerts: synced.visibleAlerts,
        });
        for (const msg of synced.newAlertMessages) deps.onAlertToast?.(msg);
        for (const msg of synced.recoveredMessages) deps.onRecoveryToast?.(msg);
      },
      (err: unknown) => {
        if (disposed || seq !== healthSeq || controller.signal.aborted || isAbortError(err)) return;
        if (healthAbort === controller) healthAbort = null;
        setState({
          loading: false,
          error: errorText(err),
        });
      },
    );
  }

  function refreshActiveReconciles() {
    if (disposed) return;
    const active = activeReconciles();
    if (active.length === 0) return;

    statusAbort?.abort();
    const controller = new AbortController();
    statusAbort = controller;

    void Promise.allSettled(
      active.map((req) => deps.fetchReconcileStatus(req.requestId, { signal: controller.signal })),
    ).then((results) => {
      if (disposed || controller.signal.aborted) return;
      if (statusAbort === controller) statusAbort = null;
      let anyUpdated = false;
      let anySettled = false;
      const nextReconciles = { ...state.reconciles };

      for (const result of results) {
        if (result.status !== 'fulfilled') continue;
        const latest = result.value;
        const prev = nextReconciles[latest.sourceId];
        if (
          !prev ||
          prev.status !== latest.status ||
          prev.updatedAt !== latest.updatedAt ||
          prev.reason !== latest.reason
        ) {
          nextReconciles[latest.sourceId] = latest;
          anyUpdated = true;
          if (latest.status === 'completed' || latest.status === 'failed') {
            anySettled = true;
          }
        }
      }

      if (anyUpdated) {
        setState({ reconciles: nextReconciles });
      }
      if (anySettled) {
        loadHealth({ force: true, silent: true, emitAlertToasts: true });
        deps.onReconcileSettled?.();
      }
    });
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
      loadHealth({ force: true, silent: false, emitAlertToasts: false });
    },
    dispose: () => {
      disposed = true;
      healthAbort?.abort();
      statusAbort?.abort();
      listeners.clear();
    },
    refresh: () => {
      loadHealth({ force: true, silent: state.sources.length > 0, emitAlertToasts: false });
      refreshActiveReconciles();
    },
    onSourcesChanged: (payload?: { reason?: string }) => {
      if (disposed) return;
      loadHealth({
        force: true,
        silent: true,
        emitAlertToasts: payload?.reason === 'records.source.alert',
      });
    },
    onRecordsChanged: (payload?: { reason?: string }) => {
      if (disposed) return;
      refreshActiveReconciles();
      if (payload?.reason === 'records.reconcile') {
        loadHealth({ force: true, silent: true, emitAlertToasts: true });
      }
    },
    dismissAlert: (dedupeKey: string) => {
      setState({ visibleAlerts: tracker.dismiss(dedupeKey) });
    },
    checkReconcileStatus: (sourceId: string) => {
      const current = state.reconciles[sourceId];
      if (!current || disposed) return;
      void deps.fetchReconcileStatus(current.requestId).then(
        (latest) => {
          if (disposed) return;
          setState({
            reconciles: { ...state.reconciles, [latest.sourceId]: latest },
          });
          if (latest.status === 'completed' || latest.status === 'failed') {
            loadHealth({ force: true, silent: true, emitAlertToasts: true });
            deps.onReconcileSettled?.();
          }
        },
        (err: unknown) => {
          if (!disposed && !isAbortError(err)) deps.onActionError?.(errorText(err));
        },
      );
    },
    reconcile: async (sourceId: string) => {
      const normalized = sourceId.trim();
      if (!normalized || disposed) return;
      const existing = state.reconciles[normalized];
      if (
        state.submittingSourceIds[normalized] ||
        (existing && (existing.status === 'queued' || existing.status === 'running'))
      ) {
        return;
      }
      setState({
        submittingSourceIds: { ...state.submittingSourceIds, [normalized]: true },
      });
      try {
        const result = await deps.requestReconcile(normalized);
        if (disposed) return;
        const { [normalized]: _dropped, ...restSubmitting } = state.submittingSourceIds;
        void _dropped;
        setState({
          reconciles: { ...state.reconciles, [normalized]: result },
          submittingSourceIds: restSubmitting,
        });
        if (result.status === 'running') {
          deps.onActionSuccess?.('来源对账正在进行中');
        } else if (result.status === 'queued') {
          deps.onActionSuccess?.('已提交对账请求，等待来源扫描器处理');
        } else if (result.status === 'completed') {
          deps.onActionSuccess?.('来源对账已完成');
          loadHealth({ force: true, silent: true, emitAlertToasts: true });
          deps.onReconcileSettled?.();
        }
      } catch (err: unknown) {
        if (disposed) return;
        const { [normalized]: _dropped, ...restSubmitting } = state.submittingSourceIds;
        void _dropped;
        setState({ submittingSourceIds: restSubmitting });
        if (!isAbortError(err)) deps.onActionError?.(errorText(err));
      }
    },
  };
}
