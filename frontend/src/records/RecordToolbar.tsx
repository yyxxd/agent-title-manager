import { RefreshCw, Search, X } from 'lucide-react';
import { useRef } from 'react';
import { Segmented } from '../Segmented';
import { AgentSelect } from './AgentSelect';
import type { AgentFilter, RecordFilter } from './messages';

const viewTabs: { value: RecordFilter; label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'changes', label: '最近改名' },
  { value: 'attention', label: '待处理' },
  { value: 'locked', label: '已锁定' },
];

export function RecordToolbar({
  filter,
  agent,
  query,
  attentionCount,
  loading,
  onFilterChange,
  onAgentChange,
  onQueryChange,
  onQueryClear,
  onRefresh,
}: {
  filter: RecordFilter;
  agent: AgentFilter;
  query: string;
  attentionCount: number;
  loading: boolean;
  onFilterChange: (next: RecordFilter) => void;
  onAgentChange: (next: AgentFilter) => void;
  onQueryChange: (next: string) => void;
  onQueryClear: () => void;
  onRefresh: () => void;
}) {
  const inputRef = useRef<HTMLInputElement>(null);

  function handleSegmentKeyDown(event: React.KeyboardEvent<HTMLElement>) {
    const keys = ['ArrowLeft', 'ArrowRight', 'Home', 'End'];
    if (!keys.includes(event.key)) return;
    const buttons = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('[data-segment]')];
    const current = buttons.findIndex((btn) => btn === event.target);
    if (current < 0) return;
    event.preventDefault();
    let targetIndex = current;
    if (event.key === 'ArrowLeft') targetIndex = (current - 1 + buttons.length) % buttons.length;
    else if (event.key === 'ArrowRight') targetIndex = (current + 1) % buttons.length;
    else if (event.key === 'Home') targetIndex = 0;
    else if (event.key === 'End') targetIndex = buttons.length - 1;
    const target = buttons[targetIndex];
    const nextFilter = target.dataset.segment as RecordFilter | undefined;
    if (nextFilter) onFilterChange(nextFilter);
    target.focus();
  }

  return (
    <div className="records-toolbar">
      <Segmented
        role="tablist"
        aria-label="记录视图"
        className="segmented records-segmented"
        value={filter}
        onKeyDown={handleSegmentKeyDown}
      >
        {viewTabs.map((tab) => {
          const selected = filter === tab.value;
          return (
            <button
              key={tab.value}
              type="button"
              role="tab"
              data-segment={tab.value}
              aria-selected={selected}
              tabIndex={selected ? 0 : -1}
              className="seg-btn"
              onClick={() => onFilterChange(tab.value)}
            >
              <span>{tab.label}</span>
              {tab.value === 'attention' && attentionCount > 0 && (
                <span className="records-tab-badge tabular">{attentionCount}</span>
              )}
            </button>
          );
        })}
      </Segmented>

      <div className="records-controls">
        <AgentSelect value={agent} onChange={onAgentChange} />

        <div className="records-search">
          <span className="records-search-icon" aria-hidden="true">
            <Search size={14} />
          </span>
          <input
            ref={inputRef}
            type="text"
            className="input records-search-input"
            placeholder="搜索标题、会话或模型…"
            aria-label="搜索记录"
            value={query}
            maxLength={500}
            onChange={(event) => onQueryChange(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Escape' && query) {
                event.preventDefault();
                onQueryClear();
              }
            }}
          />
          {query && (
            <button
              type="button"
              className="records-search-clear"
              aria-label="清空搜索"
              onClick={() => {
                onQueryClear();
                inputRef.current?.focus();
              }}
            >
              <X size={13} aria-hidden="true" />
            </button>
          )}
        </div>

        <button
          type="button"
          className="icon-btn bordered records-refresh-btn"
          title="刷新记录"
          aria-label="刷新记录"
          disabled={loading}
          onClick={onRefresh}
        >
          <RefreshCw size={14} className={loading ? 'spin' : undefined} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}
