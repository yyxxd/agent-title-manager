import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import type { Attempt, RecordItem } from '../rpc';
import { attemptEffortInfo } from './messages';
import { RecordDetail } from './RecordDetail';

const baseAttempt = (patch: Partial<Attempt> = {}): Attempt => ({
  provider: 'api',
  model: 'gpt-5',
  status: 'completed',
  startedAt: '2026-12-02T10:00:00Z',
  inputTokens: 120,
  outputTokens: 20,
  ...patch,
});

const makeRecord = (attempts: Attempt[]): RecordItem => ({
  id: 'rec-effort-1',
  agent: 'codex',
  sessionId: 'sess-effort-1',
  title: '优化接口请求超时重试',
  status: 'applied',
  updatedAt: '2026-12-02T10:00:00Z',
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
        item: makeRecord([
          baseAttempt({ requestedEffort: null, actualEffort: null, effortSource: null }),
        ]),
      }),
    );
    expect(legacyHtml).not.toContain('思考强度');
    expect(legacyHtml).not.toContain('record-attempt-fallback');

    const mixedHtml = renderToStaticMarkup(
      createElement(RecordDetail, {
        id: 'detail-mixed',
        item: makeRecord([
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
