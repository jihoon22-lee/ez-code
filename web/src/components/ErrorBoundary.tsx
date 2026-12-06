import { Component, type ErrorInfo, type ReactNode } from "react";
import { AlertTriangle, RotateCw } from "lucide-react";

interface Props {
  children: ReactNode;
  scope?: string;
  compact?: boolean;
}

interface State {
  error: Error | null;
}

function isChunkLoadError(err: Error): boolean {
  const msg = `${err.name} ${err.message}`.toLowerCase();
  return (
    msg.includes("dynamically imported module") ||
    msg.includes("loading chunk") ||
    msg.includes("failed to fetch") ||
    msg.includes("chunkloaderror")
  );
}

export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error(`[ez-code ErrorBoundary:${this.props.scope ?? "root"}]`, error, info.componentStack);
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;
    const chunkErr = isChunkLoadError(error);
    return (
      <div
        role="alert"
        className={
          this.props.compact
            ? "flex flex-col items-center justify-center gap-2 p-6 text-center bg-bg text-text h-full"
            : "flex flex-col items-center justify-center gap-3 p-8 text-center bg-bg text-text h-screen w-screen"
        }
      >
        <div className="w-10 h-10 rounded-xl bg-danger/15 text-danger flex items-center justify-center">
          <AlertTriangle size={20} />
        </div>
        <div className="space-y-1 max-w-md">
          <div className="text-[14px] font-semibold">
            {chunkErr ? "앱이 새 버전으로 업데이트되었습니다" : `${this.props.scope ?? "화면"} 렌더링 중 오류가 발생했습니다`}
          </div>
          <p className="text-[12.5px] text-dim break-words">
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
              className="h-8 px-3 rounded-md text-[12.5px] font-medium bg-panel2 text-text border border-border hover:bg-panel3 cursor-pointer"
            >
              다시 시도
            </button>
          )}
          <button
            type="button"
            onClick={() => window.location.reload()}
            className="inline-flex items-center gap-1.5 h-8 px-3 rounded-md text-[12.5px] font-medium bg-accent text-accent-fg hover:opacity-90 cursor-pointer"
          >
            <RotateCw size={13} />
            새로고침
          </button>
        </div>
      </div>
    );
  }
}
