import { RefreshCw, Search, X } from 'lucide-react';
import { useRef } from 'react';
import { Segmented } from '../Segmented';
import { AgentSelect } from './AgentSelect';
import { FilterSelect, type FilterSelectOption } from './FilterSelect';
import type { AgentFilter, EntryFilter, RecordFilter, StateFilter } from './types';

const viewTabs: { value: RecordFilter; label: string }[] = [
  { value: 'conversations', label: '对话' },
  { value: 'changes', label: '最近改名' },
  { value: 'attention', label: '需关注' },
  { value: 'locked', label: '已锁定' },
  { value: 'history', label: '历史补采' },
  { value: 'observations', label: '临时观察' },
];

export const entryFilterOptions: FilterSelectOption<EntryFilter>[] = [
  { value: '', label: '全部入口' },
  { value: 'native', label: '原生' },
  { value: 'orca', label: 'Orca' },
  { value: 'bot', label: 'Bot' },
];

export const stateFilterOptions: FilterSelectOption<StateFilter>[] = [
  { value: '', label: '全部状态' },
  { value: 'awaiting_content', label: '待正文' },
  { value: 'discovered', label: '已发现' },
  { value: 'ready', label: '已就绪' },
  { value: 'protected', label: '已保护' },
  { value: 'cancelled', label: '已取消' },
  { value: 'failed', label: '处理失败' },
  { value: 'format_error', label: '格式异常' },
  { value: 'identity_unverified', label: '绑定异常' },
];

export function RecordToolbar({
  view,
  entry,
  agent,
  state,
  query,
  attentionCount,
  loading,
  onViewChange,
  onEntryChange,
  onAgentChange,
  onStateChange,
  onQueryChange,
  onQueryClear,
  onRefresh,
}: {
  view: RecordFilter;
  entry: EntryFilter;
  agent: AgentFilter;
  state: StateFilter;
  query: string;
  attentionCount: number;
  loading: boolean;
  onViewChange: (next: RecordFilter) => void;
  onEntryChange: (next: EntryFilter) => void;
  onAgentChange: (next: AgentFilter) => void;
  onStateChange: (next: StateFilter) => void;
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
    const nextView = target.dataset.segment as RecordFilter | undefined;
    if (nextView) onViewChange(nextView);
    target.focus();
  }

  return (
    <div className="records-toolbar">
      <Segmented
        role="tablist"
        aria-label="记录视图"
        className="segmented records-segmented"
        value={view}
        onKeyDown={handleSegmentKeyDown}
      >
        {viewTabs.map((tab) => {
          const selected = view === tab.value;
          return (
            <button
              key={tab.value}
              type="button"
              role="tab"
              data-segment={tab.value}
              aria-selected={selected}
              tabIndex={selected ? 0 : -1}
              className="seg-btn"
              onClick={() => onViewChange(tab.value)}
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
        <FilterSelect
          options={entryFilterOptions}
          value={entry}
          onChange={onEntryChange}
          ariaLabel="按入口筛选"
          listAriaLabel="选择来源入口"
          menuWidth={144}
        />

        <AgentSelect value={agent} onChange={onAgentChange} />

        <FilterSelect
          options={stateFilterOptions}
          value={state}
          onChange={onStateChange}
          ariaLabel="按状态筛选"
          listAriaLabel="选择会话状态"
          menuWidth={156}
        />

        <div className="records-search">
          <span className="records-search-icon" aria-hidden="true">
            <Search size={14} />
          </span>
          <input
            ref={inputRef}
            type="text"
            className="input records-search-input"
            placeholder="搜索标题或版本…"
            aria-label="搜索会话记录"
            value={query}
            maxLength={256}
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
