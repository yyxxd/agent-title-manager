import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import {
  buildReasoningOptions,
  isSelectableReasoning,
  lookupModelReasoning,
  NONE_REASONING,
  resolveApiEffort,
} from './apiReasoning';
import { ReasoningSelect } from './ReasoningSelect';
import type { ApiModel, ReasoningCapability } from './rpc';

const effortCap: ReasoningCapability = {
  mode: 'effort',
  efforts: ['low', 'medium', 'high'],
  defaultEffort: 'medium',
  confidence: 'exact',
  sources: ['openai'],
  conflict: false,
};

const toggleCap: ReasoningCapability = {
  mode: 'toggle',
  efforts: ['off', 'on'],
  defaultEffort: 'off',
  confidence: 'protocol_model',
  sources: ['anthropic'],
  conflict: false,
};

const budgetCap: ReasoningCapability = {
  mode: 'budget',
  efforts: [],
  defaultEffort: '',
  confidence: 'fallback_builtin',
  sources: ['builtin'],
  conflict: false,
};

describe('apiReasoning helpers', () => {
  it('maps effort mode options with default badge', () => {
    expect(isSelectableReasoning(effortCap)).toBe(true);
    expect(buildReasoningOptions(effortCap)).toEqual([
      { value: '', label: '跟随默认' },
      { value: 'low', label: 'low', badge: undefined },
      { value: 'medium', label: 'medium', badge: '默认' },
      { value: 'high', label: 'high', badge: undefined },
    ]);
  });

  it('maps toggle mode options to Chinese labels', () => {
    expect(isSelectableReasoning(toggleCap)).toBe(true);
    expect(buildReasoningOptions(toggleCap)).toEqual([
      { value: '', label: '跟随默认' },
      { value: 'off', label: '关闭', badge: '默认' },
      { value: 'on', label: '开启', badge: undefined },
    ]);
  });

  it('keeps none, budget, and unknown models at default-only', () => {
    for (const cap of [NONE_REASONING, budgetCap, undefined, null]) {
      expect(isSelectableReasoning(cap)).toBe(false);
      expect(buildReasoningOptions(cap)).toEqual([{ value: '', label: '跟随默认' }]);
    }
  });

  it('falls back to default effort when switching to an incompatible model', () => {
    expect(resolveApiEffort('high', effortCap)).toBe('high');
    expect(resolveApiEffort('xhigh', effortCap)).toBe('');
    expect(resolveApiEffort('high', toggleCap)).toBe('');
    expect(resolveApiEffort('on', toggleCap)).toBe('on');
    expect(resolveApiEffort('high', NONE_REASONING)).toBe('');
    expect(resolveApiEffort('high', budgetCap)).toBe('');
    expect(resolveApiEffort('', effortCap)).toBe('');
  });

  it('reuses reasoning from providers.models without redundant queries', () => {
    const models: ApiModel[] = [
      { id: 'gpt-5', name: 'GPT-5', reasoning: effortCap },
      { id: 'gpt-4o-mini', name: 'GPT-4o mini' },
    ];
    expect(lookupModelReasoning(models, 'gpt-5')).toEqual(effortCap);
    expect(lookupModelReasoning(models, ' gpt-4o-mini ')).toEqual(NONE_REASONING);
    expect(lookupModelReasoning(models, 'custom-unknown')).toBeUndefined();
    expect(lookupModelReasoning(undefined, 'gpt-5')).toBeUndefined();
  });
});

describe('ReasoningSelect rendering', () => {
  it('renders enabled effort select with default badge and no internal jargon', () => {
    const html = renderToStaticMarkup(
      createElement(ReasoningSelect, {
        id: 'api-effort',
        labelId: 'api-effort-label',
        value: 'medium',
        options: buildReasoningOptions(effortCap),
        onChange: () => {},
      }),
    );
    expect(html).toContain('medium');
    expect(html).toContain('默认');
    expect(html).not.toContain('disabled=""');
    expect(html).not.toContain('protocol_model');
    expect(html).not.toContain('models.dev');
  });

  it('renders disabled default state for unknown/none models and loading state', () => {
    const disabledHtml = renderToStaticMarkup(
      createElement(ReasoningSelect, {
        id: 'api-effort',
        labelId: 'api-effort-label',
        value: '',
        options: buildReasoningOptions(NONE_REASONING),
        disabled: true,
        onChange: () => {},
      }),
    );
    expect(disabledHtml).toContain('跟随默认');
    expect(disabledHtml).toContain('disabled=""');

    const loadingHtml = renderToStaticMarkup(
      createElement(ReasoningSelect, {
        id: 'api-effort',
        labelId: 'api-effort-label',
        value: '',
        options: buildReasoningOptions(undefined),
        loading: true,
        onChange: () => {},
      }),
    );
    expect(loadingHtml).toContain('读取中…');
    expect(loadingHtml).toContain('disabled=""');
  });
});
