// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { RecordRow } from './RecordRow';

it('rebinds only the eligible event behind a kept row and blocks busy clicks', () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  const onRebind = vi.fn();
  const other = vi.fn();
  const render = (busy: boolean, canRebind: boolean, grouped: boolean) => {
    act(() => root.render(
      <RecordRow item={{
        id: grouped ? 'kept5' : 'ack', agent: 'codex', sessionId: 'synthetic',
        title: 'Target', updatedAt: '2026-12-01T00:00:00Z', attempts: [],
        status: grouped ? 'kept' : 'applied', syncStatus: grouped ? '' : 'stale',
        canRebind, syncRebindId: grouped ? 'ack' : undefined,
      }} rowKey="fixture" filter="all" expanded={false} busy={busy}
      onToggleExpand={other} onRetrySync={other} onRebind={onRebind}
      onRequestAdopt={other} onUnlock={other} />,
    ));
    return Array.from(host.querySelectorAll('button')).find(b => b.textContent === '补同步');
  };
  try {
    expect(render(false, false, true)).toBeUndefined();
    expect(render(true, true, true)?.disabled).toBe(true);
    render(false, true, true)?.click();
    render(false, true, false)?.click();
    expect(onRebind.mock.calls).toEqual([['ack'], ['ack']]);
    expect(other).not.toHaveBeenCalled();
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});
