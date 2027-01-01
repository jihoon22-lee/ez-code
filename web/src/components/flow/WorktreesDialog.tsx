// The Worktrees ez-code made for a Project: those in use first, and those that
// were put away folded below them.
import { useCallback, useEffect, useState, type ReactNode } from "react";
import { ArrowUpRight, ChevronRight, Copy, FolderArchive, FolderGit2 } from "lucide-react";
import { copyText } from "../../lib/clipboard";
import { fetchWorktrees, type ProjectWorktree } from "../../lib/flow";
import { cn, workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWorkStore } from "../../store/work";
import { refusalText } from "../../store/work-actions";
import { Modal } from "../../ui/dialog";
import { Button, IconButton } from "../../ui/primitives";
import { Trouble } from "../work/detail-parts";
import { StatusMark } from "../work/parts";
import { Reading } from "./form-parts";
import { sessionsOf } from "./SessionChoice";
import { fullSources, worktreeName, worktreeState, WORKTREES_OPEN } from "./worktree-words";

export { ReclaimDialog } from "./ReclaimDialog";

export function WorktreesDialog({ project: id, onClose }: { project: string; onClose: () => void }) {
  const project = useAppStore((s) => s.projects.find((p) => p.id === id));
  const { trees, error, again } = useWorktrees(id, project?.workspaces.length ?? 0);
  const [showKept, setShowKept] = useState(false);
  const used = trees?.filter((t) => t.status !== "archived") ?? [];
  const kept = trees?.filter((t) => t.status === "archived") ?? [];
  const full = fullSources(used).flatMap((source) => project?.workspaces.find((w) => w.id === source) ?? []);

  return (
    <Modal open onOpenChange={onClose} title="Worktree 목록" description={project?.name} className="max-w-xl">
      <div className="space-y-3 text-[12.5px]">
        {error && <Trouble text={`Worktree 목록을 읽지 못했습니다. ${error}`} action="다시 시도" onAction={again} />}
        {!trees && !error && <Reading>Worktree를 확인하는 중…</Reading>}
        {full.map((source) => (
          <p key={source.id} className="rounded-md border border-warning/35 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
            {workspaceLabel(source)}에서 만든 Worktree가 {WORKTREES_OPEN}개여서 새로 만들 수 없습니다. 쓰지 않는 Worktree를 정리하세요.
          </p>
        ))}
        {trees && !used.length && <p className="py-1 text-dim">사용 중인 Worktree가 없습니다. 새 세션을 시작하거나 작업을 맡길 때 새 Worktree를 고르면 여기에 보입니다.</p>}
        {used.length > 0 && <ul className="rounded-lg border border-border bg-bg">{used.map((tree) => <Row key={tree.id} project={id} tree={tree} actions={<Actions project={id} tree={tree} />} />)}</ul>}
        {kept.length > 0 && (
          <div className="space-y-2">
            <button type="button" aria-expanded={showKept} onClick={() => setShowKept(!showKept)} className="touch-hit inline-flex cursor-pointer items-center gap-1 text-[12px] text-dim hover:text-text">
              <ChevronRight size={13} aria-hidden className={cn("transition-transform motion-reduce:transition-none", showKept && "rotate-90")} /> 정리한 Worktree {kept.length}개
            </button>
            {showKept && <ul className="rounded-lg border border-border bg-bg">{kept.map((tree) => <Row key={tree.id} project={id} tree={tree} />)}</ul>}
          </div>
        )}
      </div>
    </Modal>
  );
}

function Row({ project, tree, actions }: { project: string; tree: ProjectWorktree; actions?: ReactNode }) {
  const { text, why } = worktreeState(tree);
  const { task, directory } = tree;
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-border px-3 py-2.5 first:border-t-0">
      <div className="min-w-0 flex-1 basis-64 space-y-1">
        <p className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 font-mono text-text">
            <FolderGit2 size={13} aria-hidden className="shrink-0 text-faint" />
            <span className="min-w-0 break-all">{worktreeName(tree)}</span>
          </span>
          <span className="text-[12px] text-dim">{text}</span>
        </p>
        {why && <p className="text-[12px] text-warning">{why}</p>}
        {task && (
          <button type="button" onClick={() => leaveTo(() => useUI.getState().openWork(undefined, { kind: "task", project, id: task.id }))} className="touch-hit flex max-w-full cursor-pointer items-center gap-1.5 text-left text-dim hover:text-text">
            <StatusMark status={task.status} size={12} />
            <span className="min-w-0 truncate">
              #{task.number} {task.title}
            </span>
          </button>
        )}
        <p className="flex min-w-0 items-center gap-1 text-[12px] text-faint">
          <span className="min-w-0 truncate font-mono" title={directory}>
            {directory}
          </span>
          <IconButton aria-label={`${worktreeName(tree)} 경로 복사`} title="경로 복사" className="h-6 w-6" onClick={() => void copyText(directory, "경로를")}>
            <Copy size={11} aria-hidden />
          </IconButton>
        </p>
      </div>
      {actions}
    </li>
  );
}

function Actions({ project, tree }: { project: string; tree: ProjectWorktree }) {
  const { workspace } = tree;
  const name = worktreeName(tree);
  const open = () => {
    if (!workspace) return;
    // The conversation that works there; without one, what is in it.
    const [session] = sessionsOf(workspace, useAppStore.getState().sessions, useWorkStore.getState().bySession);
    const ui = useUI.getState();
    leaveTo(() => (session ? ui.openSession(session.key) : ui.openToolFor(project, workspace, "git")));
  };
  return (
    <div className="flex gap-1.5">
      {workspace && (
        <Button size="xs" className="touch-hit" aria-label={`${name} 열기`} onClick={open}>
          <ArrowUpRight size={12} aria-hidden /> 열기
        </Button>
      )}
      {worktreeState(tree).can && (
        <Button size="xs" className="touch-hit" aria-label={`${name} 정리`} onClick={() => useUI.getState().setFlowDialog({ kind: "reclaim", worktree: tree })}>
          <FolderArchive size={12} aria-hidden /> 정리
        </Button>
      )}
    </div>
  );
}

/** Shows something of the app itself: this dialog goes, and what it was opened over. */
function leaveTo(show: () => void) {
  const ui = useUI.getState();
  ui.setFlowDialog(null);
  ui.setWorkDialog(null);
  ui.setProjectSettingsId(null);
  show();
}

/** Read when the dialog opens and when a Workspace of the Project came or went (`count`). */
function useWorktrees(project: string, count: number) {
  const [state, setState] = useState<{ trees?: ProjectWorktree[]; error: string }>({ error: "" });
  const read = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const trees = await fetchWorktrees(project, signal);
        setState({ trees, error: "" });
      } catch (err) {
        if (!signal?.aborted) setState((now) => ({ ...now, error: refusalText(err) }));
      }
    },
    [project],
  );
  useEffect(() => {
    const abort = new AbortController();
    void read(abort.signal);
    return () => abort.abort();
  }, [read, count]);
  return { ...state, again: () => void read() };
}
