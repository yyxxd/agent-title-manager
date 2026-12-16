import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { errorText, isAbortError, rpc } from '../rpc';
import { toast } from '../toast';
import { copyTextToClipboard } from '../ui';
import { formatCompactTime, fullTimeTooltip } from './messages';
import { RecordAttemptsTable } from './RecordAttemptsTable';
import { RecordBindingsList } from './RecordBindingsList';
import { recoveryStatusBadge, recoveryStatusLabel } from './recoveryMessages';
import { changeSourceLabel } from './sessionLabels';
import {
  entryLabel,
  formatCompactTimeMs,
  fullTimeMsTooltip,
  isOrcaOnlySynced,
  namingStatusLabel,
  nativeStatusInfo,
  orcaStatusInfo,
  protectionText,
  registryReasonText,
  resolveLegacyCodeText,
  sessionDetailTitleRows,
  sessionStateLabel,
} from './sessionMessages';
import type { SessionDetailResponse, SessionRecord } from './types';

export function RecordDetail({
  id,
  sessionKey,
  fallbackSession,
  refreshTick = 0,
  fetchDetail,
  onSessionLoaded,
}: {
  id: string;
  sessionKey: string;
  fallbackSession: SessionRecord;
  refreshTick?: number;
  fetchDetail?: (key: string, signal: AbortSignal) => Promise<SessionDetailResponse>;
  onSessionLoaded?: (session: SessionRecord) => void;
}) {
  const [detail, setDetail] = useState<SessionDetailResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | undefined>();
  const [retrySeq, setRetrySeq] = useState(0);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const timerRef = useRef<number | undefined>(undefined);
  const fetchDetailRef = useRef(fetchDetail);
  fetchDetailRef.current = fetchDetail;
  const onSessionLoadedRef = useRef(onSessionLoaded);
  onSessionLoadedRef.current = onSessionLoaded;

  useEffect(() => {
    return () => {
      if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
    };
  }, []);

  useEffect(() => {
    setDetail(null);
    setError(undefined);
  }, [sessionKey]);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError(undefined);
    const loader =
      fetchDetailRef.current ??
      ((key: string, signal: AbortSignal) =>
        rpc<SessionDetailResponse>('records.sessions.detail', { sessionKey: key }, { signal }));

    loader(sessionKey, controller.signal).then(
      (res) => {
        if (controller.signal.aborted) return;
        setDetail(res);
        setLoading(false);
        onSessionLoadedRef.current?.(res.session);
      },
      (err: unknown) => {
        if (controller.signal.aborted || isAbortError(err)) return;
        setError(errorText(err));
        setLoading(false);
      },
    );
    return () => {
      controller.abort();
    };
  }, [sessionKey, refreshTick, retrySeq]);

  async function copyId(value: string) {
    const ok = await copyTextToClipboard(value);
    if (ok) {
      setCopiedId(value);
      if (timerRef.current !== undefined) window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopiedId(null), 1800);
    } else {
      toast.error('复制失败，请手动选中复制');
    }
  }

  const session = detail?.session ?? fallbackSession;
  const bindings = detail?.bindings ?? [];
  const changes = detail?.changes ?? [];
  const attempts = detail?.attempts ?? session.attempts ?? [];
  const reasonNote = session.reason !== 'legacy_unverified' ? registryReasonText(session.reason) : undefined;
  const inboxNote = resolveLegacyCodeText(session.inboxReason);
  const protText = protectionText(session);
  const namingLabel = namingStatusLabel(session.namingStatus);
  const namingNote = resolveLegacyCodeText(session.namingReason);
  const nativeInfo = nativeStatusInfo(session.nativeStatus);
  const orcaInfo = orcaStatusInfo(session.orcaStatus);
  const recLabel = recoveryStatusLabel(session.recoveryStatus, session.agent);
  const recBadge = recoveryStatusBadge(session);
  const titleRows = sessionDetailTitleRows(session);
  const stateDisplay =
    !session.locked && !session.protection && session.state === 'ready'
      ? isOrcaOnlySynced(session)
        ? '原生未同步'
        : recBadge && session.recoveryStatus !== 'completed'
          ? recBadge.label
          : sessionStateLabel(session.state)
      : sessionStateLabel(session.state);
  const eligibilityText = protText ? `${protText} · ${namingLabel}` : namingLabel;
  const firstSeenText = formatCompactTimeMs(session.firstSeenAt);
  const lastSeenText = formatCompactTimeMs(session.lastSeenAt);

  return (
    <div id={id} className="record-detail tabular">
      <section className="record-detail-section">
        <h3 className="record-detail-heading">会话与分端状态</h3>
        <dl className="record-info-grid">
          {titleRows.map((row) => (
            <div className="record-info-row" key={row.label}>
              <dt>{row.label}</dt>
              <dd className={row.isTitle ? 'record-info-title' : row.isMuted ? 'record-info-muted' : undefined}>
                {row.value}
              </dd>
            </div>
          ))}

          {session.suggestedTitle && (
            <div className="record-info-row">
              <dt>建议标题</dt>
              <dd>{session.suggestedTitle}</dd>
            </div>
          )}

          {session.sessionId && (
            <div className="record-info-row">
              <dt>Session ID</dt>
              <dd className="record-session-cell">
                <code className="mono record-session-id">{session.sessionId}</code>
                <button
                  type="button"
                  className="record-copy-btn"
                  aria-label="复制 Session ID"
                  onClick={() => void copyId(session.sessionId!)}
                >
                  {copiedId === session.sessionId ? (
                    <Check size={12} aria-hidden="true" />
                  ) : (
                    <Copy size={12} aria-hidden="true" />
                  )}
                  <span>{copiedId === session.sessionId ? '已复制' : '复制'}</span>
                </button>
              </dd>
            </div>
          )}

          <div className="record-info-row">
            <dt>入口与状态</dt>
            <dd>
              {entryLabel(session.entry)} · {stateDisplay}
              {reasonNote ? `（${reasonNote}）` : ''}
            </dd>
          </div>

          <div className="record-info-row">
            <dt>标题资格</dt>
            <dd>
              {eligibilityText}
              {namingNote ? `（${namingNote}）` : ''}
            </dd>
          </div>

          {inboxNote && (
            <div className="record-info-row">
              <dt>处理说明</dt>
              <dd>{inboxNote}</dd>
            </div>
          )}

          <div className="record-info-row">
            <dt>原生端</dt>
            <dd>
              <span className={`record-side-tag is-${nativeInfo.tone}`}>{nativeInfo.label}</span>
            </dd>
          </div>

          <div className="record-info-row">
            <dt>Orca 端</dt>
            <dd>
              <span className={`record-side-tag is-${orcaInfo.tone}`}>{orcaInfo.label}</span>
            </dd>
          </div>

          {recLabel && (
            <div className="record-info-row">
              <dt>恢复状态</dt>
              <dd>
                {recLabel}
                {recBadge?.summary ? `（${recBadge.summary}）` : ''}
              </dd>
            </div>
          )}

          <div className="record-info-row">
            <dt>核验状态</dt>
            <dd>
              {session.verified ? '已核验' : '未核验'}
              {session.generation > 0 ? ` · 第 ${session.generation} 代` : ''}
              {session.historical ? ' · 历史扫描' : ''}
            </dd>
          </div>

          {(firstSeenText || lastSeenText) && (
            <div className="record-info-row">
              <dt>记录时间</dt>
              <dd className="record-time-range">
                {firstSeenText && (
                  <time
                    dateTime={new Date(session.firstSeenAt).toISOString()}
                    title={fullTimeMsTooltip(session.firstSeenAt)}
                  >
                    首次 {firstSeenText}
                  </time>
                )}
                {firstSeenText && lastSeenText && <span> · </span>}
                {lastSeenText && (
                  <time
                    dateTime={new Date(session.lastSeenAt).toISOString()}
                    title={fullTimeMsTooltip(session.lastSeenAt)}
                  >
                    最近 {lastSeenText}
                  </time>
                )}
              </dd>
            </div>
          )}
        </dl>
      </section>

      {error && (
        <div className="record-detail-status">
          <span className="is-danger-text">{error}</span>
          <button type="button" className="btn btn-sm" onClick={() => setRetrySeq((n) => n + 1)}>
            重试加载详情
          </button>
        </div>
      )}

      {loading && !detail && !error && (
        <div className="record-detail-loading">正在读取绑定与变更详情…</div>
      )}

      <RecordBindingsList bindings={bindings} copiedId={copiedId} onCopy={(value) => void copyId(value)} />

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

      <RecordAttemptsTable attempts={attempts} />
    </div>
  );
}
