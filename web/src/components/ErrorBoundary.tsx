import { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RotateCw } from "lucide-react";
import { isChunkLoadError } from "../lib/chunk-error";

interface Props {
  children: ReactNode;
  scope?: string;
  compact?: boolean;
  /**
   * A crash is shown until this changes (the workspace the tools belong to):
   * a healthy tree is not remounted by it, unlike a React `key`, which would
   * reset a terminal that has nothing wrong.
   */
  resetKey?: string;
  /**
   * For a dialog: the message covers the page like the dialog did, and
   * "닫기" closes the dialog (the caller unmounts it, which resets this boundary).
   */
  onClose?: () => void;
}

interface State {
  error: Error | null;
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  componentDidUpdate(prev: Props) {
    if (this.state.error && prev.resetKey !== this.props.resetKey) this.setState({ error: null });
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(`[ez-code ErrorBoundary:${this.props.scope ?? "root"}]`, error, info.componentStack);
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    const chunkErr = isChunkLoadError(error);
    const message = (
      <div
        role="alert"
        className={
          this.props.onClose
            ? "flex flex-col items-center justify-center gap-2 p-6 text-center bg-panel text-text rounded-xl border border-border2 shadow-2xl max-w-md"
            : this.props.compact
              ? "flex flex-col items-center justify-center gap-2 p-6 text-center bg-bg text-text h-full"
              : "flex flex-col items-center justify-center gap-3 p-8 text-center bg-bg text-text h-screen w-screen"
        }
      >
        <div className="w-10 h-10 rounded-xl bg-danger/15 text-danger flex items-center justify-center">
          <AlertTriangle size={20} />
        </div>
        <div className="space-y-1 max-w-md">
          <div className="text-14 font-semibold">
            {chunkErr ? "앱이 새 버전으로 업데이트되었습니다" : `${this.props.scope ?? "화면"} 렌더링 중 오류가 발생했습니다`}
          </div>
          <p className="text-13 text-dim break-words">
            {chunkErr
              ? "새 정적 번들을 불러오기 위해 페이지를 새로고침하세요."
              : error.message || "알 수 없는 오류입니다."}
          </p>
        </div>
        <div className="flex items-center gap-2 pt-1">
          {!chunkErr && (
            <button
              type="button"
              onClick={() => this.setState({ error: null })}
              className="touch-hit h-32px px-3 rounded-md text-13 font-medium bg-panel2 text-text border border-border hover:bg-panel3 cursor-pointer"
            >
              다시 시도
            </button>
          )}
          {this.props.onClose && (
            <button
              type="button"
              onClick={this.props.onClose}
              className="touch-hit h-32px px-3 rounded-md text-13 font-medium bg-panel2 text-text border border-border hover:bg-panel3 cursor-pointer"
            >
              닫기
            </button>
          )}
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="touch-hit inline-flex items-center gap-1.5 h-32px px-3 rounded-md text-13 font-medium bg-accent text-accent-fg hover:opacity-90 cursor-pointer"
          >
            <RotateCw size={13} />
            새로고침
          </button>
        </div>
      </div>
    );
    // A dialog's message sits over the page instead of replacing the pane it was opened in.
    return this.props.onClose ? <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-scrim">{message}</div> : message;
  }
}
