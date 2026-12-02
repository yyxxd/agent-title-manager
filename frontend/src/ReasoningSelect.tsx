import { Check, ChevronDown, Loader2 } from 'lucide-react';
import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react';
import { DEFAULT_EFFORT_LABEL, type ReasoningOption } from './apiReasoning';

export function ReasoningSelect({
  id,
  labelId,
  value,
  options,
  disabled = false,
  loading = false,
  onChange,
}: {
  id: string;
  labelId: string;
  value: string;
  options: ReasoningOption[];
  disabled?: boolean;
  loading?: boolean;
  onChange: (next: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [activeIndex, setActiveIndex] = useState(0);
  const [openUpward, setOpenUpward] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listboxId = useId();

  const effectiveDisabled = disabled || loading || options.length <= 1;
  const selectedIndex = Math.max(
    0,
    options.findIndex((item) => item.value === value),
  );
  const current = options[selectedIndex] ?? { value: '', label: DEFAULT_EFFORT_LABEL };

  useEffect(() => {
    if (effectiveDisabled && open) {
      setOpen(false);
    }
  }, [effectiveDisabled, open]);

  useLayoutEffect(() => {
    if (!open || !triggerRef.current) return;
    const rect = triggerRef.current.getBoundingClientRect();
    const estimatedHeight = Math.min(options.length * 36 + 14, 240);
    const spaceBelow = window.innerHeight - rect.bottom;
    const spaceAbove = rect.top;
    setOpenUpward(spaceBelow < estimatedHeight && spaceAbove > spaceBelow);
  }, [open, options.length]);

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
    if (effectiveDisabled) return;
    setActiveIndex(initialIndex);
    setOpen(true);
  }

  function commitSelection(index: number) {
    const option = options[index];
    if (!option) return;
    onChange(option.value);
    setOpen(false);
    triggerRef.current?.focus({ preventScroll: true });
  }

  function handleTriggerKeyDown(event: React.KeyboardEvent<HTMLButtonElement>) {
    if (effectiveDisabled) return;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      openMenu(open ? (activeIndex + 1) % options.length : selectedIndex);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      openMenu(open ? (activeIndex - 1 + options.length) % options.length : selectedIndex);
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
    const count = options.length;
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
    <div className="reasoning-select" ref={wrapRef}>
      <button
        id={id}
        ref={triggerRef}
        type="button"
        className={`input reasoning-trigger ${open ? 'is-open' : ''}`}
        disabled={effectiveDisabled}
        aria-labelledby={labelId}
        aria-haspopup="listbox"
        aria-expanded={open && !effectiveDisabled}
        aria-controls={listboxId}
        onClick={() => (open ? setOpen(false) : openMenu(selectedIndex))}
        onKeyDown={handleTriggerKeyDown}
      >
        <span className="reasoning-trigger-value">
          <span className="reasoning-trigger-label">{loading ? '读取中…' : current.label}</span>
          {!loading && current.badge && <span className="reasoning-badge">{current.badge}</span>}
        </span>
        {loading ? (
          <Loader2 size={14} aria-hidden="true" className="reasoning-chevron spin" />
        ) : (
          <ChevronDown
            size={14}
            aria-hidden="true"
            className={`reasoning-chevron ${open ? 'open' : ''}`}
          />
        )}
      </button>

      {open && !effectiveDisabled && (
        <div
          ref={listRef}
          id={listboxId}
          role="listbox"
          tabIndex={-1}
          aria-labelledby={labelId}
          aria-activedescendant={`${listboxId}-opt-${activeIndex}`}
          className={`reasoning-menu ${openUpward ? 'open-upward' : ''}`}
          onKeyDown={handleListKeyDown}
        >
          {options.map((option, index) => {
            const selected = option.value === value;
            const active = index === activeIndex;
            return (
              <div
                key={option.value || 'default'}
                id={`${listboxId}-opt-${index}`}
                role="option"
                aria-selected={selected}
                data-active={active ? 'true' : undefined}
                className={`reasoning-option ${selected ? 'selected' : ''} ${active ? 'active' : ''}`}
                onMouseEnter={() => setActiveIndex(index)}
                onMouseDown={(event) => {
                  event.preventDefault();
                  commitSelection(index);
                }}
              >
                <span className="reasoning-option-main">
                  <span className="reasoning-option-label">{option.label}</span>
                  {option.badge && <span className="reasoning-badge">{option.badge}</span>}
                </span>
                {selected && <Check size={14} aria-hidden="true" className="reasoning-check" />}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
