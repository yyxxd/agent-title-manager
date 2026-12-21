// @vitest-environment happy-dom
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { RecordDetail } from './RecordDetail';
import type { SessionRecord } from './types';

it('discards a response that would replace the current account with another generation', async () => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
  const host = document.createElement('div');
  const root = createRoot(host);
  const row: SessionRecord = {
    sessionKey: 'one', agent: 'codex', entry: 'orca', generation: 2, title: 'visible',
    verified: true, historical: false, firstSeenAt: 1, lastSeenAt: 2, revision: 'r',
    state: 'ready', reason: '', locked: false, protection: '', namingStatus: '',
    namingReason: '', nativeStatus: 'unobserved', orcaStatus: 'unobserved',
  };
  const loaded = vi.fn();
  const fetchDetail = () => Promise.resolve({
    session: { ...row, generation: 1, title: 'other account', actions: [{ kind: 'unlock', eventId: 'other' }] },
    changes: [{ id: 'change', source: 'manual', title: 'secret', from: 'private' }],
    bindings: [],
  });
  await act(async () => {
    root.render(
      <RecordDetail id="detail" sessionKey="one" fallbackSession={row} fetchDetail={fetchDetail} onSessionLoaded={loaded} />,
    );
    await Promise.resolve();
  });
  expect(host.textContent).toContain('会话绑定已变化');
  expect(host.textContent).not.toContain('other account');
  expect(host.textContent).not.toContain('secret');
  expect(loaded).not.toHaveBeenCalled();
  act(() => root.unmount());
});
