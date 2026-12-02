import { useState } from 'react';
import { invalidateRecordsRelated } from './lib/cacheKeys';
import { agentName, recordCounts, rpc, type RecordItem } from './rpc';
import type { RecordFilter } from './records/messages';
import { RecordRow } from './records/RecordRow';
import { RecordToolbar } from './records/RecordToolbar';
import { useRecords } from './records/useRecords';
import { ConfirmDialog, StatusNotice, useAction } from './ui';

export type { RecordFilter };

export function Records({
  initialFilter = 'all',
  unread,
  onOpened,
  onChanged,
}: {
  initialFilter?: RecordFilter;
  unread?: number;
  onOpened: (unread: number) => void;
  onChanged: () => void;
}) {
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [confirmItem, setConfirmItem] = useState<RecordItem | null>(null);
  const action = useAction();

  const records = useRecords({
    initialFilter,
    pauseAutoRefresh: Boolean(confirmItem),
    unread,
    onOpened,
  });

  const items = records.data?.items ?? [];
  const counts = records.data?.counts ?? recordCounts(items);
  const hasFilters = records.filter !== 'all' || records.agent !== '' || records.query.trim() !== '';

  function sync(id: string, verb: 'adopt' | 'retry' | 'bind') {
    void action.run(async () => {
      try {
        const result = await rpc<{ accepted: boolean }>(`sync.${verb}`, { id });
        if (!result.accepted) throw new Error('记录状态已更新，请刷新后查看。');
        setConfirmItem(null);
        onChanged();
        if (verb === 'adopt') return '已采用新标题并同步至 Orca';
        return verb === 'bind' ? '已提交补同步至 Orca' : '已重新同步至 Orca';
      } finally {
        invalidateRecordsRelated();
        records.refresh();
      }
    }, { success: 'toast', failure: confirmItem ? 'inline' : 'toast' });
  }

  function unlock(id: string) {
    void action.run(async () => {
      const result = await rpc<{ accepted: boolean }>('records.unlock', { id });
      if (!result.accepted) throw new Error('会话状态已更新，请刷新记录。');
      invalidateRecordsRelated();
      records.refresh();
      onChanged();
      return '已允许后续回合自动命名';
    }, { success: 'toast', failure: 'toast' });
  }

  return (
    <main className="main" aria-busy={records.loading}>
      <RecordToolbar
        filter={records.filter}
        agent={records.agent}
        query={records.query}
        attentionCount={counts.attention}
        loading={records.loading}
        onFilterChange={records.selectFilter}
        onAgentChange={records.selectAgent}
        onQueryChange={records.setQuery}
        onQueryClear={records.clearQuery}
        onRefresh={() => {
          records.refresh();
          onChanged();
        }}
      />

      {records.error && records.data && (
        <div className="records-error-slot">
          <StatusNotice error={records.error} />
        </div>
      )}

      <section className="card">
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
            {items.map((item) => {
              const rowKey = item.sessionKey ?? item.id;
              return (
                <RecordRow
                  key={rowKey}
                  rowKey={rowKey}
                  item={item}
                  filter={records.filter}
                  expanded={expandedId === rowKey}
                  busy={action.busy}
                  onToggleExpand={() => setExpandedId((cur) => (cur === rowKey ? null : rowKey))}
                  onRetrySync={(retryId) => sync(retryId, 'retry')}
                  onRebind={(id) => sync(id, 'bind')}
                  onRequestAdopt={(target) => {
                    action.reset();
                    setConfirmItem(target);
                  }}
                  onUnlock={unlock}
                />
              );
            })}
          </div>
        ) : (
          <div className="records-empty-state">
            <p className="records-empty-text">
              {hasFilters ? '当前筛选条件下没有记录' : '还没有标题处理记录'}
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

      {confirmItem && (
        <ConfirmDialog
          title="覆盖 Orca 中的标题？"
          confirmLabel="确认覆盖"
          busy={action.busy}
          error={action.error}
          onCancel={() => setConfirmItem(null)}
          onConfirm={() => sync(confirmItem.id, 'adopt')}
        >
          <p>
            将 {agentName(confirmItem.agent)} 会话 <code>{confirmItem.sessionId}</code> 的 Orca 标题更新为「
            {confirmItem.title}」。
          </p>
        </ConfirmDialog>
      )}
    </main>
  );
}
