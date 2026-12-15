import { Layers } from 'lucide-react';
import { AgentIcon } from '../icons';
import { FilterSelect, type FilterSelectOption } from './FilterSelect';
import type { AgentFilter } from './types';

export const agentFilterOptions: FilterSelectOption<AgentFilter>[] = [
  { value: '', label: '全部工具', icon: <Layers size={14} /> },
  { value: 'codex', label: 'Codex', icon: <AgentIcon id="codex" size={14} /> },
  { value: 'claude', label: 'Claude', icon: <AgentIcon id="claude" size={14} /> },
  { value: 'antigravity', label: 'Antigravity', icon: <AgentIcon id="antigravity" size={14} /> },
  { value: 'pi', label: 'Pi', icon: <AgentIcon id="pi" size={14} /> },
];

export function AgentSelect({
  value,
  onChange,
  disabled = false,
}: {
  value: AgentFilter;
  onChange: (next: AgentFilter) => void;
  disabled?: boolean;
}) {
  return (
    <FilterSelect
      options={agentFilterOptions}
      value={value}
      onChange={onChange}
      ariaLabel="按工具筛选"
      listAriaLabel="选择工具"
      disabled={disabled}
    />
  );
}
