import { Unplug } from "lucide-react";
import { CUT_RUN } from "../lib/conversation-format";

/**
 * Shown at the end of a conversation whose last run ended with its Provider
 * process (a Daemon or Provider restart). The session reads "중단됨", which
 * alone would say the user stopped it.
 */
export function CutRunNotice() {
  return (
    <div
      data-run-cut
      role="note"
      className="my-3 flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-[12px] leading-relaxed text-dim"
    >
      <Unplug size={14} className="mt-0.5 shrink-0 text-warning" />
      <p>
        <span className="font-medium text-text">{CUT_RUN.label}</span>
        <span> · {CUT_RUN.text}</span>
      </p>
    </div>
  );
}
