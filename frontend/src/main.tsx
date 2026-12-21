import { Moon, Settings as SettingsIcon, Sun } from 'lucide-react';
import { useCallback, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { Agents } from './Agents';
import { useAppearance } from './Appearance';
import { ErrorBoundary } from './components/ErrorBoundary';
import { ZheerLogo } from './icons';
import { useShellData } from './lib/useShellData';
import { Models } from './Models';
import { Overview } from './Overview';
import { Records, type RecordFilter } from './Records';
import { Settings } from './Settings';
import { Segmented } from './Segmented';
import { Toaster } from './toast';
import { WindowControls, type DesktopWindow } from './WindowControls';
import { ConfirmDialog } from './ui';
import { useUpdateEvents } from './Update';
import './tokens.css';
import './titlebar.css';
import './components.css';
import './overlays.css';
import './pages.css';
import './views.css';
import './records/records.css';
import './records-settings.css';

type Page = 'overview' | 'agents' | 'models' | 'records' | 'settings';

function App({ desktopWindow }: { desktopWindow?: DesktopWindow }) {
  useUpdateEvents();
  const appearance = useAppearance();
  const shell = useShellData();
  const [page, setPage] = useState<Page>('overview');
  const [modelsDirty, setModelsDirty] = useState(false);
  const [pendingNav, setPendingNav] = useState<{ page: Page; recordFilter?: RecordFilter } | null>(null);
  const [recordFilter, setRecordFilter] = useState<{ filter: RecordFilter; key: number }>({
    filter: 'conversations',
    key: 0,
  });

  const { refreshShell, unread } = shell;

  const commitNav = useCallback(
    (next: Page, filter?: RecordFilter) => {
      if (next === 'records') {
        setRecordFilter((prev) => ({ filter: filter ?? 'conversations', key: prev.key + 1 }));
      }
      setPage(next);
      refreshShell(false);
    },
    [refreshShell],
  );

  const navigateTo = useCallback(
    (next: Page, filter?: RecordFilter) => {
      if (next === page) {
        if (next === 'records' && (filter || unread > 0)) {
          commitNav(next, filter);
        }
        return;
      }
      if (page === 'models' && modelsDirty) {
        setPendingNav({ page: next, recordFilter: filter });
        return;
      }
      commitNav(next, filter);
    },
    [commitNav, modelsDirty, page, unread],
  );

  const forceRefreshShell = useCallback(() => {
    refreshShell(true);
  }, [refreshShell]);

  const agents = shell.plugins.filter((p) => p.kind !== 'integration' && p.id !== 'orca');
  const enabledCount = agents.filter((p) => p.enabled).length;
  const totalCount = agents.length;
  const isDark = appearance.state?.theme === 'dark';

  return (
    <>
      <header className="topbar">
        <div className="topbar-inner">
          <div className="titlebar-start">
            <div className="brand" title="Agent Title Manager">
              <span className="brand-mark">
                <ZheerLogo size={24} />
              </span>
              <span className="brand-name">Agent Title Manager</span>
            </div>
            <div className="titlebar-space" aria-hidden="true" />
          </div>

          <Segmented as="nav" className="topnav" aria-label="主导航" value={page === 'settings' ? undefined : page}>
            <button
              type="button"
              data-segment="overview"
              className="nav-btn"
              aria-current={page === 'overview' ? 'page' : undefined}
              onClick={() => navigateTo('overview')}
            >
              概览
            </button>
            <button
              type="button"
              data-segment="agents"
              className="nav-btn"
              aria-current={page === 'agents' ? 'page' : undefined}
              onClick={() => navigateTo('agents')}
            >
              Agent
            </button>
            <button
              type="button"
              data-segment="models"
              className="nav-btn"
              aria-current={page === 'models' ? 'page' : undefined}
              onClick={() => navigateTo('models')}
            >
              模型
            </button>
            <button
              type="button"
              data-segment="records"
              className="nav-btn"
              aria-current={page === 'records' ? 'page' : undefined}
              onClick={() => navigateTo('records')}
            >
              <span>记录</span>
              {unread > 0 && <span className="nav-count">{unread}</span>}
            </button>
          </Segmented>

          <div className="titlebar-end">
            <div className="titlebar-space" aria-hidden="true" />
            <div className="topbar-right">
              {unread > 0 ? (
                <button
                  type="button"
                  className="status-chip warn"
                  title="查看新提醒"
                  onClick={() => navigateTo('records', 'attention')}
                >
                  <span className="status-dot warn" />
                  <span>{unread}<span className="status-detail"> 条新提醒</span></span>
                </button>
              ) : (
                <button
                  type="button"
                  className="status-chip"
                  title="查看已启用的 Agent"
                  onClick={() => navigateTo('agents')}
                >
                  <span className={`status-dot ${enabledCount > 0 ? 'ok' : 'off'}`} />
                  {totalCount > 0 ? (
                    <span><span className="status-detail">Agent </span>{enabledCount}/{totalCount}</span>
                  ) : <span className="status-detail">读取中</span>}
                </button>
              )}

              <button
                type="button"
                className="icon-btn"
                title="切换浅色/深色外观"
                aria-label="切换浅色或深色外观"
                onClick={() => void appearance.toggleLightDark()}
              >
                {isDark ? <Sun size={16} aria-hidden="true" /> : <Moon size={16} aria-hidden="true" />}
              </button>

              <button
                type="button"
                className={`settings-trigger ${page === 'settings' ? 'active' : ''}`}
                aria-current={page === 'settings' ? 'page' : undefined}
                aria-label="应用设置"
                onClick={() => navigateTo('settings')}
              >
                <SettingsIcon size={15} aria-hidden="true" />
                <span>设置</span>
              </button>
            </div>
            {desktopWindow && <WindowControls desktopWindow={desktopWindow} />}
          </div>
        </div>
      </header>

      <div className="app-content">
        {page === 'overview' && (
          <Overview
            plugins={shell.plugins}
            settings={shell.settings}
            unread={unread}
            onNavigate={navigateTo}
            onRefreshShell={forceRefreshShell}
          />
        )}
        {page === 'agents' && <Agents onChanged={shell.refreshPlugins} />}
        {page === 'models' && <Models onSaved={shell.onSettingsSaved} onDirtyChange={setModelsDirty} />}
        {page === 'records' && (
          <Records
            key={recordFilter.key}
            initialFilter={recordFilter.filter}
            unread={unread}
            onOpened={shell.setUnread}
            onChanged={shell.onRecordsMutated}
          />
        )}
        {page === 'settings' && <Settings appearance={appearance} />}
      </div>

      <Toaster />

      {pendingNav && (
        <ConfirmDialog
          title="放弃未保存的模型修改？"
          confirmLabel="放弃并离开"
          danger
          onCancel={() => setPendingNav(null)}
          onConfirm={() => {
            const target = pendingNav;
            setPendingNav(null);
            setModelsDirty(false);
            commitNav(target.page, target.recordFilter);
          }}
        >
          <p>当前页面的模型配置尚未保存，离开后修改将被还原。</p>
        </ConfirmDialog>
      )}
    </>
  );
}

const runtimePath = '/wails/runtime.js';
void import(/* @vite-ignore */ runtimePath)
  .catch(() => undefined)
  .then((runtime: { Window: DesktopWindow } | undefined) => {
    createRoot(document.getElementById('root')!).render(
      <ErrorBoundary>
        <App desktopWindow={runtime?.Window} />
      </ErrorBoundary>,
    );
  });
