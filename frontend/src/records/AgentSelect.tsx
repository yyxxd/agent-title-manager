import { Check, ChevronDown, Layers } from 'lucide-react';
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { AgentIcon } from '../icons';
import type { AgentFilter } from './messages';

type AgentOption = {
  value: AgentFilter;
  label: string;
};

export const agentFilterOptions: AgentOption[] = [
  { value: '', label: '全部工具' },
  { value: 'codex', label: 'Codex' },
  { value: 'claude', label: 'Claude' },
  { value: 'antigravity', label: 'Antigravity' },
  { value: 'pi', label: 'Pi' },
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
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [alignRight, setAlignRight] = useState(true);
  const wrapRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listboxId = useId();

  const selectedIndex = Math.max(
    0,
    agentFilterOptions.findIndex((item) => item.value === value),
  );
  const current = agentFilterOptions[selectedIndex];

  useLayoutEffect(() => {
    if (!open || !triggerRef.current) return;
    const rect = triggerRef.current.getBoundingClientRect();
    const menuWidth = 176;
    const spaceOnLeft = rect.right;
    const spaceOnRight = window.innerWidth - rect.left;
    setAlignRight(spaceOnLeft >= menuWidth || spaceOnLeft >= spaceOnRight);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        setOpen(false);
        triggerRef.current?.focus({ preventScroll: true });
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [open]);

  useEffect(() => {
    if (open) {
      listRef.current?.focus({ preventScroll: true });
    }
  }, [open]);

  function openMenu(initialIndex = selectedIndex) {
    if (disabled) return;
    setActiveIndex(initialIndex);
    setOpen(true);
  }

  function commitSelection(index: number) {
    const option = agentFilterOptions[index];
    if (!option) return;
    onChange(option.value);
    setOpen(false);
    triggerRef.current?.focus({ preventScroll: true });
  }

  function handleTriggerKeyDown(event: React.KeyboardEvent<HTMLButtonElement>) {
    if (disabled) return;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      openMenu(open ? (activeIndex + 1) % agentFilterOptions.length : selectedIndex);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      openMenu(
        open
          ? (activeIndex - 1 + agentFilterOptions.length) % agentFilterOptions.length
          : selectedIndex,
      );
    } else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      if (open) {
        commitSelection(activeIndex);
      } else {
        openMenu(selectedIndex);
      }
    }
  }

  function handleListKeyDown(event: React.KeyboardEvent<HTMLDivElement>) {
    const count = agentFilterOptions.length;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      setActiveIndex((cur) => (cur + 1) % count);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      setActiveIndex((cur) => (cur - 1 + count) % count);
    } else if (event.key === 'Home') {
      event.preventDefault();
      setActiveIndex(0);
    } else if (event.key === 'End') {
      event.preventDefault();
      setActiveIndex(count - 1);
    } else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      commitSelection(activeIndex);
    } else if (event.key === 'Tab') {
      setOpen(false);
    }
  }

  return (
    <div className="agent-select" ref={wrapRef}>
      <button
        ref={triggerRef}
        type="button"
        className={`agent-select-trigger ${value ? 'is-filtered' : ''}`}
        disabled={disabled}
        aria-label={`按工具筛选：${current.label}`}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={listboxId}
        onClick={() => (open ? setOpen(false) : openMenu(selectedIndex))}
        onKeyDown={handleTriggerKeyDown}
      >
        <span className="agent-select-icon" aria-hidden="true">
          {current.value ? <AgentIcon id={current.value} size={14} /> : <Layers size={14} />}
        </span>
        <span className="agent-select-label">{current.label}</span>
        <ChevronDown
          size={14}
          aria-hidden="true"
          className={`agent-select-chevron ${open ? 'open' : ''}`}
        />
      </button>

      {open && (
        <div
          ref={listRef}
          id={listboxId}
          role="listbox"
          tabIndex={-1}
          aria-label="选择工具"
          aria-activedescendant={`${listboxId}-opt-${activeIndex}`}
          className={`agent-select-menu ${alignRight ? 'align-right' : 'align-left'}`}
          onKeyDown={handleListKeyDown}
        >
          {agentFilterOptions.map((option, index) => {
            const selected = option.value === value;
            const active = index === activeIndex;
            return (
              <div
                key={option.value || 'all'}
                id={`${listboxId}-opt-${index}`}
                role="option"
                aria-selected={selected}
                data-active={active ? 'true' : undefined}
                className={`agent-select-option ${selected ? 'selected' : ''} ${active ? 'active' : ''}`}
                onMouseEnter={() => setActiveIndex(index)}
                onMouseDown={(event) => {
                  event.preventDefault();
                  commitSelection(index);
                }}
              >
                <span className="agent-select-option-main">
                  <span className="agent-select-icon" aria-hidden="true">
                    {option.value ? <AgentIcon id={option.value} size={14} /> : <Layers size={14} />}
                  </span>
                  <span>{option.label}</span>
                </span>
                {selected && <Check size={14} aria-hidden="true" className="agent-select-check" />}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
