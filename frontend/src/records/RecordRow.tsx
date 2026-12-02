import { ChevronDown, ChevronRight } from 'lucide-react';
import { AgentIcon } from '../icons';
import { agentName, canAdoptTitle, type RecordItem } from '../rpc';
import {
  formatCompactTime,
  fullTimeTooltip,
  recordIssueSummary,
  recordPrimaryBadge,
  rowDisplayTime,
  type RecordFilter,
} from './messages';
import { RecordDetail } from './RecordDetail';

export function RecordRow({
  item,
  rowKey,
  filter,
  expanded,
  busy,
  onToggleExpand,
  onRetrySync,
  onRebind,
  onRequestAdopt,
  onUnlock,
}: {
  item: RecordItem;
  rowKey: string;
  filter: RecordFilter;
  expanded: boolean;
  busy: boolean;
  onToggleExpand: () => void;
  onRetrySync: (retryId: string) => void;
  onRebind: (id: string) => void;
  onRequestAdopt: (item: RecordItem) => void;
  onUnlock: (id: string) => void;
}) {
  const titleText = item.title || '会话标题尚未生成';
  const badge = recordPrimaryBadge(item);
  const issue = recordIssueSummary(item);
  const displayTime = rowDisplayTime(item, filter);
  const identityLabel =
    item.identityName || (item.kind === 'bot' ? 'Bot 聊天' : item.kind === 'project' ? '项目' : item.kind === 'orca' ? 'Orca' : '');
  const detailsId = `record-detail-${rowKey}`;

  const showRetry = item.syncStatus === 'failed' && (item.canRetry ?? true);
  const showRebind = !showRetry && item.canRebind === true;
  const showAdopt = !showRetry && !showRebind && canAdoptTitle(item);
  const showUnlock = !showRetry && !showRebind && !showAdopt && (item.locked || item.protected);

  function handleMainClick(event: React.MouseEvent<HTMLDivElement>) {
    const target = event.target as HTMLElement | null;
    if (target?.closest('button, a, input')) return;
    onToggleExpand();
  }

  return (
    <article className={`record-item ${expanded ? 'is-expanded' : ''}`}>
      <div className="record-main" onClick={handleMainClick}>
        <div className="record-left">
          <div className="record-title-line">
            <span className="record-title" title={titleText}>
              {titleText}
            </span>
          </div>

          <div className="record-meta tabular">
            <span className="record-agent">
              <span className="record-agent-icon" aria-hidden="true">
                <AgentIcon id={item.agent} size={13} />
              </span>
              <span>{agentName(item.agent)}</span>
            </span>

            {identityLabel && (
              <>
                <span className="record-sep" aria-hidden="true">·</span>
                <span className="record-identity" title={item.identityName || identityLabel}>
                  {identityLabel}
                </span>
              </>
            )}

            {displayTime && (
              <>
                <span className="record-sep" aria-hidden="true">·</span>
                <time dateTime={displayTime} title={fullTimeTooltip(displayTime)}>
                  {formatCompactTime(displayTime)}
                </time>
              </>
            )}
          </div>

          {issue && (
            <div className={`record-issue ${issue.tone === 'warning' ? 'is-warn' : 'is-danger'}`}>
              {issue.text}
            </div>
          )}

          {item.suggestedTitle && (
            <div className="record-suggested" title={item.suggestedTitle}>
              建议标题：{item.suggestedTitle}
            </div>
          )}
        </div>

        <div className="record-right">
          <span className={`pill pill-${badge.tone}`}>{badge.label}</span>

          {showRetry && (
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={busy}
              onClick={() => onRetrySync(item.syncRetryId || item.id)}
            >
              重试同步
            </button>
          )}

          {showRebind && (
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={busy}
              onClick={() => onRebind(item.syncRebindId || item.id)}
            >
              补同步
            </button>
          )}

          {showAdopt && (
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              onClick={() => onRequestAdopt(item)}
            >
              采用新标题
            </button>
          )}

          {showUnlock && (
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              onClick={() => onUnlock(item.id)}
            >
              {item.locked ? '解锁' : '允许命名'}
            </button>
          )}

          <button
            type="button"
            className="icon-btn record-expand-btn"
            aria-expanded={expanded}
            aria-controls={detailsId}
            aria-label={expanded ? '收起详情' : '展开详情'}
            title={expanded ? '收起详情' : '展开详情'}
            onClick={onToggleExpand}
          >
            {expanded ? (
              <ChevronDown size={14} aria-hidden="true" />
            ) : (
              <ChevronRight size={14} aria-hidden="true" />
            )}
          </button>
        </div>
      </div>

      {expanded && <RecordDetail id={detailsId} item={item} />}
    </article>
  );
}
