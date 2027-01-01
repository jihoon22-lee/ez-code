// The live part of a command in the transcript: the end of the output it has
// printed so far (the Daemon streams it about once a second) and the control
// that moves it to the background. Rendered inside transcript rows (see
// lib/transcript-rows.test.ts).

import { useLayoutEffect, useRef, type RefObject, type UIEvent } from "react";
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
 * Keeps the last line of a bounded box in sight while its text grows (`live`),
 * unless the reader scrolled up inside it (`onRead`).
 */
export function useEndInSight<E extends HTMLElement>(text: string, live: boolean, onRead?: () => void): { ref: RefObject<E | null>; onScroll: (e: UIEvent<E>) => void } {
  const ref = useRef<E>(null);
  const following = useRef(true);
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && live && following.current) el.scrollTop = el.scrollHeight;
  }, [text, live]);
  return {
    ref,
    onScroll: (e) => {
      const el = e.currentTarget;
      following.current = el.scrollHeight - el.scrollTop - el.clientHeight <= FOLLOW_GAP;
      if (live && !following.current) onRead?.();
    },
  };
}

/** A command's output in a bounded box. Long lines wrap: nothing scrolls sideways on a narrow screen. */
export function ShellOutput({ text, live, onRead }: { text: string; live: boolean; onRead?: () => void }) {
  return (
    <pre
      {...useEndInSight<HTMLPreElement>(text, live, onRead)}
      data-shell-output={live ? "live" : undefined}
      className={cn(
        "p-2 rounded bg-code-bg text-12 leading-relaxed font-mono text-dim",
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
      className="inline-flex shrink-0 items-center gap-1.5 min-h-24px max-md:min-h-[44px] pointer-coarse:min-h-[44px] text-12 text-accent enabled:hover:underline enabled:cursor-pointer whitespace-nowrap disabled:text-dim"
    >
      <SendToBack size={12} className="shrink-0" />
      {pending ? SESSION_CONTROL_TERMS.backgroundPending : SESSION_CONTROL_TERMS.background}
    </button>
  );
}
