import { useEffect, useRef, useState } from 'react';
import {
  buildReasoningOptions,
  isSelectableReasoning,
  resolveApiEffort,
  useApiReasoning,
} from './apiReasoning';
import { endpointsKey, STALE_TIME } from './lib/cacheKeys';
import { useCachedQuery } from './lib/useCachedQuery';
import { ModelCombobox } from './ModelCombobox';
import { ReasoningSelect } from './ReasoningSelect';
import {
  rpc,
  type ApiEndpoints,
  type ApiModel,
  type ApiModelsResponse,
  type ApiProtocol,
  type Settings,
} from './rpc';
import { toast } from './toast';
import { StatusNotice, useAction } from './ui';

const protocols: { value: ApiProtocol; label: string }[] = [
  { value: 'responses', label: 'OpenAI Responses' },
  { value: 'chat', label: 'OpenAI Chat Completions' },
  { value: 'anthropic', label: 'Anthropic Messages' },
  { value: 'gemini', label: 'Google Gemini' },
];

export type ApiTestFallbackNotice = {
  reason: string;
};

type ApiFieldsProps = {
  title: string;
  settings: Settings;
  edit: <K extends keyof Settings>(field: K, value: Settings[K]) => void;
  onAutoFallbackEffort: (next: string) => void;
  keyValue: string;
  apiKey?: string;
  removeKey: boolean;
  addressChanged: boolean;
  busy: boolean;
  credentialRevision: number;
  testFallback?: ApiTestFallbackNotice | null;
  onResetEffortToDefault: () => void;
  setKey: (key: string) => void;
  setRemoveKey: (enabled: boolean) => void;
};

