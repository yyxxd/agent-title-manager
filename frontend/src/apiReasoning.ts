import { useEffect, useRef, useState } from 'react';
import {
  errorText,
  isAbortError,
  rpc,
  type ApiModel,
  type ApiProtocol,
  type ApiReasoningResponse,
  type ReasoningCapability,
} from './rpc';

export type ReasoningOption = {
  value: string;
  label: string;
  badge?: string;
};

export const DEFAULT_EFFORT_LABEL = '跟随默认';

export const NONE_REASONING: ReasoningCapability = {
  mode: 'none',
  efforts: [],
  defaultEffort: '',
  confidence: 'none',
  sources: [],
  conflict: false,
};

export function formatReasoningValue(value: string): string {
  if (value === 'off' || value === 'none') return '关闭';
  if (value === 'on') return '开启';
  return value;
}

export function isSelectableReasoning(reasoning?: ReasoningCapability | null): reasoning is ReasoningCapability {
  return Boolean(
    reasoning &&
      (reasoning.mode === 'effort' || reasoning.mode === 'toggle') &&
      Array.isArray(reasoning.efforts) &&
      reasoning.efforts.length > 0,
  );
}

export function buildReasoningOptions(reasoning?: ReasoningCapability | null): ReasoningOption[] {
  const options: ReasoningOption[] = [{ value: '', label: DEFAULT_EFFORT_LABEL }];
  if (!isSelectableReasoning(reasoning)) return options;
  for (const effort of reasoning.efforts) {
    options.push({
      value: effort,
      label: reasoning.mode === 'toggle' || effort === 'none' ? formatReasoningValue(effort) : effort,
      badge: reasoning.defaultEffort && effort === reasoning.defaultEffort ? '默认' : undefined,
    });
  }
  return options;
}

export function resolveApiEffort(current: string, reasoning: ReasoningCapability): string {
  if (!current) return '';
  if (isSelectableReasoning(reasoning) && reasoning.efforts.includes(current)) {
    return current;
  }
  return '';
}

export function lookupModelReasoning(models: ApiModel[] | undefined, apiModel: string): ReasoningCapability | undefined {
  const trimmed = apiModel.trim();
  if (!trimmed || !models) return undefined;
  const matched = models.find((item) => item.id === trimmed);
  if (!matched) return undefined;
  return matched.reasoning ?? NONE_REASONING;
}

export function useApiReasoning({
  apiProtocol,
  apiBaseUrl,
  apiModel,
  apiKey,
  credentialRevision = 0,
  models,
  skipQuery = false,
  refreshRevision = 0,
}: {
  apiProtocol: ApiProtocol;
  apiBaseUrl: string;
  apiModel: string;
  apiKey?: string;
  credentialRevision?: number;
  models?: ApiModel[];
  skipQuery?: boolean;
  refreshRevision?: number;
}): {
  reasoning?: ReasoningCapability;
  loading: boolean;
  settled: boolean;
  error?: string;
} {
  const trimmedModel = apiModel.trim();
  const trimmedBase = apiBaseUrl.trim();
  const cached = lookupModelReasoning(models, trimmedModel);
  const needsRemote = trimmedModel !== '' && cached === undefined && !skipQuery;
  const queryKey = needsRemote
    ? JSON.stringify([apiProtocol, trimmedBase, trimmedModel, refreshRevision, credentialRevision])
    : '';

  const [remote, setRemote] = useState<{
    key: string;
    reasoning?: ReasoningCapability;
    error?: string;
  }>();
  const hasQueriedRef = useRef(false);

  useEffect(() => {
    if (!needsRemote) return;
    const controller = new AbortController();
    const delay = hasQueriedRef.current ? 220 : 0;
    hasQueriedRef.current = true;

    const timer = window.setTimeout(() => {
      rpc<ApiReasoningResponse>(
        'providers.reasoning',
        {
          apiProtocol,
          apiBaseUrl: trimmedBase,
          apiModel: trimmedModel,
          apiKey,
        },
        { signal: controller.signal },
      ).then(
        (res) => {
          if (!controller.signal.aborted) {
            setRemote({ key: queryKey, reasoning: res.reasoning ?? NONE_REASONING });
          }
        },
        (err) => {
          if (!controller.signal.aborted && !isAbortError(err)) {
            setRemote({ key: queryKey, error: errorText(err) });
          }
        },
      );
    }, delay);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [apiKey, apiProtocol, needsRemote, queryKey, trimmedBase, trimmedModel]);

  if (!trimmedModel) {
    return { reasoning: NONE_REASONING, loading: false, settled: true };
  }
  if (cached !== undefined) {
    return { reasoning: cached, loading: false, settled: true };
  }
  if (skipQuery) {
    return { reasoning: undefined, loading: false, settled: false };
  }
  if (remote?.key === queryKey) {
    return {
      reasoning: remote.reasoning,
      loading: false,
      settled: Boolean(remote.reasoning),
      error: remote.error,
    };
  }
  return { reasoning: undefined, loading: true, settled: false };
}
