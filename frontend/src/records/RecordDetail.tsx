import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { providerName, type RecordItem } from '../rpc';
import { toast } from '../toast';
import { copyTextToClipboard } from '../ui';
import {
  attemptEffortInfo,
  attemptStatusLabel,
  attemptTierNote,
  decisionText,
  formatAttemptTokens,
  formatCompactTime,
  fullTimeTooltip,
  syncStatusLabel,
} from './messages';

function changeSourceLabel(change: NonNullable<RecordItem['changes']>[number]): string {
  if (change.side === 'orca') return 'Orca 改名';
  if (change.source === 'manual') return '手动改名';
  if (change.source === 'observed') return '外部改名';
  return '自动改名';
}

export function RecordDetail({ id, item }: { id: string; item: RecordItem }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
    };
  }, []);

  async function copySessionId() {
    const ok = await copyTextToClipboard(item.sessionId);
    if (ok) {
      setCopied(true);
      if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 1800);
    } else {
      toast.error('复制失败，请手动选中复制');
    }
  }

  const syncLabel = syncStatusLabel(item.syncStatus);
  const keepNote = item.status === 'kept' ? decisionText(item.reason) : undefined;
  const changes = item.changes ?? [];
  const attempts = item.attempts ?? [];

  return (
    <div id={id} className="record-detail tabular">
      <section className="record-detail-section">
        <h3 className="record-detail-heading">会话信息</h3>
        <dl className="record-info-grid">
          <div className="record-info-row">
            <dt>完整标题</dt>
            <dd className="record-info-title">{item.title || '会话标题尚未生成'}</dd>
          </div>

          <div className="record-info-row">
            <dt>Session ID</dt>
            <dd className="record-session-cell">
              <code className="mono record-session-id">{item.sessionId}</code>
              <button
                type="button"
                className="record-copy-btn"
                aria-label="复制 Session ID"
                onClick={() => void copySessionId()}
              >
                {copied ? <Check size={12} aria-hidden="true" /> : <Copy size={12} aria-hidden="true" />}
                <span>{copied ? '已复制' : '复制'}</span>
              </button>
            </dd>
          </div>

          {syncLabel && (
            <div className="record-info-row">
              <dt>同步状态</dt>
              <dd>{syncLabel}</dd>
            </div>
          )}

          {keepNote && (
            <div className="record-info-row">
              <dt>处理说明</dt>
              <dd>{keepNote}</dd>
            </div>
          )}
        </dl>
      </section>

      {changes.length > 0 && (
        <section className="record-detail-section">
          <h3 className="record-detail-heading">标题变更记录</h3>
          <div className="record-change-list">
            {changes.map((change) => (
              <div className="record-change-row" key={change.id}>
                <span className="record-change-flow">
                  <span className="record-change-from">{change.from || '未命名'}</span>
                  <span className="record-change-arrow" aria-hidden="true">→</span>
                  <span className="record-change-to">{change.title}</span>
                </span>
                <span className="record-change-meta">
                  <span>{changeSourceLabel(change)}</span>
                  {change.at && (
                    <time dateTime={change.at} title={fullTimeTooltip(change.at)}>
                      {formatCompactTime(change.at)}
                    </time>
                  )}
                </span>
              </div>
            ))}
          </div>
        </section>
      )}

      {attempts.length > 0 && (
        <section className="record-detail-section">
          <h3 className="record-detail-heading">模型调用明细</h3>
          <div className="record-attempt-table">
            <div className="record-attempt-head" aria-hidden="true">
              <span>通道与模型</span>
              <span>状态</span>
              <span className="num">Token</span>
              <span className="num">时间</span>
            </div>
            {attempts.map((attempt, index) => {
              const modelLabel = attempt.actualModel || attempt.model || '未知模型';
              const tierNote = attemptTierNote(attempt);
              const effortInfo = attemptEffortInfo(attempt);
              const reqDiff =
                attempt.provider === 'claude' &&
                attempt.actualModel &&
                attempt.model &&
                attempt.actualModel !== attempt.model;

              return (
                <div className="record-attempt-row" key={`${attempt.startedAt ?? 'attempt'}-${index}`}>
                  <div className="record-attempt-model">
                    <span className="record-attempt-provider">{providerName(attempt.provider)}</span>
                    <code className="mono record-attempt-model-id">{modelLabel}</code>
                    {reqDiff && <span className="record-attempt-note">请求 {attempt.model}</span>}
                    {tierNote && <span className="record-attempt-note">{tierNote}</span>}
                    {effortInfo && (
                      <span className={`record-attempt-note ${effortInfo.isFallback ? 'is-warn' : ''}`}>
                        {effortInfo.label}
                      </span>
                    )}
                    {effortInfo?.fallbackReason && (
                      <span className="record-attempt-fallback">{effortInfo.fallbackReason}</span>
                    )}
                  </div>
                  <span
                    className={`record-attempt-status ${
                      attempt.status === 'failed' || attempt.status === 'invalid_response'
                        ? 'is-danger'
                        : ''
                    }`}
                  >
                    {attemptStatusLabel(attempt.status)}
                  </span>
                  <span className="record-attempt-tokens num">{formatAttemptTokens(attempt)}</span>
                  <span className="record-attempt-time num">
                    {attempt.startedAt ? (
                      <time dateTime={attempt.startedAt} title={fullTimeTooltip(attempt.startedAt)}>
                        {formatCompactTime(attempt.startedAt)}
                      </time>
                    ) : (
                      '—'
                    )}
                  </span>
                </div>
              );
            })}
          </div>
        </section>
      )}
    </div>
  );
}
