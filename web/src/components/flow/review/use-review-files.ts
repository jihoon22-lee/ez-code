// The files of each comparison: with the commit the work began at, and what is
// not committed.
import { useEffect, useMemo } from "react";
import { fetchChanges, type BaseChange } from "../../../lib/flow";
import { useWorkspaceFlow, workspaceFlow } from "../../../store/flow";
import { useWorkspaceGit, workspaceGit, type GitChange } from "../../../store/workspace-git";
import type { ReviewFile } from "./FileList";
import { useRead } from "./use-read";

export type ReviewView = "base" | "open";

const STATUS: Record<BaseChange["status"], string | undefined> = { added: "추가", modified: undefined, deleted: "삭제", "type-changed": "종류 바뀜" };

const NO_FILES: ReviewFile[] = [];
const open = (list: readonly GitChange[] | undefined, side: "staged" | "unstaged") => (list ?? []).map(({ path, status }): ReviewFile => ({ path, side, status }));

export function useReviewFiles(workspace: string, view: ReviewView | undefined) {
  const flow = useWorkspaceFlow(workspace);
  const git = useWorkspaceGit(workspace);
  const base = flow.data?.base ?? "";
  const changes = useRead(view === "base" && base ? `${workspace} ${base}` : "", flow.data?.tree, (signal) => fetchChanges(workspace, base, signal));

  // What was read before may be from before a change nobody told of.
  const reload = () => void Promise.all([workspaceFlow.reload(workspace), workspaceGit.reload(workspace)]);
  useEffect(() => {
    void workspaceFlow.reload(workspace);
    void workspaceGit.reload(workspace);
  }, [workspace]);

  const files = useMemo((): ReviewFile[] => {
    if (view === "base") return changes.data?.files.map(({ path, status, added, deleted }) => ({ path, side: "base", status: STATUS[status], added, deleted })) ?? NO_FILES;
    return [...open(git.data?.staged, "staged"), ...open(git.data?.unstaged, "unstaged")];
  }, [view, changes.data, git.data]);

  const read = view === "base" ? (base ? changes : flow) : git;
  return {
    flow: flow.data,
    git: git.data,
    base,
    files,
    /** The list is not all of it. */
    more: view === "base" && Boolean(changes.data?.more),
    loaded: read.data !== undefined,
    loading: flow.loading || git.loading || changes.loading,
    error: read.error,
    /** Another object or name when the files may have changed. */
    revision: view === "base" ? flow.data?.tree : git.data,
    reload,
  };
}
