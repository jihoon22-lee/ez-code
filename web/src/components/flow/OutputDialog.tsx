// What a run of a command printed, live while it runs.
import { useLayoutEffect, useRef, useState } from "react";
import { Copy, RotateCw, Square } from "lucide-react";
import { copyText } from "../../lib/clipboard";
import { isActive, isFailure, prepareWorkspace, runCheck, stopRun, type CommandOutput, type CommandRun } from "../../lib/flow";
import { workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useWorkspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { FailureNote, FixButton } from "./FixButton";
import { RunState } from "./RunState";
import { runDetail } from "./run-words";
import { isGone, useRunOutput } from "./use-run-output";

export function OutputDialog({ run: id, session, onClose }: { run: string; session?: string; onClose: () => void }) {
  const { answer, error, read } = useRunOutput(id);
  const run = answer?.run;
  const project = useAppStore((s) => s.projects.find((p) => p.id === run?.project));
  const workspace = project?.workspaces.find((w) => w.id === run?.workspace);
  return (
    <Modal
      open
      onOpenChange={(open) => !open && onClose()}
      title={run ? `${run.kind === "prepare" ? "준비 명령" : run.name} 출력` : "출력"}
      description={workspace && `${project!.name}, ${workspaceLabel(workspace)}`}
      className="max-w-3xl"
    >
      <div className="space-y-2.5">
        {Boolean(error) && (
          <div className="flex flex-wrap items-center gap-2">
            <FormError>{isGone(error) ? "이 실행의 출력은 남아 있지 않습니다. 오래된 실행 기록은 지워집니다." : refusalText(error)}</FormError>
            {!answer && !isGone(error) && <Button onClick={read}>다시 시도</Button>}
          </div>
        )}
        {answer ? (
          <>
            <RunState run={answer.run} />
            {runDetail(answer.run) && <p className="text-[12.5px] text-text break-words">{runDetail(answer.run)}</p>}
            <Printed answer={answer} />
            <Actions answer={answer} here={Boolean(workspace)} session={session} read={read} />
          </>
        ) : (
          !error && <p className="py-6 text-center text-[12.5px] text-dim">출력을 읽는 중…</p>
        )}
      </div>
    </Modal>
  );
}

/** Closer to the end than this is at the end: a zoomed page scrolls by parts of a pixel. */
const END_GAP = 4;

/** Outside text, shown as it is. The view stays at the end while more comes, unless the user has scrolled up. */
function Printed({ answer: { run, output, cut } }: { answer: CommandOutput }) {
  const box = useRef<HTMLPreElement>(null);
  const atEnd = useRef(true);
  useLayoutEffect(() => {
    if (box.current && atEnd.current) box.current.scrollTop = box.current.scrollHeight;
  }, [output]);
  if (!output) return <p className="rounded-md border border-border bg-bg px-3 py-6 text-center text-[12.5px] text-dim">{isActive(run) ? "아직 출력이 없습니다." : "출력이 없습니다."}</p>;
  return (
    <div>
      {cut && <p className="mb-1 text-[12px] text-dim">앞부분은 생략했습니다.</p>}
      <pre
        ref={box}
        tabIndex={0}
        role="region"
        aria-label="출력"
        onScroll={(e) => {
          const { scrollHeight, scrollTop, clientHeight } = e.currentTarget;
          atEnd.current = scrollHeight - scrollTop - clientHeight <= END_GAP;
        }}
        className="max-h-[52dvh] overflow-y-auto rounded-md border border-border bg-bg px-3 py-2.5 font-mono text-[12px] leading-relaxed text-text whitespace-pre-wrap wrap-anywhere"
      >
        {output}
      </pre>
    </div>
  );
}

const rerun = (run: CommandRun) => (run.kind === "prepare" ? prepareWorkspace(run.workspace, "again") : runCheck(run.workspace, run.command));

/** `here`: the Workspace is still registered, so that something can run in it. */
function Actions({ answer: { run, output }, here, session, read }: { answer: CommandOutput; here: boolean; session?: string; read: () => void }) {
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const { data: flow } = useWorkspaceFlow(here && run.kind === "check" && isFailure(run) ? run.workspace : "");
  // An older run says nothing about the files as they are now: what failed since is in the card.
  // What was read while it still ran does not know what becomes of it.
  const last = flow?.checks.find((c) => c.run?.id === run.id && isFailure(c.run));
  async function act(step: () => Promise<unknown>) {
    setBusy(true);
    setProblem("");
    try {
      await step();
    } catch (err) {
      setProblem(refusalText(err));
    }
    setBusy(false);
    read();
  }
  return (
    <>
      {last && <FailureNote failed={{ run }} retry={last.retry} className="text-13 text-dim" />}
      <FormError>{problem}</FormError>
      <DialogActions>
        <Button variant="ghost" className="mr-auto" disabled={!output} onClick={() => void copyText(output, "출력을")}>
          <Copy size={13} /> 복사
        </Button>
        {isActive(run) ? (
          <Button variant="danger" disabled={busy} onClick={() => void act(() => stopRun(run.id))}>
            <Square size={11} className="fill-current" /> 멈추기
          </Button>
        ) : (
          here && (
            <Button
              disabled={busy}
              onClick={() =>
                void act(async () => {
                  const next = await rerun(run);
                  useUI.getState().setFlowDialog({ kind: "output", run: next.id, session });
                })
              }
            >
              <RotateCw size={13} /> 다시 실행
            </Button>
          )
        )}
        {last && <FixButton primary size="md" workspace={run.workspace} session={session} failed={{ run }} retry={last.retry} />}
      </DialogActions>
    </>
  );
}
