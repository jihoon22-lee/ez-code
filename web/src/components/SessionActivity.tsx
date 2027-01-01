// What a conversation pane shows of its session besides the run: the latest
// conversation compaction and the next retry of a failed model request (both
// from the session row), and the question before a compaction (one host for
// every menu that offers it, mounted by AppShell).

import { useEffect, useState } from "react";
import { AlertTriangle, Check, Loader2, RotateCw } from "lucide-react";
import { compactionNotice, retryView, startCountdown } from "../lib/session-activity";
import { cancelCompaction, confirmCompaction, SESSION_CONTROL_TERMS, useSessionControls } from "../lib/session-controls";
import type { SessionCompaction, SessionRetry } from "../lib/types";
import { cn } from "../lib/utils";
import { ConfirmDialog } from "../ui/confirm-dialog";

/** The latest compaction: in progress, done, or failed with the Native's message. Nothing when there is none. */
export function CompactionBanner({ compaction }: { compaction?: SessionCompaction }) {
  const notice = compactionNotice(compaction);
  if (!notice) return null;
  if (notice.tone === "error") {
    return (
      <div
        role="alert"
        data-compaction="failed"
        className="my-3 flex items-start gap-2 text-13"
      >
        <AlertTriangle size={14} className="mt-[3px] shrink-0 text-danger" />
        <div className="min-w-0 flex-1">
          <div className="font-medium text-danger">{notice.text}</div>
          {notice.detail && <div className="text-dim [overflow-wrap:anywhere]">{notice.detail}</div>}
        </div>
      </div>
    );
  }
  const running = notice.tone === "running";
  return (
    <div
      role="status"
      data-compaction={running ? "running" : "ended"}
      className="my-3 flex items-start gap-2 text-13 text-dim"
    >
      {running ? (
        <Loader2 size={13} className="mt-[3px] shrink-0 animate-spin text-status-running" />
      ) : (
        <Check size={13} className="mt-[3px] shrink-0" />
      )}
      <span className={cn("min-w-0 [overflow-wrap:anywhere]", running && "text-status-running")}>{notice.text}</span>
    </div>
  );
}

/**
 * The Native waits to try a failed model request again: which attempt, a
 * countdown to it and why. The countdown is kept out of the live region.
 */
export function RetryIndicator({ retry }: { retry: SessionRetry }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => startCountdown(retry.at, () => setNow(Date.now())), [retry.at]);
  const view = retryView(retry, now);
  return (
    <div
      role="status"
      data-session-retry={view.waiting ? "waiting" : "retrying"}
      className="my-3 flex items-start gap-2 text-13 text-warning"
    >
      <RotateCw size={13} className={cn("mt-[3px] shrink-0", !view.waiting && "animate-spin")} />
      <span className="min-w-0 [overflow-wrap:anywhere]">
        {view.label}
        {view.countdown && <span aria-hidden="true">{view.countdown}</span>}
        {view.reason && <span data-retry-reason className="block text-dim">{view.reason}</span>}
      </span>
    </div>
  );
}

/** Asks before compacting the conversation a menu named (`askCompaction`). */
export function CompactionConfirm() {
  const sessionKey = useSessionControls((s) => s.confirmCompaction);
  return (
    <ConfirmDialog
      open={Boolean(sessionKey)}
      onOpenChange={(open) => {
        if (!open) cancelCompaction();
      }}
      title={SESSION_CONTROL_TERMS.compactTitle}
      description={SESSION_CONTROL_TERMS.compactText}
      confirmLabel={SESSION_CONTROL_TERMS.compactConfirm}
      cancelLabel={SESSION_CONTROL_TERMS.compactCancel}
      onConfirm={async () => {
        await confirmCompaction();
      }}
    />
  );
}
