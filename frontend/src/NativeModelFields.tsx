import { Check } from 'lucide-react';
import { AgentIcon } from './icons';
import { ModelCombobox } from './ModelCombobox';
import type { NativeProvider, Settings, SubscriptionCatalog, SubscriptionModel } from './rpc';
import { Switch } from './ui';
import { effortFor, type NativeChoice } from './useSubscription';

export function SourceCard({
  active,
  icon,
  title,
  desc,
  disabled,
  onClick,
}: {
  active: boolean;
  icon: string;
  title: string;
  desc: string;
  disabled?: boolean;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      className={`source-card ${active ? 'active' : ''}`}
      role="radio"
      aria-checked={active}
      disabled={disabled}
      onClick={onClick}
    >
      <span className="source-card-title">
        <span className="source-card-brand">
          <span className="agent-icon-inline">
            <AgentIcon id={icon} size={15} />
          </span>
          {title}
        </span>
        {active && <Check size={14} aria-hidden="true" style={{ color: 'var(--accent)' }} />}
      </span>
      <span className="source-card-desc">{desc}</span>
    </button>
  );
}

export function NativeModelFields({
  provider,
  settings,
  choice,
  catalog,
  selected,
  busy,
  onEdit,
  onEditNative,
  onResetAction,
}: {
  provider: NativeProvider;
  settings: Settings;
  choice: NativeChoice;
  catalog: { value?: SubscriptionCatalog; error?: string; loading: boolean; refresh: () => void };
  selected?: SubscriptionModel;
  busy: boolean;
  onEdit: <K extends keyof Settings>(field: K, value: Settings[K]) => void;
  onEditNative: (source: NativeProvider, next: NativeChoice) => void;
  onResetAction: () => void;
}) {
  const subCatalog = catalog.value;
  const subLoggedOut = subCatalog?.authRequired === true;
  const subItems = subLoggedOut ? [] : (subCatalog?.items ?? []);
  const subDisabled = catalog.loading || subLoggedOut || !!catalog.error;
  const subMissing = !!subItems.length && !!choice.model && !selected;

  let subTriggerLabel = selected?.name || choice.model || '选择模型';
  if (subLoggedOut) subTriggerLabel = `未登录 · 已保留 ${choice.model || '原设置'}`;
  else if (catalog.loading) subTriggerLabel = '读取中…';
  else if (catalog.error) subTriggerLabel = catalog.error.startsWith('找不到原生 ') ? '未找到 CLI' : '读取失败';
  else if (!subItems.length) subTriggerLabel = '目录为空';
  else if (subMissing) subTriggerLabel = `重新选择模型（原 ${choice.model}）`;

  return (
    <>
      {(subLoggedOut || catalog.error || subMissing) && (
        <div className={`notice-banner ${catalog.error ? 'error' : 'warn'}`} role="status">
          <span className="notice-banner-left">
            <span className={`status-dot ${catalog.error ? 'danger' : 'warn'}`} />
            <span>
              {catalog.error
                ? catalog.error
                : subLoggedOut
                  ? subCatalog?.notice || '未检测到订阅登录，请先在本机 CLI 完成登录后点击右侧刷新。'
                  : `原模型 ${choice.model} 已不在 CLI 目录中，请重新选择。`}
            </span>
          </span>
        </div>
      )}

      <div className="field-row-2">
        <div className="field">
          <span className="field-label">{provider === 'codex' ? 'Codex 模型' : 'Claude 模型'}</span>
          <ModelCombobox
            value={choice.model}
            placeholder={provider === 'codex' ? '选择 Codex 模型' : '选择 Claude 模型'}
            triggerLabel={subTriggerLabel}
            options={subItems.map((item) => ({
              id: item.id,
              name: item.name,
              note: item.resolvedModel && item.resolvedModel !== item.id ? item.resolvedModel : undefined,
            }))}
            disabled={busy}
            dropdownDisabled={subDisabled}
            refreshDisabled={false}
            busy={catalog.loading}
            error={catalog.error}
            emptyMessage="此 CLI 当前没有可见模型。"
            onSelect={(id) => {
              const model = subItems.find((m) => m.id === id);
              if (!model) return;
              onResetAction();
              onEditNative(provider, { model: id, effort: effortFor(model, choice.effort) });
            }}
            onRefresh={() => {
              onResetAction();
              catalog.refresh();
            }}
          />
        </div>

        <div className="field">
          <label className="field-label" htmlFor="native-effort">
            思考强度
          </label>
          <select
            id="native-effort"
            className="select"
            disabled={busy || subDisabled || !selected?.efforts.length}
            value={selected && choice.effort ? effortFor(selected, choice.effort) : choice.effort}
            onChange={(e) => {
              onResetAction();
              onEditNative(provider, { ...choice, effort: e.target.value });
            }}
          >
            <option value="">
              {subDisabled ? '—' : '跟随 CLI'}
              {selected?.defaultEffort ? `（默认 ${selected.defaultEffort}）` : ''}
            </option>
            {!selected && choice.effort && <option value={choice.effort}>{choice.effort}</option>}
            {selected?.efforts.map((effort) => (
              <option key={effort} value={effort}>
                {effort}
              </option>
            ))}
          </select>
        </div>
      </div>

      {provider === 'codex' && (
        <div>
          <div className="toggle-row">
            <div className="toggle-copy">
              <span className="toggle-title">请求 Codex Fast 档位</span>
              <span className="toggle-desc">优先请求快速响应档位，实际命中档位可在记录详情中查看</span>
            </div>
            <Switch
              checked={settings.fast}
              disabled={busy}
              label="请求 Codex Fast 档位"
              onChange={(checked) => onEdit('fast', checked)}
            />
          </div>
          <div className="toggle-row">
            <div className="toggle-copy">
              <span className="toggle-title">Codex 确认失败时改用自定义 API</span>
              <span className="toggle-desc">开启后仅在 Codex 订阅调用确认失败时回退到下方备用 API</span>
            </div>
            <Switch
              checked={settings.fallbackEnabled}
              disabled={busy}
              label="Codex 确认失败时改用自定义 API"
              onChange={(checked) => onEdit('fallbackEnabled', checked)}
            />
          </div>
        </div>
      )}
    </>
  );
}
