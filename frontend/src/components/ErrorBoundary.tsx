import { AlertTriangle, Home, RefreshCw } from 'lucide-react';
import React from 'react';

interface ErrorBoundaryProps {
  children: React.ReactNode;
  onReload?: () => void;
}

interface ErrorBoundaryState {
  hasError: boolean;
  error: Error | null;
}

export class ErrorBoundary extends React.Component<ErrorBoundaryProps, ErrorBoundaryState> {
  constructor(props: ErrorBoundaryProps) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return { hasError: true, error };
  }

  componentDidCatch(error: Error, errorInfo: React.ErrorInfo): void {
    console.error('[ErrorBoundary] Uncaught render error:', error, errorInfo);
  }

  private handleReload = () => {
    if (this.props.onReload) {
      this.props.onReload();
      return;
    }
    window.location.reload();
  };

  render() {
    if (!this.state.hasError) {
      return this.props.children;
    }

    const detail = this.state.error?.message?.trim();

    return (
      <div
        className="dm-shell-bg flex min-h-screen items-center justify-center px-4 py-12 text-white"
        role="alert"
        data-testid="error-boundary-fallback"
      >
        <div className="w-full max-w-[480px] rounded-2xl border border-[#ef5350]/35 bg-gradient-to-b from-[#151824] to-[#0a0c12] p-7 text-center shadow-[0_24px_60px_rgba(0,0,0,0.65)]">
          <div className="mx-auto mb-4 flex h-12 w-12 items-center justify-center rounded-2xl border border-[#ef5350]/40 bg-[#ef5350]/15 text-[#ff8a87]">
            <AlertTriangle className="h-6 w-6" />
          </div>
          <h1 className="m-0 text-xl font-black tracking-tight text-white">页面渲染出现异常</h1>
          <p className="mt-2 mb-0 text-xs leading-relaxed text-white/65">
            抱歉，当前界面遇到意外错误，已阻止白屏崩溃。你可以尝试刷新页面或返回首页继续使用。
          </p>
          {detail && (
            <div className="mt-4 rounded-xl border border-white/10 bg-[#07080d] px-3 py-2 text-left text-[11px] text-[#ffb3b1] mono break-all">
              {detail}
            </div>
          )}
          <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
            <button type="button" className="dm-btn sm" onClick={this.handleReload}>
              <RefreshCw className="h-3.5 w-3.5" />
              刷新页面
            </button>
            <a
              href="/"
              className="btn secondary sm"
              onClick={() => this.setState({ hasError: false, error: null })}
            >
              <Home className="h-3.5 w-3.5" />
              返回首页
            </a>
          </div>
        </div>
      </div>
    );
  }
}
