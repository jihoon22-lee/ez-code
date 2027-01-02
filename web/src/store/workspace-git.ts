// A workspace's Git status, read once for everything that shows it (the Git
// panel, the review dialog, the file tree's change marks, the count in the
// title line and at the tool's name, the composer's @git-diff). All of them see a newer status when
// the Daemon reports a change in the workspace, and when the event stream
// comes back after a break, during which such reports were missed.
import { useCallback, useMemo, useSyncExternalStore } from "react";
import { api } from "../lib/api";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { streamBus } from "./app-store";

export interface GitChange {
  path: string;
  status: string;
  staged?: boolean;
}

/** GET /api/workspaces/{id}/git */
export interface GitStatus {
  /** False for a folder that is not a Git repository. */
  available?: boolean;
  branch?: string;
  ahead?: number;
  behind?: number;
  branches?: string[];
  changes?: GitChange[];
  staged?: GitChange[];
  unstaged?: GitChange[];
  conflicts?: string[];
  /** There are more changes than these lists hold. */
  truncated?: boolean;
  commits?: { hash: string; subject: string; author: string; date: string }[];
}

export const workspaceGit = createKeyedQuery<GitStatus>((workspace, signal) =>
  api<GitStatus>(`/api/workspaces/${encodeURIComponent(workspace)}/git`, { signal }),
);

streamBus.onWorkspaceChanged((event) => workspaceGit.invalidate(event.workspace));
streamBus.onResync(() => workspaceGit.invalidateAll());

/** What is said of a changed file, by the state the Daemon tells. */
export const CHANGE_WORDS: Readonly<Record<string, string>> = {
  added: "추가", untracked: "새 파일", modified: "수정", deleted: "삭제", "type-changed": "종류 바뀜", conflicted: "충돌",
};

/** The status of a workspace for a component; an empty id reads nothing. */
export function useWorkspaceGit(workspace: string): QueryState<GitStatus> {
  const subscribe = useCallback((listener: () => void) => workspaceGit.subscribe(workspace, listener), [workspace]);
  return useSyncExternalStore(subscribe, () => workspaceGit.get(workspace));
}

/** Every changed path of a status, staged or not. */
export function changedPaths(status: GitStatus | undefined): string[] {
  if (!status) return [];
  return (status.changes ?? [...(status.staged ?? []), ...(status.unstaged ?? [])]).map((change) => change.path);
}

export interface ChangeCount {
  files: number;
  /** There are more than were counted. */
  more: boolean;
  /** "3", "2,000+". */
  count: string;
  /** "3개", "2,000개 이상". */
  says: string;
}

/** How many files have changed in a workspace; nothing when none has. */
export function useChangeCount(workspace: string): ChangeCount | undefined {
  const { data } = useWorkspaceGit(workspace);
  return useMemo(() => {
    const files = new Set(changedPaths(data)).size;
    if (!data?.available || files === 0) return undefined;
    const count = files.toLocaleString("ko-KR");
    return data.truncated ? { files, more: true, count: `${count}+`, says: `${count}개 이상` } : { files, more: false, count, says: `${count}개` };
  }, [data]);
}
