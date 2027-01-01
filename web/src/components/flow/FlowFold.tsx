import { useEffect, useRef } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "../../lib/utils";
import { usePull, useWorkspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { useFold } from "../work/use-folds";
import { flowLine } from "./flow-words";
import { FlowCard } from "./FlowCard";

/** The flow of a Workspace over its Git panel. Folded, one line says how far it is. */
export function FlowFold({ workspace, session }: { workspace: string; session?: string }) {
  const [folded, fold] = useFold("git flow");
  const { data } = useWorkspaceFlow(workspace);
  const { view } = usePull(data);
  const card = useRef<HTMLElement>(null);
  const target = useUI((s) => (s.flowTarget?.workspace === workspace ? s.flowTarget : null));
  useEffect(() => {
    if (target && folded) fold(false);
  }, [target, folded, fold]);
  useEffect(() => {
    if (!target || folded || !data) return;
    useUI.getState().clearFlowTarget();
    const row = card.current?.querySelector<HTMLElement>(`[data-flow-row="${target.row}"]`);
    if (row) pointOut(row);
  }, [target, folded, data]);
  return (
    // For a finger the heading is a row of its own, so far from the first button
    // below it that neither takes a touch meant for the other.
    <section ref={card} aria-label="변경과 PR" className="space-y-1.5 max-md:space-y-[12px] pointer-coarse:space-y-[12px]">
      <button
        type="button"
        aria-expanded={!folded}
        onClick={() => fold(!folded)}
        className="flex w-full min-w-0 max-md:min-h-[44px] pointer-coarse:min-h-[44px] cursor-pointer items-center gap-1 text-left text-[12px] text-dim hover:text-text"
      >
        <ChevronRight size={13} aria-hidden className={cn("shrink-0 transition-transform motion-reduce:transition-none", !folded && "rotate-90")} />
        <span className="shrink-0 font-semibold">변경과 PR</span>
        {folded && data && <span className="ml-1 min-w-0 truncate">{flowLine(data, data.login ? view : undefined)}</span>}
      </button>
      {!folded && <FlowCard workspace={workspace} session={session} />}
    </section>
  );
}

/** Brings a row in sight, has it stand out for a moment and gives it the focus: its buttons come next. */
function pointOut(row: HTMLElement) {
  row.scrollIntoView({ block: "nearest" });
  row.dataset.found = "";
  setTimeout(() => delete row.dataset.found, 1800);
  // After the sheet of a phone has taken it.
  requestAnimationFrame(() => row.focus({ preventScroll: true }));
}
