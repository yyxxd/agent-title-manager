import { useCallback, useEffect, useState } from 'react';
import { invalidateRecordsRelated } from './lib/cacheKeys';
import { RecordRow } from './records/RecordRow';
import { RecordToolbar } from './records/RecordToolbar';
import type { SessionQuickAction } from './records/sessionMessages';
import { buildSourceDisplayNames, SourceHealthBar } from './records/SourceHealthBar';
import type { RecordFilter, SessionRecord } from './records/types';
import { useRecords } from './records/useRecords';
import { useSourceHealth } from './records/useSourceHealth';
import { agentName, num, rpc } from './rpc';
import { ConfirmDialog, StatusNotice, useAction } from './ui';

export type { RecordFilter };

export function Records({
  initialFilter = 'conversations',
  unread,
  onOpened,
  onChanged,
}: {
  initialFilter?: RecordFilter;
  unread?: number;
  onOpened: (unread: number) => void;
  onChanged: () => void;
}) {
  const [expandedKey, setExpandedKey] = useState<string | null>(null);
  const [confirmState, setConfirmState] = useState<{ item: SessionRecord; eventId: string } | null>(null);
  const [detailRefreshTick, setDetailRefreshTick] = useState(0);
  const action = useAction();

  const records = useRecords({
    initialFilter,
    pauseAutoRefresh: Boolean(confirmState),
    unread,
    onOpened,
  });

  const handleReconcileSettled = useCallback(() => {
    invalidateRecordsRelated();
    records.refresh();
    setDetailRefreshTick((n) => n + 1);
    onChanged();
  }, [onChanged, records]);

  const sources = useSourceHealth({ onReconcileSettled: handleReconcileSettled });

  useEffect(() => {
    const events = window.wails?.Events;
    if (!events) return;
    const bumpDetail = () => setDetailRefreshTick((n) => n + 1);
    const stopChanged = events.On('records:changed', bumpDetail);
    const stopNames = events.On('records:names-updated', bumpDetail);
    return () => {
      stopChanged?.();
      stopNames?.();
    };
  }, []);

  const items = records.data?.items ?? [];
  const total = records.data?.total ?? items.length;
  const hasFilters =
    records.view !== 'conversations' ||
    records.entry !== '' ||
    records.agent !== '' ||
    records.state !== '' ||
    records.sourceId !== '' ||
    records.query.trim() !== '';

  const sourceDisplayNames = buildSourceDisplayNames(sources.sources);
  const selectedSourceLabel = records.sourceId
    ? sourceDisplayNames.get(records.sourceId) ?? '指定来源'
    : '';

  function sync(eventId: string, verb: 'adopt' | 'retry' | 'bind') {
    const targetId = eventId.trim();
    if (!targetId) return;
    void action.run(async () => {
      try {
        const result = await rpc<{ accepted: boolean }>(`sync.${verb}`, { id: targetId });
        if (!result.accepted) throw new Error('记录状态已更新，请刷新后查看。');
        setConfirmState(null);
        onChanged();
        if (verb === 'adopt') return '已提交采用新标题，等待同步至 Orca';
        return verb === 'bind' ? '已提交补同步至 Orca' : '已提交重试同步，等待同步至 Orca';
      } finally {
        invalidateRecordsRelated();
        records.refresh();
        setDetailRefreshTick((n) => n + 1);
      }
    }, { success: 'toast', failure: confirmState ? 'inline' : 'toast' });
  }

  function unlock(eventId: string) {
    const targetId = eventId.trim();
    if (!targetId) return;
    void action.run(async () => {
      const result = await rpc<{ accepted: boolean }>('records.unlock', { id: targetId });
      if (!result.accepted) throw new Error('会话状态已更新，请刷新记录。');
      invalidateRecordsRelated();
      records.refresh();
      setDetailRefreshTick((n) => n + 1);
      onChanged();
      return '已允许后续回合自动命名';
    }, { success: 'toast', failure: 'toast' });
  }

  function handleQuickAction(quick: SessionQuickAction, item: SessionRecord) {
    const eventId = quick.eventId.trim();
    if (quick.disabled || !eventId) return;
    if (quick.kind === 'retry') {
      sync(eventId, 'retry');
    } else if (quick.kind === 'rebind') {
      sync(eventId, 'bind');
    } else if (quick.kind === 'adopt') {
      action.reset();
      setConfirmState({ item, eventId });
    } else if (quick.kind === 'unlock') {
      unlock(eventId);
    }
  }

  return (
    <main className="main" aria-busy={records.loading}>
      <RecordToolbar
        view={records.view}
        entry={records.entry}
        agent={records.agent}
        state={records.state}
        query={records.query}
        attentionCount={records.attentionCount}
        loading={records.loading}
        onViewChange={records.selectView}
        onEntryChange={records.selectEntry}
        onAgentChange={records.selectAgent}
        onStateChange={records.selectState}
        onQueryChange={records.setQuery}
        onQueryClear={records.clearQuery}
        onRefresh={() => {
          records.refresh();
          sources.refresh();
          setDetailRefreshTick((n) => n + 1);
          onChanged();
        }}
      />

      <SourceHealthBar
        sources={sources.sources}
        loading={sources.loading}
        error={sources.error}
        visibleAlerts={sources.visibleAlerts}
        reconciles={sources.reconciles}
        submittingSourceIds={sources.submittingSourceIds}
        selectedSourceId={records.sourceId}
        onSelectSource={records.selectSourceId}
        onReconcile={(sourceId) => void sources.reconcile(sourceId)}
        onCheckReconcileStatus={sources.checkReconcileStatus}
        onDismissAlert={sources.dismissAlert}
        onRetryHealth={sources.refresh}
      />

      {records.error && records.data && (
        <div className="records-error-slot">
          <StatusNotice error={records.error} />
        </div>
      )}

      <section className="card">
        {(records.sourceId || records.data) && (
          <div className="card-header records-list-header">
            <div className="records-list-summary">
              <h2 className="card-title">会话记录</h2>
              {records.data && <span className="card-sub tabular">共 {num(total)} 条</span>}
            </div>
            {records.sourceId && (
              <div className="records-source-filter">
                <span className="pill pill-accent">来源：{selectedSourceLabel}</span>
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => records.selectSourceId('')}
                >
                  清除来源筛选
                </button>
              </div>
            )}
          </div>
        )}

        {records.hasUpdates && (
          <div className="records-update-bar" role="status">
            <span>有新记录更新</span>
            <button type="button" className="records-update-action" onClick={records.refresh}>
              刷新
            </button>
          </div>
        )}

        {records.initialLoading ? (
          <div className="records-skeleton" aria-label="正在加载处理记录">
            {[0, 1, 2, 3].map((row) => (
              <div className="records-skeleton-row" key={row}>
                <div className="records-skeleton-lines">
                  <div className="records-skeleton-bar title" />
                  <div className="records-skeleton-bar meta" />
                </div>
                <div className="records-skeleton-bar pill" />
              </div>
            ))}
          </div>
        ) : records.error && !records.data ? (
          <div className="records-empty-state" role="alert">
            <p className="records-empty-text">{records.error}</p>
            <button type="button" className="btn btn-sm" onClick={records.refresh}>
              重新加载
            </button>
          </div>
        ) : items.length > 0 ? (
          <div className={`record-list ${records.loading ? 'is-updating' : ''}`}>
            {items.map((item) => (
              <RecordRow
                key={`${item.sessionKey}:${item.generation}`}
                item={item}
                expanded={expandedKey === item.sessionKey}
                busy={action.busy}
                detailRefreshTick={detailRefreshTick}
                onToggleExpand={() =>
                  setExpandedKey((cur) => (cur === item.sessionKey ? null : item.sessionKey))
                }
                onQuickAction={handleQuickAction}
              />
            ))}
          </div>
        ) : (
          <div className="records-empty-state">
            <p className="records-empty-text">
              {hasFilters ? '当前筛选条件下没有记录' : '还没有会话记录'}
            </p>
            {hasFilters && (
              <button type="button" className="btn btn-sm" onClick={records.resetFilters}>
                重置筛选
              </button>
            )}
          </div>
        )}

        {(records.hasPrev || records.hasNext) && (
          <div className="card-footer">
            <span className="card-sub tabular">第 {records.page} 页</span>
            <div className="view-actions">
              <button
                type="button"
                className="btn btn-sm"
                disabled={!records.hasPrev || records.loading}
                onClick={records.prevPage}
              >
                上一页
              </button>
              <button
                type="button"
                className="btn btn-sm"
                disabled={!records.hasNext || records.loading}
                onClick={records.nextPage}
              >
                下一页
              </button>
            </div>
          </div>
        )}
      </section>

      {confirmState && confirmState.eventId && (
        <ConfirmDialog
          title="覆盖 Orca 中的标题？"
          confirmLabel="确认覆盖"
          busy={action.busy}
          error={action.error}
          onCancel={() => setConfirmState(null)}
          onConfirm={() => sync(confirmState.eventId, 'adopt')}
        >
          <p>
            将 {agentName(confirmState.item.agent)} 会话的 Orca 标题更新为「{confirmState.item.title}」。
          </p>
        </ConfirmDialog>
      )}
    </main>
  );
}
