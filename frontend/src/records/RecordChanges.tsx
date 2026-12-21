import { formatCompactTime, fullTimeTooltip } from './messages';
import { changeSourceLabel } from './sessionLabels';
import type { SessionChange } from './types';

export function RecordChanges({ changes }: { changes: SessionChange[] }) {
  if (!changes.length) return null;
  return (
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
  );
}
