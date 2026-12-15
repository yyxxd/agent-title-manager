import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import type { Attempt } from '../rpc';
import { attemptEffortInfo } from './messages';
import { RecordDetail } from './RecordDetail';
import type { SessionRecord } from './types';

const baseAttempt = (patch: Partial<Attempt> = {}): Attempt => ({
  provider: 'api',
  model: 'gpt-5',
  status: 'completed',
  startedAt: '2026-12-02T10:00:00Z',
  inputTokens: 120,
  outputTokens: 20,
  ...patch,
});

const makeSession = (attempts: Attempt[]): SessionRecord => ({
  sessionKey: 'rec-effort-1',
  firstSeenAt: 1797290104000,
  lastSeenAt: 1797290104000,
  agent: 'codex',
  entry: 'native',
  historical: false,
  generation: 1,
  verified: true,
  revision: 'rev-1',
  state: 'ready',
  reason: '',
  title: '优化接口请求超时重试',
  protection: '',
  locked: false,
  namingStatus: 'applied',
  namingReason: '',
  nativeStatus: 'confirmed',
  orcaStatus: 'synced',
  sessionId: 'sess-effort-1',
  attempts,
});

describe('attemptEffortInfo', () => {
  it('omits effort note for legacy null records and default attempts', () => {
    expect(
      attemptEffortInfo(
        baseAttempt({ requestedEffort: null, actualEffort: null, effortSource: null }),
      ),
    ).toBeUndefined();
    expect(
      attemptEffortInfo(
        baseAttempt({ requestedEffort: '', actualEffort: '', effortSource: 'default' }),
      ),
    ).toBeUndefined();
  });

  it('formats catalog, toggle, and native effort values', () => {
    expect(
      attemptEffortInfo(
        baseAttempt({ requestedEffort: 'high', actualEffort: 'high', effortSource: 'catalog' }),
      ),
    ).toEqual({ label: '思考强度 high', isFallback: false });

    expect(
      attemptEffortInfo(
        baseAttempt({ requestedEffort: 'on', actualEffort: 'on', effortSource: 'catalog' }),
      ),
    ).toEqual({ label: '思考强度 开启', isFallback: false });

    expect(
      attemptEffortInfo(
        baseAttempt({
          provider: 'codex',
          requestedEffort: 'medium',
          actualEffort: 'medium',
          effortSource: 'native',
        }),
      ),
    ).toEqual({ label: '思考强度 medium', isFallback: false });
  });

  it('formats fallback attempts with warning flag and fallback reason', () => {
    expect(
      attemptEffortInfo(
        baseAttempt({
          requestedEffort: 'high',
          actualEffort: '',
          effortSource: 'fallback',
          effortFallbackReason: '服务不支持所选思考强度，已改用默认值重试',
        }),
      ),
    ).toEqual({
      label: '思考强度 high → 默认',
      fallbackReason: '服务不支持所选思考强度，已改用默认值重试',
      isFallback: true,
    });
  });
});

describe('RecordDetail effort rendering', () => {
  it('renders normal catalog effort, fallback reason, native effort, and skips legacy nulls', () => {
    const legacyHtml = renderToStaticMarkup(
      createElement(RecordDetail, {
        id: 'detail-legacy',
        sessionKey: 'rec-effort-1',
        fallbackSession: makeSession([
          baseAttempt({ requestedEffort: null, actualEffort: null, effortSource: null }),
        ]),
      }),
    );
    expect(legacyHtml).not.toContain('思考强度');
    expect(legacyHtml).not.toContain('record-attempt-fallback');

    const mixedHtml = renderToStaticMarkup(
      createElement(RecordDetail, {
        id: 'detail-mixed',
        sessionKey: 'rec-effort-1',
        fallbackSession: makeSession([
          baseAttempt({
            model: 'gpt-5',
            requestedEffort: 'high',
            actualEffort: 'high',
            effortSource: 'catalog',
          }),
          baseAttempt({
            model: 'deepseek-r1',
            requestedEffort: 'high',
            actualEffort: '',
            effortSource: 'fallback',
            effortFallbackReason: '服务不支持所选思考强度，已改用默认值重试',
          }),
          baseAttempt({
            provider: 'claude',
            model: 'claude-sonnet-4-5',
            requestedEffort: 'medium',
            actualEffort: 'medium',
            effortSource: 'native',
          }),
        ]),
      }),
    );
    expect(mixedHtml).toContain('思考强度 high');
    expect(mixedHtml).toContain('思考强度 high → 默认');
    expect(mixedHtml).toContain('服务不支持所选思考强度，已改用默认值重试');
    expect(mixedHtml).toContain('思考强度 medium');
  });
});
