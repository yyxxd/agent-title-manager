import { describe, expect, it } from 'vitest';
import { formatTime, recordCounts, type RecordItem } from './rpc';

const item = (patch: Partial<RecordItem>): RecordItem => ({
  id: 'id', agent: 'codex', sessionId: 'session', title: 'title', status: 'applied', updatedAt: '2026-01-01T00:00:00Z', attempts: [], ...patch,
});

describe('recordCounts', () => {
  it('counts failures, sync failures and protected records', () => {
    const counts = recordCounts([item({ status: 'failed' }), item({ syncStatus: 'failed' }), item({ syncStatus: 'protected' })]);
    expect(counts).toEqual({ total: 3, unread: 3, attention: 3, failed: 1, syncFailed: 1, protected: 1 });
  });
});

describe('formatTime', () => {
  it('formats a valid timestamp for the user locale', () => {
    expect(formatTime('2026-01-02T03:04:05Z')).toMatch(/2026/);
  });
});
