import { Check } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { CACHE_KEYS, STALE_TIME } from './lib/cacheKeys';
import { pageCache } from './lib/pageCache';
import { useCachedQuery } from './lib/useCachedQuery';
import { ModelApiFields, type ApiTestFallbackNotice } from './ModelApiFields';
import { NativeModelFields, SourceCard } from './NativeModelFields';
import { rpc, type ProviderTestResult, type Settings } from './rpc';
import { InlineActionError, StatusNotice, useAction } from './ui';
import { nativeChoice, useSubscriptionDraft } from './useSubscription';

const titleLengthOptions = [
  { value: 15, label: '简短（≤ 20 字）', example: '🧩 会话标题｜自动命名' },
  { value: 30, label: '详细（≤ 30 字）', example: '🧩 会话标题｜自动命名并同步到 Orca' },
] as const;

export function Models({
  onSaved,
  onDirtyChange,
}: {
  onSaved: (persisted: Settings) => void;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const { value, error, loading } = useCachedQuery(
    CACHE_KEYS.settings,
    (signal) => rpc<Settings>('settings.get', {}, { signal }),
    { staleTimeMs: STALE_TIME.settings },
  );

  useEffect(() => () => onDirtyChange(false), [onDirtyChange]);

  return (
    <main className="main narrow">
      {error && (
        <div style={{ marginBottom: 16 }}>
          <StatusNotice error={error} />
        </div>
      )}
      {value ? (
        <ModelForm initial={value} onSaved={onSaved} onDirtyChange={onDirtyChange} />
      ) : (
        !error && (
          <div className="card">
            <div className="empty-inline">{loading ? '正在读取模型配置…' : '暂无配置'}</div>
          </div>
        )
      )}
    </main>
  );
}

type EditFn = <K extends keyof Settings>(field: K, value: Settings[K]) => void;

function normalizeSettings(raw: Settings): Settings {
  return {
    ...raw,
    apiProtocol: raw.apiProtocol ?? 'chat',
    apiEffort: raw.apiEffort ?? '',
  };
}

function ModelForm({
  initial,
  onSaved,
  onDirtyChange,
}: {
  initial: Settings;
  onSaved: (persisted: Settings) => void;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const [settings, setSettings] = useState<Settings>(() => normalizeSettings(initial));
  const [saved, setSaved] = useState<Settings>(() => normalizeSettings(initial));
  const [draftKey, setDraftKey] = useState({ address: '', value: '' });
  const [removeKey, setRemoveKey] = useState(false);
  const [credentialRevision, setCredentialRevision] = useState(0);
  const [testFallback, setTestFallback] = useState<ApiTestFallbackNotice | null>(null);

  const actions = useAction();
  const { catalog, selected, editNative, nativeDraft } = useSubscriptionDraft(settings, setSettings);

  const addressChanged = settings.apiBaseUrl !== saved.apiBaseUrl;
  const keyValue = draftKey.address === settings.apiBaseUrl ? draftKey.value : '';
  const apiKey = removeKey || (addressChanged && !keyValue) ? '' : keyValue || undefined;
  const dirty =
    keyValue.trim() !== '' ||
    removeKey ||
    JSON.stringify(settings) !== JSON.stringify(saved);

  useEffect(() => {
    onDirtyChange(dirty);
  }, [dirty, onDirtyChange]);

  const edit: EditFn = (field, value) => {
    actions.reset();
    if (
      field === 'provider' ||
      field === 'apiProtocol' ||
      field === 'apiBaseUrl' ||
      field === 'apiModel' ||
      field === 'apiEffort'
    ) {
      setTestFallback(null);
    }
    setSettings((old) => {
      const changedTarget = old[field] !== value &&
        (field === 'apiProtocol' || field === 'apiBaseUrl' || field === 'apiModel');
      return { ...old, [field]: value, ...(changedTarget ? { apiEffort: '' } : {}) };
    });
  };

  const handleAutoFallbackEffort = useCallback((next: string) => {
    setSettings((old) => (old.apiEffort === next ? old : { ...old, apiEffort: next }));
  }, []);

  function setKey(value: string) {
    actions.reset();
    setTestFallback(null);
    handleAutoFallbackEffort('');
    setDraftKey({ address: settings.apiBaseUrl, value });
    setCredentialRevision((r) => r + 1);
  }

  function handleSetRemoveKey(enabled: boolean) {
    actions.reset();
    setTestFallback(null);
    handleAutoFallbackEffort('');
    setRemoveKey(enabled);
    setCredentialRevision((r) => r + 1);
  }

  function discard() {
    actions.reset();
    setTestFallback(null);
    setSettings(saved);
    setDraftKey({ address: saved.apiBaseUrl, value: '' });
    setRemoveKey(false);
    setCredentialRevision((r) => r + 1);
  }

  function save() {
    void actions.run(async () => {
      try {
        setTestFallback(null);
        const { hasApiKey, ...payload } = nativeDraft(false);
        void hasApiKey;
        if (addressChanged && saved.hasApiKey && !keyValue && !removeKey) {
          throw new InlineActionError('Base URL 已更改，请填写新密钥或点击「清除」移除旧密钥。');
        }
        const persisted = normalizeSettings(await rpc<Settings>('settings.save', { ...payload, apiKey }));
        setSettings(persisted);
        setSaved(persisted);
        setDraftKey({ address: persisted.apiBaseUrl, value: '' });
        if (removeKey) setRemoveKey(false);
        onSaved(persisted);
        return '模型配置已保存并生效';
      } catch (error) {
        setSettings((draft) => ({
          ...draft,
          fast: saved.fast,
          fallbackEnabled: saved.fallbackEnabled,
        }));
        if (removeKey) setRemoveKey(false);
        throw error;
      }
    }, { success: 'toast', failure: 'toast' });
  }

  function testConnection() {
    void actions.run(async () => {
      setTestFallback(null);
      const {
        provider,
        codexModel,
        codexEffort,
        claudeModel,
        claudeEffort,
        fast,
        maxTitleLength,
        apiProtocol,
        apiBaseUrl,
        apiModel,
        apiEffort,
      } = nativeDraft(true);
      if (provider === 'api' && (!apiBaseUrl.trim() || !apiModel.trim())) {
        throw new InlineActionError('请先填写 Base URL 和 API 模型。');
      }
      const target =
        provider === 'api'
          ? { apiProtocol, apiBaseUrl, apiModel, apiEffort, apiKey }
          : { codexModel, codexEffort, claudeModel, claudeEffort, fast };
      let result: ProviderTestResult;
      try {
        result = await rpc<ProviderTestResult>('providers.test', {
          provider,
          maxTitleLength,
          ...target,
        });
      } finally {
        pageCache.invalidatePrefix('stats.');
      }
      if (!result.ok) throw new Error('连接测试未通过。');
      if (result.effortSource === 'fallback') {
        const reason = result.effortFallbackReason || '服务不支持所选思考强度，已改用默认值重试';
        setTestFallback({ reason });
        return result.model ? `连接成功 · ${result.model}（已改用默认思考强度）` : '连接成功（已改用默认思考强度）';
      }
      return result.model ? `连接成功 · ${result.model}` : '连接成功';
    }, { success: 'toast', failure: 'toast' });
  }

  const provider = settings.provider;
  const choice = provider === 'api' ? undefined : nativeChoice(settings, provider);

  return (
    <>
      <div className="section-stack">
        <section className="card">
          <div className="card-header">
            <div>
              <h2 className="card-title">命名来源</h2>
            </div>
            <div className="view-actions">
              <span className="card-sub">选择用于生成会话标题的模型通道</span>
              <button
                type="button"
                className="btn btn-sm"
                disabled={actions.busy}
                onClick={testConnection}
              >
                {actions.busy ? '测试中…' : '测试连接'}
              </button>
            </div>
          </div>

          <div className="card-body form-fields">
            <div className="source-cards" role="radiogroup" aria-label="首选命名来源">
              <SourceCard
                active={provider === 'codex'}
                icon="codex"
                title="Codex 订阅"
                desc="复用本机 Codex CLI 额度"
                disabled={actions.busy}
                onClick={() => edit('provider', 'codex')}
              />
              <SourceCard
                active={provider === 'claude'}
                icon="claude"
                title="Claude Code"
                desc="使用 claude.ai 原生登录"
                disabled={actions.busy}
                onClick={() => edit('provider', 'claude')}
              />
              <SourceCard
                active={provider === 'api'}
                icon="api"
                title="自定义 API"
                desc="自带密钥与第三方中转"
                disabled={actions.busy}
                onClick={() => edit('provider', 'api')}
              />
            </div>

            {provider !== 'api' && choice && (
              <NativeModelFields
                provider={provider}
                settings={settings}
                choice={choice}
                catalog={catalog}
                selected={selected}
                busy={actions.busy}
                onEdit={edit}
                onEditNative={editNative}
                onResetAction={actions.reset}
              />
            )}

            {actions.error && <StatusNotice error={actions.error} />}
          </div>
        </section>

        {(provider === 'api' || (provider === 'codex' && settings.fallbackEnabled)) && (
          <ModelApiFields
            title={provider === 'api' ? '自定义 API 配置' : '备用自定义 API（回退时使用）'}
            settings={settings}
            edit={edit}
            onAutoFallbackEffort={handleAutoFallbackEffort}
            keyValue={keyValue}
            apiKey={apiKey}
            removeKey={removeKey}
            addressChanged={addressChanged}
            busy={actions.busy}
            credentialRevision={credentialRevision}
            testFallback={provider === 'api' ? testFallback : null}
            onResetEffortToDefault={() => edit('apiEffort', '')}
            setKey={setKey}
            setRemoveKey={handleSetRemoveKey}
          />
        )}

        <section className="card">
          <div className="card-header">
            <h2 className="card-title">标题风格</h2>
            <span className="card-sub">控制自动生成标题的简洁程度</span>
          </div>
          <div className="card-body">
            <div className="style-grid" role="radiogroup" aria-label="标题长度风格">
              {titleLengthOptions.map((option) => {
                const active = settings.maxTitleLength === option.value;
                return (
                  <button
                    key={option.value}
                    type="button"
                    role="radio"
                    aria-checked={active}
                    disabled={actions.busy}
                    className={`style-option ${active ? 'active' : ''}`}
                    onClick={() => edit('maxTitleLength', option.value)}
                  >
                    <div className="style-option-head">
                      <span>{option.label}</span>
                      {active && <Check size={14} aria-hidden="true" style={{ color: 'var(--accent)' }} />}
                    </div>
                    <div className="style-example">{option.example}</div>
                  </button>
                );
              })}
            </div>
          </div>
        </section>
      </div>

      {dirty && (
        <div className="sticky-save-bar" role="region" aria-label="未保存的模型设置操作栏">
          <div className="save-status">
            <span className="status-dot warn" />
            <span>有未保存的更改</span>
            <button type="button" className="btn btn-sm btn-ghost" disabled={actions.busy} onClick={discard}>
              放弃
            </button>
          </div>
          <div className="view-actions">
            <button type="button" className="btn btn-sm" disabled={actions.busy} onClick={testConnection}>
              {actions.busy ? '处理中…' : '测试连接'}
            </button>
            <button type="button" className="btn btn-sm btn-primary" disabled={actions.busy} onClick={save}>
              保存设置
            </button>
          </div>
        </div>
      )}
    </>
  );
}
