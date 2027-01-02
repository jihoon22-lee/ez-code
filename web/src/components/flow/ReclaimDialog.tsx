// Putting a Worktree away. Its folder is moved, not deleted: the dialog says
// what is only there, and afterwards where it is.
import { useCallback, useEffect, useState } from "react";
import { Copy, FolderArchive, List } from "lucide-react";
import { copyText } from "../../lib/clipboard";
import { reclaimWorktree, reviewWorktree, type ProjectWorktree } from "../../lib/flow";
import { useAppStore } from "../../store/app-store";
import { usePull, useWorkspaceFlow } from "../../store/flow";
import type { FlowDialog } from "../../store/ui/flow";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { Reading, Warnings } from "./form-parts";
import { flowRow } from "./next-focus";
import { onlyHere, worktreeName } from "./worktree-words";
import { usePlace } from "./workspace-of";

export function ReclaimDialog({ worktree, then, onClose }: { worktree: ProjectWorktree; then?: FlowDialog; onClose: () => void }) {
  const { project } = usePlace(worktree.source);
  const review = useReview(worktree);
  const [kept, setKept] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function reclaim() {
    if (busy || !review.read) return;
    setBusy(true);
    setError("");
    try {
      setKept((await reclaimWorktree(worktree, review.revision)).directory);
    } catch (err) {
      setError(refusalText(err, "응답을 받지 못했습니다. 다시 누르면 정리됐는지 확인하고 하던 일을 이어서 합니다."));
      // What was looked at may have changed. Where it cannot be read any more
      // (it was put away after all), the same request again says so.
      await review.again();
    }
    setBusy(false);
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="Worktree 정리" description={worktreeName(worktree)} returnFocus={(was) => was ?? flowRow("정리")}>
      <div className="space-y-3.5 text-13 text-dim">
        {kept ? (
          <Kept directory={kept} />
        ) : (
          <>
            <p>폴더를 작업 경로 목록에서 빼고 보관합니다. 파일과 커밋은 지우지 않습니다.</p>
            {review.moved ? (
              <p>폴더는 지난번에 이미 옮겼습니다. 등록만 지우면 끝납니다.</p>
            ) : review.read ? (
              worktree.workspace && <Contents workspace={worktree.workspace} />
            ) : review.error ? (
              <Trouble text={review.error} action="다시 시도" onAction={() => void review.again()} />
            ) : (
              <Reading>남은 변경을 확인하는 중…</Reading>
            )}
            <FormError>{error}</FormError>
          </>
        )}
        <DialogActions>
          {project && (
            <Button variant="ghost" className="mr-auto" disabled={busy} onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id, then })}>
              <List size={13} aria-hidden /> Worktree 목록
            </Button>
          )}
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            {kept ? "닫기" : "취소"}
          </Button>
          {!kept && (
            <Button variant="primary" disabled={busy || !review.read} onClick={() => void reclaim()}>
              <FolderArchive size={13} aria-hidden /> {busy ? "정리하는 중…" : "정리"}
            </Button>
          )}
        </DialogActions>
      </div>
    </Modal>
  );
}

/** What is in the folder and in no other place, and which sessions go from the list with it. */
function Contents({ workspace }: { workspace: string }) {
  const { data: flow, error } = useWorkspaceFlow(workspace);
  const { view } = usePull(flow);
  const sessions = useAppStore((s) => s.sessions.filter((row) => row.workspace === workspace && !row.parentNative && !row.archived).length);
  const only = flow ? onlyHere(flow, view?.pull) : [];
  const notes = [
    only.length > 0 && `이 폴더에만 있는 내용: ${only.join(", ")}. 보관한 폴더에 그대로 남습니다.`,
    error !== undefined && !flow && "커밋하지 않은 변경이 있는지 확인하지 못했습니다. 있으면 보관한 폴더에 그대로 남습니다.",
    sessions > 0 && `이 작업 경로의 세션 ${sessions}개가 ez-code의 목록에서 사라집니다. 대화 기록은 Provider에 남습니다.`,
  ].filter((note) => typeof note === "string");
  return (
    <>
      {flow && !only.length && <p>커밋하지 않은 변경이나 푸시하지 않은 커밋이 없습니다.</p>}
      <Warnings>{notes}</Warnings>
    </>
  );
}

function Kept({ directory }: { directory: string }) {
  return (
    <div role="status" className="space-y-2">
      <p className="text-text">Worktree를 정리했습니다. 폴더는 아래 경로에 그대로 있습니다.</p>
      <div className="flex items-start gap-2 rounded-md border border-border bg-bg py-1.5 pl-2.5 pr-1.5">
        <code className="min-w-0 flex-1 break-all py-0.5 text-12 text-text">{directory}</code>
        <Button size="24" onClick={() => void copyText(directory, "경로를")}>
          <Copy size={11} aria-hidden /> 복사
        </Button>
      </div>
    </div>
  );
}

/** What is there, as the Daemon will compare it when the Worktree is put away. An old answer stays while a newer one cannot be had. */
function useReview(tree: ProjectWorktree) {
  const [state, setState] = useState({ read: false, moved: false, revision: "", error: "" });
  const { source, id } = tree;
  const read = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const { revision = "", moved = false } = await reviewWorktree({ source, id }, signal);
        setState({ read: true, moved, revision, error: "" });
      } catch (err) {
        if (!signal?.aborted) setState((now) => ({ ...now, error: refusalText(err) }));
      }
    },
    [source, id],
  );
  useEffect(() => {
    const abort = new AbortController();
    void read(abort.signal);
    return () => abort.abort();
  }, [read]);
  return {
    ...state,
    again: () => {
      setState((now) => ({ ...now, error: "" }));
      return read();
    },
  };
}