export function ModelApiFields({
  title,
  settings,
  edit,
  onAutoFallbackEffort,
  keyValue,
  apiKey,
  removeKey,
  addressChanged,
  busy,
  credentialRevision,
  testFallback,
  onResetEffortToDefault,
  setKey,
  setRemoveKey,
}: ApiFieldsProps) {
  const { apiBaseUrl, apiProtocol, apiModel, apiEffort, hasApiKey } = settings;
  const target = { apiBaseUrl, apiProtocol };
  const hasAddress = !!apiBaseUrl.trim();
  const targetKey = JSON.stringify([apiProtocol, apiBaseUrl, credentialRevision]);

  const listing = useCachedQuery(
    hasAddress ? endpointsKey(apiProtocol, apiBaseUrl) : null,
    (signal) => rpc<ApiEndpoints>('providers.endpoints', target, { signal }),
    { staleTimeMs: STALE_TIME.endpoints },
  );
  const generation = useCachedQuery(
    hasAddress && apiModel ? endpointsKey(apiProtocol, apiBaseUrl, apiModel) : null,
    (signal) => rpc<ApiEndpoints>('providers.endpoints', { ...target, apiModel }, { signal }),
    { staleTimeMs: STALE_TIME.endpoints },
  );

  const [listed, setListed] = useState<{ key: string; items: ApiModel[] }>();
  const models = listed?.key === targetKey ? listed.items : undefined;
  const [refreshRevision, setRefreshRevision] = useState(0);
  const modelsAction = useAction();
  const listController = useRef<AbortController>(null);

  useEffect(() => {
    setListed(undefined);
    modelsAction.reset();
    return () => listController.current?.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [targetKey]);

  const reasoningState = useApiReasoning({
    apiProtocol,
    apiBaseUrl,
    apiModel,
    apiKey,
    credentialRevision,
    models,
    skipQuery: Boolean(listing.error),
    refreshRevision,
  });

  useEffect(() => {
    if (!reasoningState.settled || !reasoningState.reasoning) return;
    const next = resolveApiEffort(apiEffort, reasoningState.reasoning);
    if (next !== apiEffort) {
      onAutoFallbackEffort(next);
    }
  }, [apiEffort, onAutoFallbackEffort, reasoningState.reasoning, reasoningState.settled]);

  const generationUrl = listing.value && (apiModel ? generation.value?.generationUrl : listing.value.generationUrl);
  const modelsUrl = listing.value?.modelsUrl;
  const canListModels = !!modelsUrl;
  const listingUnavailable = modelsUrl === '';
  const canUseSavedKey = hasApiKey && !addressChanged;
  const keyNeedsAttention = hasApiKey && addressChanged && !keyValue.trim() && !removeKey;

  const reasoning = reasoningState.reasoning;
  const canSelectReasoning = isSelectableReasoning(reasoning);
  const reasoningOptions = buildReasoningOptions(reasoning);
  const effectiveEffort = canSelectReasoning ? resolveApiEffort(apiEffort, reasoning) : '';

  function fetchModels(refresh = false) {
    if (!canListModels) return;
    listController.current?.abort();
    const controller = new AbortController();
    listController.current = controller;
    void modelsAction.run(async () => {
      const result = await rpc<ApiModelsResponse>('providers.models', {
        ...target,
        apiKey,
        ...(refresh ? { refresh: true } : {}),
      }, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setListed({ key: targetKey, items: result.items ?? [] });
      if (refresh) {
        setRefreshRevision((rev) => rev + 1);
        toast.success('已拉取最新可用模型列表');
      }
    }, { success: 'silent', failure: 'inline' });
  }

  return (
    <section className="card">
      <div className="card-header">
        <h2 className="card-title">{title}</h2>
        <span className="card-sub">支持 OpenAI / Anthropic / Gemini 协议</span>
      </div>
      <div className="card-body form-fields">
        <div className="field-row-2">
          <div className="field">
            <label className="field-label" htmlFor="api-protocol">
              接口协议
            </label>
            <select
              id="api-protocol"
              className="select"
              disabled={busy}
              value={apiProtocol}
              onChange={(e) => edit('apiProtocol', e.target.value as ApiProtocol)}
            >
              {protocols.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </select>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="api-key">
              API 密钥
            </label>
            <div className="input-group">
              <input
                id="api-key"
                type="password"
                className="input"
                autoComplete="new-password"
                disabled={busy || removeKey}
                value={keyValue}
                placeholder={canUseSavedKey ? '已安全保存（留空则沿用）' : '输入 API Key'}
                onChange={(e) => {
                  if (removeKey) setRemoveKey(false);
                  setKey(e.target.value);
                }}
              />
              {hasApiKey && (
                <button
                  type="button"
                  className={`btn btn-sm ${removeKey ? '' : 'btn-ghost'}`}
                  disabled={busy}
                  title={removeKey ? '撤销清除' : '保存时清除已存密钥'}
                  onClick={() => {
                    const next = !removeKey;
                    setRemoveKey(next);
                    if (next) setKey('');
                  }}
                >
                  {removeKey ? '已标记清除' : '清除'}
                </button>
              )}
            </div>
          </div>
        </div>

        {keyNeedsAttention && (
          <p className="field-hint warn">Base URL 已修改：保存前请填写新密钥，或点击右侧「清除」移除旧密钥。</p>
        )}

        <div className="field">
          <label className="field-label" htmlFor="api-base-url">
            Base URL
          </label>
          <input
            id="api-base-url"
            type="url"
            className="input mono"
            disabled={busy}
            placeholder="https://api.example.com"
            value={apiBaseUrl}
            onChange={(e) => edit('apiBaseUrl', e.target.value)}
          />
          {listing.error && <StatusNotice error={listing.error} />}
          {(generationUrl || modelsUrl) && (
            <div className="field-preview mono">
              {generationUrl && <span>实际请求：{generationUrl}</span>}
              {modelsUrl && <span>模型列表：{modelsUrl}</span>}
            </div>
          )}
          {listing.value && generation.error && <StatusNotice error={`无法预览生成地址：${generation.error}`} />}
          {listingUnavailable && <p className="field-hint">此地址不提供模型列表接口，请直接输入模型 ID。</p>}
        </div>

        <div className="field">
          <span className="field-label">API 模型</span>
          <ModelCombobox
            value={apiModel}
            placeholder="输入模型 ID 或从右侧列表选择"
            options={(models ?? []).map((item) => ({ id: item.id, name: item.name }))}
            allowCustomInput
            disabled={busy}
            dropdownDisabled={!canListModels}
            busy={modelsAction.busy}
            error={modelsAction.error ? `${modelsAction.error} 可手动输入模型 ID。` : undefined}
            emptyMessage="模型列表为空，可手动输入模型 ID。"
            onInputChange={(next) => edit('apiModel', next)}
            onSelect={(id) => edit('apiModel', id)}
            onOpenFetch={() => {
              if (!models && !modelsAction.busy) fetchModels(false);
            }}
            onRefresh={() => fetchModels(true)}
          />
        </div>

        <div className="field">
          <span id="api-effort-label" className="field-label">
            思考强度
          </span>
          <ReasoningSelect
            id="api-effort"
            labelId="api-effort-label"
            value={effectiveEffort}
            options={reasoningOptions}
            disabled={busy || !canSelectReasoning}
            loading={reasoningState.loading}
            onChange={(next) => edit('apiEffort', next)}
          />
          {canSelectReasoning && reasoning.confidence === 'inferred' && (
            <p className="field-hint">档位由公开模型目录推断</p>
          )}
        </div>

        {testFallback && (
          <div className="notice-banner warn" role="status">
            <span className="notice-banner-left">
              <span className="status-dot warn" />
              <span>{testFallback.reason}</span>
            </span>
            {apiEffort !== '' && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={busy}
                onClick={onResetEffortToDefault}
              >
                改用跟随默认
              </button>
            )}
          </div>
        )}
      </div>
    </section>
  );
}
