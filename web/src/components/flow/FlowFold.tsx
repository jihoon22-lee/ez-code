import { useEffect } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "../../lib/utils";
import { usePull, useWorkspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { useFold } from "../work/use-folds";
import { flowLine } from "./flow-words";
import { FlowCard } from "./FlowCard";
import { NextStep } from "./NextStep";

/** The flow of a Workspace over its Git panel. Folded, one line says how far it is and has the button that goes on. */
export function FlowFold({ workspace, session }: { workspace: string; session?: string }) {
  const [folded, fold] = useFold("git flow");
  const { data } = useWorkspaceFlow(workspace);
  const { view } = usePull(data);
  const wanted = useUI((s) => s.flowTarget?.workspace === workspace && !s.flowTarget.card);
  useEffect(() => {
    if (wanted && folded) fold(false);
  }, [wanted, folded, fold]);
  return (
    // For a finger the heading is a row of its own, so far from the first button
    // below it that neither takes a touch meant for the other.
    <section aria-label="변경과 PR" className="space-y-1.5 max-md:space-y-[12px] pointer-coarse:space-y-[12px]">
      {/* It can take the focus of its button for the next step when that goes. */}
      <div tabIndex={-1} className="flex items-center gap-2">
        <button
          type="button"
          data-flow-fold=""
          aria-expanded={!folded}
          onClick={() => fold(!folded)}
          className="flex min-w-0 flex-1 max-md:min-h-[44px] pointer-coarse:min-h-[44px] cursor-pointer items-center gap-1 text-left text-[12px] text-dim hover:text-text"
        >
          <ChevronRight size={13} aria-hidden className={cn("shrink-0 transition-transform motion-reduce:transition-none", !folded && "rotate-90")} />
          <span className="shrink-0 font-semibold">변경과 PR</span>
          {folded && data && <span className="ml-1 min-w-0 truncate">{flowLine(data, data.login ? view : undefined)}</span>}
        </button>
        {folded && <NextStep workspace={workspace} />}
      </div>
      {!folded && <FlowCard workspace={workspace} session={session} />}
    </section>
  );
}
