import { CircleAlert, CircleCheck, CircleSlash } from "lucide-react";
import { isActive, type CommandRun } from "../../lib/flow";
import { durationText } from "../../lib/progress";
import { cn } from "../../lib/utils";
import { Ago, Elapsed } from "../../ui/elapsed";
import { RUN_STATE } from "./run-words";

/** The state of a run as a shape and a colour. Its name stands beside it or is said by the caller. */
export function RunMark({ run, className }: { run: CommandRun; className?: string }) {
  if (isActive(run)) {
    return <span aria-hidden className={cn("h-2 w-2 shrink-0 rounded-full", run.state === "running" ? "bg-status-running ez-living-dot" : "border-2 border-status-running", className)} />;
  }
  const [Icon, tone] =
    run.state === "passed" ? [CircleCheck, "text-success"] : run.state === "failed" || run.state === "timeout" ? [CircleAlert, "text-danger"] : [CircleSlash, "text-faint"];
  return <Icon size={14} aria-hidden className={cn("shrink-0", tone, className)} />;
}

/** "실패, 12초 걸림, 3분 전" */
export function RunState({ run }: { run: CommandRun }) {
  const took = run.started && run.ended ? run.ended - run.started : undefined;
  return (
    <span data-run-state={run.state} className="inline-flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[12.5px] text-dim tabular-nums">
      <span className="inline-flex items-center gap-1.5">
        <RunMark run={run} />
        <span role="status" className="font-semibold text-text">
          {RUN_STATE[run.state]}
        </span>
      </span>
      {run.state === "running" && run.started && <Elapsed since={run.started} />}
      {took !== undefined && <span>{took < 1000 ? "1초 미만" : durationText(took)} 걸림</span>}
      {run.ended && <Ago at={run.ended} />}
    </span>
  );
}
