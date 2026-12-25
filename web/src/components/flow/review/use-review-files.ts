// The files of each comparison: with the commit the work began at, and what is
// not committed.
import { useEffect, useMemo, useState } from "react";
import { fetchChanges } from "../../../lib/flow";
import { useWorkspaceFlow, workspaceFlow } from "../../../store/flow";
import { useWorkspaceGit, workspaceGit, type GitChange } from "../../../store/workspace-git";
import type { ReviewFile } from "./FileList";
import { useRead } from "../../../lib/use-read";

export type ReviewView = "base" | "open";

/** A changed text is what a file here usually is, so nothing is said of it. */
const STATUS: Readonly<Record<string, string>> = { added: "추가", untracked: "새 파일", deleted: "삭제", "type-changed": "종류 바뀜", conflicted: "충돌" };

const NO_FILES: ReviewFile[] = [];
const open = (list: readonly GitChange[] | undefined, side: "staged" | "unstaged") => (list ?? []).map(({ path, status }): ReviewFile => ({ path, side, status: STATUS[status] }));

export function useReviewFiles(workspace: string, view: ReviewView | undefined) {
  const flow = useWorkspaceFlow(workspace);
  const git = useWorkspaceGit(workspace);
  const base = flow.data?.base ?? "";
  // The files as they are have one name; without it every answer may be about others.
  const tree = flow.data?.tree ?? flow.data;
  const changes = useRead(view === "base" && base ? `${workspace} ${base}` : "", tree, (signal) => fetchChanges(workspace, base, signal));

  // What was read before may be from before a change nobody told of.
  const reload = () => void Promise.all([workspaceFlow.reload(workspace), workspaceGit.reload(workspace)]);
  const [fresh, setFresh] = useState("");
  useEffect(() => {
    void workspaceGit.reload(workspace);
    void workspaceFlow.reload(workspace).then(() => setFresh(workspace));
  }, [workspace]);

  const files = useMemo((): ReviewFile[] => {
    if (view === "base") return changes.data?.files.map(({ path, status, added, deleted }) => ({ path, side: "base", status: STATUS[status], added, deleted })) ?? NO_FILES;
    return [...open(git.data?.staged, "staged"), ...open(git.data?.unstaged, "unstaged")];
  }, [view, changes.data, git.data]);

  /** What to show when nobody said: the commits of the work, if there are any now. */
  const usual: ReviewView | undefined = fresh !== workspace || flow.loading ? undefined : flow.data?.ahead ? "base" : "open";
  const read = view === "base" ? (base ? changes : flow) : git;
  return {
    flow: flow.data,
    git: git.data,
    usual,
    base,
    files,
    /** The list is not all of it. */
    more: Boolean(view === "base" ? changes.data?.more : git.data?.truncated),
    loaded: read.data !== undefined,
    loading: flow.loading || git.loading || changes.loading,
    error: read.error,
    /** Another one when the files may have changed. */
    revision: view === "base" ? tree : git.data,
    reload,
  };
}
