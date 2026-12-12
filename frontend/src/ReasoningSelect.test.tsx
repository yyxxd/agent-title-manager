// @vitest-environment happy-dom
import { act, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it } from 'vitest';
import { buildReasoningOptions } from './apiReasoning';
import { ReasoningSelect } from './ReasoningSelect';

it('selects the listed effort by keyboard, keeps it on reopen and disables absent levels', () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const options = buildReasoningOptions({
    mode: 'effort', efforts: ['high'], defaultEffort: '', confidence: 'upstream',
    sources: ['upstream'], conflict: false,
  });

  function Field({ available }: { available: boolean }) {
    const [value, setValue] = useState('');
    return <>
      <span id="effort-label">思考强度</span>
      <ReasoningSelect
        id="effort"
        labelId="effort-label"
        value={value}
        options={available ? options : buildReasoningOptions()}
        onChange={setValue}
      />
    </>;
  }

  function press(target: Element, key: string) {
    act(() => {
      target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
    });
  }

  try {
    act(() => root.render(<Field available />));
    const trigger = host.querySelector('button')!;
    trigger.focus();
    press(trigger, 'ArrowDown');
    const listbox = host.querySelector('[role="listbox"]')!;
    expect(document.activeElement).toBe(listbox);
    press(listbox, 'End');
    press(listbox, 'Enter');
    expect(trigger.textContent).toBe('high');
    expect(document.activeElement).toBe(trigger);

    press(trigger, 'Enter');
    expect(host.querySelector('[role="option"][aria-selected="true"]')?.textContent).toBe('high');
    press(host.querySelector('[role="listbox"]')!, 'Escape');
    expect(host.querySelector('[role="listbox"]')).toBeNull();
    expect(document.activeElement).toBe(trigger);

    act(() => root.render(<Field available={false} />));
    expect(trigger.disabled).toBe(true);
    expect(trigger.textContent).toBe('跟随默认');
  } finally {
    act(() => root.unmount());
    host.remove();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: false });
  }
});
