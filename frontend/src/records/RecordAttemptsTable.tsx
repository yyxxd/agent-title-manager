import { providerName, type Attempt } from '../rpc';
import {
  attemptEffortInfo,
  attemptStatusLabel,
  attemptTierNote,
  formatAttemptTokens,
  formatCompactTime,
  fullTimeTooltip,
} from './messages';

export function RecordAttemptsTable({ attempts }: { attempts: Attempt[] }) {
  if (attempts.length === 0) return null;

  return (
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
                  attempt.status === 'failed' || attempt.status === 'invalid_response' ? 'is-danger' : ''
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
  );
}
