import { ChevronDown, ChevronRight } from 'lucide-react';
import { useEffect, useId, useState } from 'react';
import { AgentIcon } from '../icons';
import { agentName } from '../rpc';
import { RecordDetail } from './RecordDetail';
import {
  entryLabel,
  formatCompactTimeMs,
  fullTimeMsTooltip,
  nativeStatusInfo,
  orcaStatusInfo,
  sessionAuthorizedActions,
  sessionIssueSummary,
  sessionPrimaryBadge,
  sessionTitleDisplay,
  type SessionQuickAction,
} from './sessionMessages';
import type { SessionRecord } from './types';

export function RecordRow({
  item,
  expanded,
  busy,
  detailRefreshTick = 0,
  onToggleExpand,
  onQuickAction,
}: {
  item: SessionRecord;
  expanded: boolean;
  busy: boolean;
  detailRefreshTick?: number;
  onToggleExpand: () => void;
  onQuickAction: (action: SessionQuickAction, item: SessionRecord) => void;
}) {
  const detailsId = useId();
  const [detailSession, setDetailSession] = useState<SessionRecord | null>(null);

  useEffect(() => {
    setDetailSession(null);
  }, [item, expanded]);

  const activeItem = detailSession ?? item;
  const titleDisplay = sessionTitleDisplay(activeItem);
  const badge = sessionPrimaryBadge(activeItem);
  const issue = sessionIssueSummary(activeItem);
  const actions = sessionAuthorizedActions(activeItem);
  const displayTimeMs = activeItem.lastSeenAt > 0 ? activeItem.lastSeenAt : activeItem.firstSeenAt;
  const nativeInfo = nativeStatusInfo(activeItem.nativeStatus);
  const orcaInfo = orcaStatusInfo(activeItem.orcaStatus);
  const showSides = activeItem.nativeStatus !== 'unobserved' || activeItem.orcaStatus !== 'unobserved';
  const entryText = entryLabel(activeItem.entry);
  const identityLabel =
    activeItem.identityName ||
    (activeItem.kind === 'bot' ? 'Bot 聊天' : activeItem.kind === 'project' ? '项目' : '');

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
            {titleDisplay.originTag && <span className="record-title-origin">{titleDisplay.originTag}</span>}
            <span className={`record-title ${titleDisplay.hasTitle ? '' : 'is-untitled'}`} title={titleDisplay.headline}>
              {titleDisplay.headline}
            </span>
          </div>
          {titleDisplay.nativeSubline && (
            <div className="record-alt-title" title={titleDisplay.nativeSubline}>
              {titleDisplay.nativeSubline}
            </div>
          )}

          <div className="record-meta tabular">
            <span className="record-agent">
              <span className="record-agent-icon" aria-hidden="true">
                <AgentIcon id={activeItem.agent} size={13} />
              </span>
              <span>{agentName(activeItem.agent)}</span>
            </span>

            <span className="record-sep" aria-hidden="true">·</span>
            <span>{entryText}</span>

            {identityLabel && identityLabel !== entryText && (
              <>
                <span className="record-sep" aria-hidden="true">·</span>
                <span className="record-identity" title={identityLabel}>
                  {identityLabel}
                </span>
              </>
            )}

            {displayTimeMs > 0 && (
              <>
                <span className="record-sep" aria-hidden="true">·</span>
                <time
                  dateTime={new Date(displayTimeMs).toISOString()}
                  title={fullTimeMsTooltip(displayTimeMs)}
                >
                  {formatCompactTimeMs(displayTimeMs)}
                </time>
              </>
            )}

            {showSides && (
              <>
                <span className="record-sep" aria-hidden="true">·</span>
                {!(activeItem.nativeStatus === 'not_synced' && badge.label === '原生未同步') && (
                  <span className={`record-side-tag is-${nativeInfo.tone}`}>原生 {nativeInfo.label}</span>
                )}
                <span className={`record-side-tag is-${orcaInfo.tone}`}>Orca {orcaInfo.label}</span>
              </>
            )}
          </div>

          {issue && (
            <div
              className={`record-issue ${
                issue.tone === 'danger' ? 'is-danger' : issue.tone === 'warning' ? 'is-warn' : 'is-muted'
              }`}
            >
              {issue.text}
            </div>
          )}

          {activeItem.suggestedTitle && (
            <div className="record-suggested" title={activeItem.suggestedTitle}>
              建议标题：{activeItem.suggestedTitle}
            </div>
          )}
        </div>

        <div className="record-right">
          <span className={`pill pill-${badge.tone}`}>{badge.label}</span>

          {actions.map((action) => (
            <button
              key={action.kind}
              type="button"
              className={`btn btn-sm ${action.primary ? 'btn-primary' : ''}`}
              title={action.title}
              disabled={busy || action.disabled}
              onClick={() => {
                if (!action.disabled) onQuickAction(action, activeItem);
              }}
            >
              {action.label}
            </button>
          ))}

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

      {expanded && (
        <RecordDetail
          id={detailsId}
          sessionKey={item.sessionKey}
          fallbackSession={item}
          refreshTick={detailRefreshTick}
          onSessionLoaded={setDetailSession}
        />
      )}
    </article>
  );
}
