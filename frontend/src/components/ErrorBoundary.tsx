import { AlertCircle, RefreshCw } from 'lucide-react';
import { Component, type ReactNode } from 'react';

type State = {
  hasError: boolean;
};

export class ErrorBoundary extends Component<{ children: ReactNode }, State> {
  override state: State = { hasError: false };

  static getDerivedStateFromError(): State {
    return { hasError: true };
  }

  override render() {
    if (!this.state.hasError) return this.props.children;
    return (
      <div className="error-boundary" role="alert">
        <div className="card error-boundary-card">
          <div className="error-boundary-icon" aria-hidden="true">
            <AlertCircle size={20} />
          </div>
          <h1 className="error-boundary-title">页面加载遇到意外错误</h1>
          <p className="error-boundary-desc">
            本地数据未受影响，请重新加载界面继续使用。
          </p>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => window.location.reload()}
          >
            <RefreshCw size={14} aria-hidden="true" />
            <span>重新加载</span>
          </button>
        </div>
      </div>
    );
  }
}
