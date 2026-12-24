// Why a session of a new Worktree does not begin yet, above its composer.
import { useState } from "react";
import { CircleAlert } from "lucide-react";
import { isActive, prepareWorkspace, stopRun, type CommandRun } from "../../lib/flow";
import { reportFailure } from "../../lib/refusal";
import { useAppStore } from "../../store/app-store";
import { workspaceFlow } from "../../store/flow";
import { useProgress } from "../../store/progress";
import { useUI } from "../../store/ui-store";
import { Elapsed } from "../../ui/elapsed";
import { Button } from "../../ui/primitives";
import { runDetail } from "./run-words";
import { usePreparation } from "./use-preparation";

export function PrepareStrip({ workspace, session }: { workspace: string; session: string }) {
  const project = useAppStore((s) => s.projects.find((p) => p.workspaces.some((w) => w.id === workspace))?.id ?? "");
  const run = usePreparation(project, workspace);
  const queued = Boolean(useProgress(session).queued);
  const [busy, setBusy] = useState(false);
  if (!run) return null;

  async function act(title: string, step: () => Promise<unknown>) {
    setBusy(true);
    await step().catch((err) => reportFailure(title, err));
    // Also after a lost answer: it may have been done all the same.
    await workspaceFlow.reload(workspace);
    setBusy(false);
  }
  const active = isActive(run);
  return (
    <section
      aria-label="Worktree 준비"
      data-prepare={run.state}
      className="mb-2 flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-border bg-panel px-3 py-2 text-[12.5px]"
    >
      <div role="status" className="flex min-w-0 flex-1 basis-60 items-start gap-2 break-words">
        {active ? (
          <span aria-hidden className="ez-living-dot mt-[6px] h-2 w-2 shrink-0 rounded-full bg-status-running" />
        ) : (
          <CircleAlert size={14} aria-hidden className="mt-[3px] shrink-0 text-danger" />
        )}
        <span className="min-w-0">
          <span className="text-text">{active ? running(run, queued) : FAILED[run.state] ?? "Worktree 준비 명령을 끝내지 못했습니다."}</span>{" "}
          <span className="text-dim">
            {active ? run.started && <Elapsed since={run.started} className="tabular-nums" /> : `${runDetail(run)} ${next(queued)}`}
          </span>
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        <Button size="xs" variant="ghost" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "output", run: run.id })}>
          출력 보기
        </Button>
        {active ? (
          <Button size="xs" className="touch-hit" disabled={busy} onClick={() => void act("준비 명령을 멈추지 못했습니다", () => stopRun(run.id))}>
            멈추기
          </Button>
        ) : (
          <>
            <Button size="xs" className="touch-hit" disabled={busy} onClick={() => void act("건너뛰지 못했습니다", () => prepareWorkspace(workspace, "skip"))}>
              {queued ? "건너뛰고 보내기" : "건너뛰기"}
            </Button>
            <Button size="xs" variant="primary" className="touch-hit" disabled={busy} onClick={() => void act("준비 명령을 다시 실행하지 못했습니다", () => prepareWorkspace(workspace, "again"))}>
              다시 실행
            </Button>
          </>
        )}
      </div>
    </section>
  );
}

const running = (run: CommandRun, queued: boolean) =>
  `Worktree 준비 명령${run.state === "waiting" ? "이 차례를 기다리고 있습니다." : "을 실행하고 있습니다."} 끝나면 ${queued ? "첫 메시지를 보냅니다." : "메시지를 보낼 수 있습니다."}`;

const FAILED: Partial<Record<CommandRun["state"], string>> = {
  failed: "Worktree 준비 명령이 실패했습니다.",
  cancelled: "Worktree 준비 명령을 멈췄습니다.",
};

const next = (queued: boolean) => (queued ? "첫 메시지는 아직 보내지 않았습니다." : "준비하거나 건너뛰면 메시지를 보낼 수 있습니다.");
