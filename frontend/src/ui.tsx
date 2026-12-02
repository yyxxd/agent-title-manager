import { AlertCircle } from 'lucide-react';
import { useEffect, useId, useState, type ReactNode } from 'react';
import { Modal } from './components/Modal';
import { errorText, isAbortError } from './rpc';
import { toast } from './toast';

export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // 剪贴板 API 不可用时使用兜底方案。
    }
  }
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.style.position = 'fixed';
  textarea.style.top = '-9999px';
  textarea.style.left = '-9999px';
  textarea.style.opacity = '0';
  textarea.style.pointerEvents = 'none';
  document.body.appendChild(textarea);
  textarea.focus();
  textarea.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    document.body.removeChild(textarea);
  }
}

export function Switch({
  checked,
  disabled,
  label,
  onChange,
}: {
  checked: boolean;
  disabled?: boolean;
  label: string;
  onChange: (next: boolean) => void;
}) {
  return (
    <button
      type="button"
      className="switch"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
    >
      <span className="switch-thumb" />
    </button>
  );
}

export function StatusNotice({ error, message }: { error?: string; message?: string }) {
  if (error) {
    return (
      <div className="notice-banner error" role="alert">
        <span className="notice-banner-left">
          <AlertCircle size={15} aria-hidden="true" />
          <span>{error}</span>
        </span>
      </div>
    );
  }
  if (message) {
    return (
      <div className="notice-banner" role="status">
        <span className="notice-banner-left">{message}</span>
      </div>
    );
  }
  return null;
}

export function ConfirmDialog({
  title,
  children,
  confirmLabel,
  danger,
  busy,
  error,
  onCancel,
  onConfirm,
}: {
  title: string;
  children: ReactNode;
  confirmLabel: string;
  danger?: boolean;
  busy?: boolean;
  error?: string;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const titleId = useId();
  return (
    <Modal
      title={title}
      titleId={titleId}
      busy={busy}
      onClose={onCancel}
      footer={
        <>
          <button type="button" className="btn btn-sm" disabled={busy} onClick={onCancel}>
            取消
          </button>
          <button
            type="button"
            className={`btn btn-sm ${danger ? 'btn-danger' : 'btn-primary'}`}
            disabled={busy}
            onClick={onConfirm}
          >
            {confirmLabel}
          </button>
        </>
      }
    >
      {children}
      {error && (
        <div className="modal-error-slot">
          <StatusNotice error={error} />
        </div>
      )}
    </Modal>
  );
}

export function useLoad<T>(
  load: (signal: AbortSignal) => Promise<T>,
  key: string | number,
  { retainValue = false } = {},
): { value?: T; error?: string; loading: boolean } {
  const [state, setState] = useState<{ key: string | number; value?: T; error?: string }>();
  useEffect(() => {
    const controller = new AbortController();
    load(controller.signal).then(
      (value) => {
        if (!controller.signal.aborted) setState({ key, value });
      },
      (error: unknown) => {
        if (!controller.signal.aborted && !isAbortError(error)) {
          setState((previous) => ({
            key,
            value: retainValue ? previous?.value : undefined,
            error: errorText(error),
          }));
        }
      },
    );
    return () => {
      controller.abort();
    };
    // 调用方负责保证 load 与 key 生命周期一致，避免每次渲染重复请求。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, retainValue]);
  const settled = state?.key === key;
  return settled
    ? { value: state.value, error: state.error, loading: false }
    : { value: retainValue ? state?.value : undefined, loading: true };
}

export class InlineActionError extends Error {}

type ActionFeedback = {
  success?: 'toast' | 'inline' | 'silent';
  failure?: 'toast' | 'inline';
};

export function useAction() {
  const [status, setStatus] = useState<{ busy: boolean; error?: string; message?: string }>({ busy: false });
  return {
    ...status,
    reset: () => setStatus({ busy: false }),
    async run(action: () => Promise<string | void>, feedback: ActionFeedback = {}) {
      setStatus({ busy: true });
      try {
        const message = await action();
        const mode = feedback.success ?? 'inline';
        setStatus({ busy: false, message: mode === 'inline' ? message || undefined : undefined });
        if (mode === 'toast' && message) toast.success(message);
      } catch (error) {
        if (isAbortError(error)) {
          setStatus({ busy: false });
          return;
        }
        const text = errorText(error);
        const mode = error instanceof InlineActionError ? 'inline' : feedback.failure ?? 'inline';
        setStatus({ busy: false, error: mode === 'inline' ? text : undefined });
        if (mode === 'toast') toast.error(text);
      }
    },
  };
}
