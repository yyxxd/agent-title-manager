import { AlertCircle, ChevronDown, ChevronRight, RefreshCw, X } from 'lucide-react';
import { useState } from 'react';
import { AgentIcon } from '../icons';
import { agentName } from '../rpc';
import {
  entryLabel,
  formatCompactTimeMs,
  fullTimeMsTooltip,
  reconcileStatusInfo,
  registryReasonText,
  sourceHealthInfo,
} from './sessionMessages';
import type { SourceAlertItem } from './sourceAlerts';
import type { SessionReconcile, SessionSourceHealth } from './types';

export function buildSourceDisplayNames(sources: SessionSourceHealth[]): Map<string, string> {
  const counts = new Map<string, number>();
  for (const s of sources) {
    const key = `${s.agent}\0${s.entry}`;
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const seen = new Map<string, number>();
  const labels = new Map<string, string>();
  for (const s of sources) {
    const key = `${s.agent}\0${s.entry}`;
    const base = `${agentName(s.agent)} · ${entryLabel(s.entry)}`;
    if ((counts.get(key) ?? 0) > 1) {
      const idx = (seen.get(key) ?? 0) + 1;
      seen.set(key, idx);
      labels.set(s.sourceId, `${base} #${idx}`);
    } else {
      labels.set(s.sourceId, base);
    }
  }
  return labels;
}

export function SourceHealthBar({
  sources,
  loading,
  error,
  visibleAlerts,
  reconciles,
  submittingSourceIds,
  selectedSourceId,
  onSelectSource,
  onReconcile,
  onCheckReconcileStatus,
  onDismissAlert,
  onRetryHealth,
}: {
  sources: SessionSourceHealth[];
  loading: boolean;
  error?: string;
  visibleAlerts: SourceAlertItem[];
  reconciles: Record<string, SessionReconcile>;
  submittingSourceIds: Record<string, boolean>;
  selectedSourceId: string;
  onSelectSource: (sourceId: string) => void;
  onReconcile: (sourceId: string) => void;
  onCheckReconcileStatus: (sourceId: string) => void;
  onDismissAlert: (dedupeKey: string) => void;
  onRetryHealth: () => void;
}) {
  const [userExpanded, setUserExpanded] = useState<boolean | null>(null);
  const displayNames = buildSourceDisplayNames(sources);
  const alertCount = sources.filter((s) => s.status === 'alert').length;
  const degradedCount = sources.filter((s) => s.status === 'degraded').length;
  const disabledCount = sources.filter((s) => s.status === 'disabled').length;
  const activeReconcileCount = Object.values(reconciles).filter(
    (r) => r.status === 'queued' || r.status === 'running',
  ).length;
  const totalPending = sources.reduce((sum, s) => sum + (s.pending > 0 ? s.pending : 0), 0);
  const expanded = userExpanded ?? (alertCount > 0 || degradedCount > 0 || activeReconcileCount > 0 || Boolean(error));

  return (
    <>
      {visibleAlerts.length > 0 && (
        <div className="source-alert-stack">
          {visibleAlerts.map((alert) => {
            const rec = reconciles[alert.sourceId];
            const active = rec && (rec.status === 'queued' || rec.status === 'running');
            const submitting = Boolean(submittingSourceIds[alert.sourceId]);
            return (
              <div className="notice-banner error" role="alert" key={alert.dedupeKey}>
                <span className="notice-banner-left">
                  <AlertCircle size={15} aria-hidden="true" />
                  <span>
                    {agentName(alert.agent)}（{entryLabel(alert.entry)}）：{alert.reasonText}
                  </span>
                </span>
                <div className="notice-banner-actions">
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={submitting || active}
                    onClick={() => onReconcile(alert.sourceId)}
                  >
                    {active ? reconcileStatusInfo(rec.status).label : '立即对账'}
                  </button>
                  <button
                    type="button"
                    className="notice-banner-dismiss"
                    aria-label="关闭告警提示"
                    title="关闭告警提示"
                    onClick={() => onDismissAlert(alert.dedupeKey)}
                  >
                    <X size={14} aria-hidden="true" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {(sources.length > 0 || error) && (
        <section className="card source-health-card">
          <div className="card-header source-health-header">
            <button
              type="button"
              className="source-health-toggle"
              aria-expanded={expanded}
              onClick={() => setUserExpanded(!expanded)}
            >
              {expanded ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
              <span className="card-title">来源健康</span>
              <span className="card-sub tabular">
                {sources.length} 个来源
                {alertCount > 0 ? ` · ${alertCount} 个告警` : degradedCount > 0 ? ` · ${degradedCount} 个重试中` : ''}
                {disabledCount > 0 ? ` · ${disabledCount} 个已停用` : ''}
                {totalPending > 0 ? ` · 待处理 ${totalPending}` : ''}
              </span>
            </button>

            <div className="view-actions">
              {activeReconcileCount > 0 && (
                <span className="pill pill-accent tabular">对账进行中 {activeReconcileCount}</span>
              )}
              <button
                type="button"
                className="icon-btn"
                title="刷新来源状态"
                aria-label="刷新来源状态"
                disabled={loading}
                onClick={onRetryHealth}
              >
                <RefreshCw size={13} className={loading ? 'spin' : undefined} aria-hidden="true" />
              </button>
            </div>
          </div>

          {expanded && (
            error && sources.length === 0 ? (
              <div className="empty-inline">
                <span>{error}</span>
                <button type="button" className="btn btn-sm" onClick={onRetryHealth}>
                  重试
                </button>
              </div>
            ) : (
              <div className="source-health-list">
                {sources.map((source) => {
                  const health = sourceHealthInfo(source.status);
                  const reasonText = registryReasonText(source.reason);
                  const rec = reconciles[source.sourceId];
                  const recInfo = rec ? reconcileStatusInfo(rec.status) : null;
                  const recActive = Boolean(rec && (rec.status === 'queued' || rec.status === 'running'));
                  const recReason = rec?.status === 'failed' ? registryReasonText(rec.reason) : undefined;
                  const isDisabled = source.status === 'disabled';
                  const submitting = Boolean(submittingSourceIds[source.sourceId]);
                  const isFiltered = selectedSourceId === source.sourceId;
                  const label = displayNames.get(source.sourceId) ?? `${agentName(source.agent)} · ${entryLabel(source.entry)}`;

                  return (
                    <div className="source-health-row" key={source.sourceId}>
                      <div className="source-health-info">
                        <div className="source-health-title-line">
                          <span className="record-agent-icon" aria-hidden="true">
                            <AgentIcon id={source.agent} size={14} />
                          </span>
                          <span className="source-health-name">{label}</span>
                          <span className={`pill pill-${health.tone}`}>{health.label}</span>
                          {rec && recInfo && (
                            <span className={`pill pill-${recInfo.tone}`}>
                              对账：{recInfo.label}
                            </span>
                          )}
                        </div>

                        <div className="source-health-meta tabular">
                          {source.pending > 0 && (
                            <span>
                              待处理 {source.pending}
                              {source.oldestPendingAt > 0 && `（最早 ${formatCompactTimeMs(source.oldestPendingAt)}）`}
                            </span>
                          )}
                          {source.consecutiveFailures > 0 && (
                            <span className="is-warn-text">连续失败 {source.consecutiveFailures} 次</span>
                          )}
                          {isDisabled && !reasonText && <span>来源已停用，暂停后台扫描</span>}
                          {reasonText && <span>{reasonText}</span>}
                          {recReason && <span className="is-danger-text">{recReason}</span>}
                          {source.nextRetryAt > 0 && (source.status === 'degraded' || source.status === 'alert') && (
                            <time
                              dateTime={new Date(source.nextRetryAt).toISOString()}
                              title={fullTimeMsTooltip(source.nextRetryAt)}
                            >
                              下次重试 {formatCompactTimeMs(source.nextRetryAt)}
                            </time>
                          )}
                          {source.lastSuccessAt > 0 && source.status === 'healthy' && (
                            <time
                              dateTime={new Date(source.lastSuccessAt).toISOString()}
                              title={fullTimeMsTooltip(source.lastSuccessAt)}
                            >
                              上次完成 {formatCompactTimeMs(source.lastSuccessAt)}
                            </time>
                          )}
                        </div>
                      </div>

                      <div className="source-health-actions">
                        <button
                          type="button"
                          className={`btn btn-sm ${isFiltered ? 'btn-primary' : ''}`}
                          aria-pressed={isFiltered}
                          onClick={() => onSelectSource(isFiltered ? '' : source.sourceId)}
                        >
                          {isFiltered ? '已筛选' : '筛选'}
                        </button>
                        {recActive && (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => onCheckReconcileStatus(source.sourceId)}
                          >
                            查进度
                          </button>
                        )}
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={isDisabled || submitting || recActive}
                          title={isDisabled ? '来源已停用' : undefined}
                          onClick={() => onReconcile(source.sourceId)}
                        >
                          {recActive ? recInfo?.label : '对账'}
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            )
          )}
        </section>
      )}
    </>
  );
}
