// The live part of a shell tool card in the transcript: the end of the
// output a running command has printed (the Daemon streams it about once a
// second) and the control that moves the command to the background. Rendered
// inside transcript rows (see lib/transcript-rows.test.ts).

import { useLayoutEffect, useRef } from "react";
import { SendToBack } from "lucide-react";
import { SESSION_CONTROL_TERMS } from "../lib/session-control-features";
import { cn } from "../lib/utils";

/** How close to the end (px) the reader counts as following it. */
const FOLLOW_GAP = 8;

/** The session's offer to move its blocking tool to the background: one request at a time per session. */
export interface ShellBackground {
  pending: boolean;
  run: () => void;
}

/**
 * A command's output in a bounded box. While the command runs (`live`) the
 * box stays on its last line as output arrives, unless the reader scrolled up
 * inside it. Long lines wrap: nothing scrolls sideways on a narrow screen.
 */
export function ShellOutput({ text, live }: { text: string; live: boolean }) {
  const ref = useRef<HTMLPreElement>(null);
  const following = useRef(true);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && live && following.current) el.scrollTop = el.scrollHeight;
  }, [text, live]);
  return (
    <pre
      ref={ref}
      data-shell-output={live ? "live" : undefined}
      onScroll={(e) => {
        const el = e.currentTarget;
        following.current = el.scrollHeight - el.scrollTop - el.clientHeight <= FOLLOW_GAP;
      }}
      className={cn(
        "p-2 rounded bg-code-bg border border-border text-[11.5px] leading-relaxed font-mono text-dim",
        "whitespace-pre-wrap [overflow-wrap:anywhere] overflow-x-hidden overflow-y-auto max-h-60",
      )}
    >
      {text}
    </pre>
  );
}

/** "백그라운드로 전환": disabled with "전환하는 중…" while the request is out. */
export function BackgroundButton({ pending, onClick }: { pending: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      data-background-tool
      disabled={pending}
      aria-busy={pending || undefined}
      onClick={onClick}
      className="inline-flex items-center gap-1.5 h-7 pointer-coarse:h-9 px-2.5 rounded-md border border-border bg-panel2 text-[11.5px] font-medium text-text hover:bg-panel3 cursor-pointer whitespace-nowrap disabled:opacity-60 disabled:cursor-default"
    >
      <SendToBack size={12} className="shrink-0" />
      {pending ? SESSION_CONTROL_TERMS.backgroundPending : SESSION_CONTROL_TERMS.background}
    </button>
  );
}
