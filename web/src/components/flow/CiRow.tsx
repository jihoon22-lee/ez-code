// What GitHub checks on the pull request, and the way back to the agent for
// one that failed.
import { useState } from "react";
import { ChevronRight, ExternalLink } from "lucide-react";
import type { PullCheck, PullRequest } from "../../lib/flow";
import { cn } from "../../lib/utils";
import { Elapsed } from "../../ui/elapsed";
import { ciName } from "./failed-check";
import { FailureNote, FixButton } from "./FixButton";
import { ciState, ciText, sortedChecks, type Mark } from "./flow-words";
import { FlowRow, MarkIcon } from "./FlowRow";

const LOOK: Record<PullCheck["state"], { mark: Mark; text: string }> = {
  waiting: { mark: "run", text: "대기 중" },
  running: { mark: "run", text: "실행 중" },
  passed: { mark: "ok", text: "통과" },
  failed: { mark: "bad", text: "실패" },
  cancelled: { mark: "none", text: "취소됨" },
  skipped: { mark: "none", text: "건너뜀" },
};
const MARK = { none: "none", running: "run", passed: "ok", failed: "bad" } as const;

export function CiRow({ workspace, session, pull }: { workspace: string; session?: string; pull: PullRequest }) {
  const [open, setOpen] = useState(false);
  const checks = sortedChecks(pull.runs);
  // Those that need the user, or that are awaited, are always there.
  const first = checks.filter((c) => c.state !== "passed" && c.state !== "skipped");
  const rest = checks.length - first.length;
  return (
    <FlowRow
      name="CI"
      mark={MARK[ciState(pull)]}
      list={
        checks.length > 0 && (
          <div className="space-y-2">
            <ul className="space-y-2 empty:hidden">
              {(open ? checks : first).map((c) => (
                <CiLine key={`${c.workflow} ${c.name} ${c.job}`} workspace={workspace} session={session} pull={pull} check={c} />
              ))}
            </ul>
            {rest > 0 && (
              <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="touch-hit inline-flex cursor-pointer items-center gap-1 text-[12px] hover:text-text">
                <ChevronRight size={12} aria-hidden className={cn("transition-transform motion-reduce:transition-none", open && "rotate-90")} /> {open ? "통과한 검사 접기" : `통과한 검사 ${rest}개`}
              </button>
            )}
          </div>
        )
      }
    >
      {ciText(pull)}
    </FlowRow>
  );
}

function CiLine({ workspace, session, pull, check }: { workspace: string; session?: string; pull: PullRequest; check: PullCheck }) {
  const { mark, text } = LOOK[check.state];
  const name = ciName(check);
  const failed = check.state === "failed" && { pull, check };
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
      <span className="flex min-w-0 flex-1 basis-40 items-baseline gap-1.5">
        <MarkIcon mark={mark} size={12} className="translate-y-0.5" />
        <span className="min-w-0 break-words break-keep">
          <span className="text-text">{name}</span> {text}
          {check.state === "running" && check.started ? (
            <>
              , <Elapsed since={check.started} className="tabular-nums" />
            </>
          ) : null}
          {failed && check.note && <span className="block text-[12px]">{check.note}</span>}
          {failed && <FailureNote failed={failed} className="text-12" />}
        </span>
      </span>
      <span className="flex items-center gap-3">
        {failed && <FixButton workspace={workspace} session={session} failed={failed} />}
        {check.url && (
          <a href={check.url} target="_blank" rel="noopener noreferrer" data-native-menu="" aria-label={`${name} GitHub에서 보기`} title="GitHub에서 보기" className="touch-hit text-faint hover:text-text">
            <ExternalLink size={12} aria-hidden />
          </a>
        )}
      </span>
    </li>
  );
}
