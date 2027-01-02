// A commit or a push that runs the Git hooks of its repository, where the user
// began it: what is printed while it goes on, and why it did not come about.
import { useState } from "react";
import { ChevronRight, X } from "lucide-react";
import { cn } from "../../lib/utils";
import { reportFailure } from "../../lib/refusal";
import { closeHookRun, stopHookRun, useGitHooks, useHookRun, useShowsHookRun, type HookRun } from "../../store/hook-runs";
import { useUI } from "../../store/ui-store";
import { Ago, Elapsed } from "../../ui/elapsed";
import { intoView } from "../../ui/form";
import { LINK } from "../../ui/link";
import { IconButton } from "../../ui/primitives";
import { FixButton } from "./FixButton";
import { MarkIcon, StepButton } from "./FlowRow";
import { Printed } from "./Printed";
import { usePlace } from "./workspace-of";

const GOES_ON: Record<HookRun["step"], string> = {
  commit: "커밋하면서 Hook을 실행하는 중",
  push: "푸시하면서 Hook을 실행하는 중",
  github: "GitHub에 PR을 만드는 중",
};

interface Props {
  workspace: string;
  /** Who is to mend it. */
  session?: string;
  /** Comes into view when hooks begin and when they end: for a form that is longer than the screen. */
  reveal?: boolean;
  className?: string;
}

/** Nothing where no hooks run or ran. */
export function HookRunBox({ workspace, session, reveal, className }: Props) {
  useShowsHookRun(workspace);
  const run = useHookRun(workspace);
  if (!run || run.state === "stopped") return null;
  return (
    <section
      key={`${run.id} ${run.state}`}
      ref={reveal ? intoView : undefined}
      aria-label="Git Hook"
      data-hook-run={run.state}
      className={cn("scroll-mt-4 space-y-1.5 text-13 touch:space-y-[12px]", className)}
    >
      {run.state === "running" ? (
        <GoesOn workspace={workspace} run={run} />
      ) : run.state === "failed" ? (
        <Failed workspace={workspace} session={session} run={run} />
      ) : (
        <Through run={run} />
      )}
    </section>
  );
}

const Output = ({ run }: { run: HookRun }) => <Printed output={run.output} cut={run.cut} className="max-h-40" />;

const PutAway = ({ run }: { run: HookRun }) => (
  // What a finger can press around it is not to make a narrow panel scroll sideways.
  <IconButton size="24" title="Hook 출력 닫기" className="touch:mr-[2px]" onClick={() => closeHookRun(run)}>
    <X size={13} />
  </IconButton>
);

function Failed({ workspace, session, run }: { workspace: string; session?: string; run: HookRun }) {
  return (
    <>
      <div className="flex items-start gap-2 touch:gap-[12px]">
        <MarkIcon mark="bad" className="mt-[3px]" />
        <div className="flex min-w-0 flex-1 flex-wrap items-start justify-between gap-x-3 gap-y-2 touch:gap-y-[12px]">
          <p className="min-w-0 flex-1 basis-48 break-words text-text">
            <span role="status">{run.message}</span> {run.ended !== undefined && <Ago at={run.ended} className="text-12 text-dim" />}
          </p>
          <FixButton workspace={workspace} session={session} failed={{ hook: run }} />
        </div>
        <PutAway run={run} />
      </div>
      {run.output && <Output run={run} />}
    </>
  );
}

function GoesOn({ workspace, run }: { workspace: string; run: HookRun }) {
  const [stopping, setStopping] = useState(false);
  async function stop() {
    setStopping(true);
    try {
      await stopHookRun(workspace, run);
    } catch (err) {
      reportFailure("중지하지 못했습니다", err);
      setStopping(false);
    }
  }
  return (
    <>
      <div className="flex min-h-24px items-center gap-2">
        <MarkIcon mark="run" />
        <p className="min-w-0 flex-1 text-text">
          <span role="status">{GOES_ON[run.step]}</span> <Elapsed since={run.started} className="text-12 tabular-nums text-dim" />
        </p>
        {/* What GitHub was asked for is not taken back. */}
        {run.step !== "github" && (
          <StepButton disabled={stopping} onClick={() => void stop()}>
            {stopping ? "중지하는 중…" : "중지"}
          </StepButton>
        )}
      </div>
      {run.output && <Output run={run} />}
    </>
  );
}

/** What was printed by one that went through is there for whoever wants to see it. */
function Through({ run }: { run: HookRun }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <div className="flex items-center gap-2 touch:gap-[12px]">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
          className="flex min-h-24px min-w-0 flex-1 touch:min-h-[44px] cursor-pointer items-center gap-1 text-left text-12 text-dim hover:text-text"
        >
          <ChevronRight size={13} aria-hidden className={cn("shrink-0 transition-transform motion-reduce:transition-none", open && "rotate-90")} />
          Hook 출력
        </button>
        <PutAway run={run} />
      </div>
      {open && <Output run={run} />}
    </>
  );
}

/** Says before a commit that hooks will not run, with the way to change that. Nothing in a repository without one, or where they run. */
export function SkippedHooks({ workspace }: { workspace: string }) {
  const { project } = usePlace(workspace);
  const off = project && !project.gitHooks;
  const { data, error } = useGitHooks(off ? workspace : "");
  if (!off || (data ? data.commit.length === 0 : error === undefined)) return null;
  return (
    <p className="flex flex-wrap items-center gap-x-2 text-12 text-dim touch:pt-[7px]">
      <span className="min-w-0 break-words">{data ? `커밋 Hook(${data.commit.join(", ")})은 실행하지 않습니다.` : "저장소의 Git Hook을 확인하지 못했습니다. 있어도 실행하지 않습니다."}</span>
      <button type="button" className={LINK} onClick={() => useUI.getState().askHooks({ project: project.id })}>
        Hook 켜기
      </button>
    </p>
  );
}
