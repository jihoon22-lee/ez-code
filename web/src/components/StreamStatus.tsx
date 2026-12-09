import { useEffect, useState } from "react";
import { WifiOff } from "lucide-react";
import { cn } from "../lib/utils";
import { reconnectEventStreamNow, useAppStore } from "../store/app-store";

const LABEL = {
  idle: { text: "연결 안 됨", title: "Daemon 실시간 연결 없음" },
  connecting: { text: "연결 중", title: "Daemon 실시간 연결 중" },
  open: { text: "연결됨", title: "Daemon 실시간 연결됨" },
  reconnecting: { text: "재연결 중", title: "Daemon 재연결 중" },
} as const;

/** Header dot: the live stream's real state. */
export function StreamIndicator() {
  const status = useAppStore((s) => s.stream.status);
  const label = LABEL[status];
  return (
    <span
      title={label.title}
      data-stream-status={status}
      className="inline-flex items-center gap-1.5 px-1.5 h-6 rounded-full text-[11px] text-faint"
    >
      <span
        className={cn(
          "h-1.5 w-1.5 rounded-full",
          status === "open" ? "bg-success" : status === "reconnecting" ? "bg-danger ez-living-dot" : "bg-warning",
        )}
      />
      <span className="hidden sm:inline">{label.text}</span>
    </span>
  );
}

/** Shown only after a live stream was lost, until a new one is open. */
export function StreamBanner() {
  const stream = useAppStore((s) => s.stream);
  const [now, setNow] = useState(() => Date.now());
  const reconnecting = stream.status === "reconnecting";
  useEffect(() => {
    if (!reconnecting) return;
    setNow(Date.now());
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [reconnecting, stream.retryAt]);
  if (!reconnecting) return null;
  const seconds = Math.ceil((stream.retryAt - now) / 1000);
  const waiting = stream.retryAt > 0 && seconds > 0;
  return (
    <div
      role="status"
      className="px-3 py-1.5 bg-danger/12 border-b border-danger/30 text-[12px] text-danger flex flex-wrap items-center justify-center gap-x-2 gap-y-1 shrink-0"
    >
      <WifiOff size={13} className="shrink-0" />
      <span>Daemon 연결이 끊겼습니다.</span>
      <span className="sr-only">다시 연결하고 있습니다.</span>
      {/* The countdown changes every second: kept out of the live region. */}
      <span className="text-dim" aria-hidden="true">
        {waiting ? `${seconds}초 후 다시 연결합니다 (${stream.attempt}번째 시도)` : "다시 연결하는 중…"}
      </span>
      {waiting && (
        <button
          type="button"
          onClick={reconnectEventStreamNow}
          className="underline underline-offset-2 hover:text-text cursor-pointer"
        >
          지금 다시 연결
        </button>
      )}
    </div>
  );
}
