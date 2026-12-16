import { Check, Copy } from 'lucide-react';
import { formatCompactTimeMs, fullTimeMsTooltip } from './sessionMessages';
import type { SessionBinding } from './types';

export function RecordBindingsList({
  bindings,
  copiedId,
  onCopy,
}: {
  bindings: SessionBinding[];
  copiedId: string | null;
  onCopy: (value: string) => void;
}) {
  if (bindings.length === 0) return null;

  return (
    <section className="record-detail-section">
      <h3 className="record-detail-heading">绑定代次</h3>
      <div className="record-binding-list">
        {bindings.map((binding) => {
          const active = binding.endedAt === null;
          const startText = formatCompactTimeMs(binding.startedAt);
          const endText = binding.endedAt != null ? formatCompactTimeMs(binding.endedAt) : '';
          return (
            <div className="record-binding-row" key={`${binding.generation}-${binding.nativeId}`}>
              <div className="record-binding-main">
                <span className="record-binding-gen">第 {binding.generation} 代</span>
                <span className={`pill ${active ? 'pill-success' : 'pill-neutral'}`}>
                  {active ? '当前生效' : '已结束'}
                </span>
                <code className="mono record-session-id">{binding.nativeId}</code>
                <button
                  type="button"
                  className="record-copy-btn"
                  aria-label={`复制第 ${binding.generation} 代会话标识`}
                  onClick={() => onCopy(binding.nativeId)}
                >
                  {copiedId === binding.nativeId ? (
                    <Check size={12} aria-hidden="true" />
                  ) : (
                    <Copy size={12} aria-hidden="true" />
                  )}
                  <span>{copiedId === binding.nativeId ? '已复制' : '复制'}</span>
                </button>
              </div>
              {(startText || endText) && (
                <span className="record-change-meta">
                  {startText && (
                    <time
                      dateTime={new Date(binding.startedAt).toISOString()}
                      title={fullTimeMsTooltip(binding.startedAt)}
                    >
                      {startText}
                    </time>
                  )}
                  {endText && binding.endedAt != null && (
                    <>
                      <span aria-hidden="true">→</span>
                      <time
                        dateTime={new Date(binding.endedAt).toISOString()}
                        title={fullTimeMsTooltip(binding.endedAt)}
                      >
                        {endText}
                      </time>
                    </>
                  )}
                </span>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}
