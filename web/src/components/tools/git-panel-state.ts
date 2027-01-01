// State of the Git panel that outlives one mount of it.
//
// The panel itself is mounted once per workspace (keyed by the workspace id),
// so its status, stash list, selection and open confirmations can never be a
// previous workspace's. Two things are kept here per workspace across a
// switch, and come back only in the workspace they belong to: an unfinished
// commit message, and a commit or a remote action (fetch, pull, push) still
// running, so its progress is shown again and it cannot be started twice.

/** What came of a commit, wherever it was made. */
export const committedText = (hash = "") => `커밋했습니다${hash && ` (${hash})`}`;

export const COMMIT_DRAFT_LIMIT = 24;

export function createCommitDrafts(limit = COMMIT_DRAFT_LIMIT) {
  const drafts = new Map<string, string>();
  const listeners = new Set<() => void>();
  return {
    get(workspace: string): string {
      return drafts.get(workspace) ?? "";
    },
    /** Keeps the message for this workspace; an empty one (committed or cleared) is forgotten. */
    set(workspace: string, message: string) {
      drafts.delete(workspace);
      if (workspace && message) {
        drafts.set(workspace, message);
        // Bounded: the workspace written longest ago goes first.
        while (drafts.size > limit) drafts.delete(drafts.keys().next().value as string);
      }
      for (const fn of listeners) fn();
    },
    subscribe(fn: () => void): () => void {
      listeners.add(fn);
      return () => void listeners.delete(fn);
    },
  };
}

export const commitDrafts = createCommitDrafts();

export type RemoteAction = "fetch" | "pull" | "push";

/** What runs in one workspace: a commit, a remote action, or both. */
export interface GitRunning {
  commit: boolean;
  remote: RemoteAction | "";
}

const IDLE: GitRunning = { commit: false, remote: "" };

export function createGitOperations() {
  const running = new Map<string, GitRunning>();
  const listeners = new Set<() => void>();
  const put = (workspace: string, next: GitRunning) => {
    if (!next.commit && !next.remote) running.delete(workspace);
    else running.set(workspace, next);
    for (const fn of listeners) fn();
  };
  const ops = {
    /** The same object until something changes there (what useSyncExternalStore needs). */
    get(workspace: string): GitRunning {
      return running.get(workspace) ?? IDLE;
    },
    subscribe(fn: () => void): () => void {
      listeners.add(fn);
      return () => void listeners.delete(fn);
    },
    /**
     * Runs `work` as the workspace's commit or remote action, which is shown
     * as running until it settles, whichever panel is mounted meanwhile.
     * False, and nothing run, while one of the same kind runs there already.
     * A failure of `work` is passed on.
     */
    async run(workspace: string, kind: "commit" | RemoteAction, work: () => Promise<void>): Promise<boolean> {
      const now = ops.get(workspace);
      if (!workspace || (kind === "commit" ? now.commit : now.remote)) return false;
      put(workspace, kind === "commit" ? { ...now, commit: true } : { ...now, remote: kind });
      try {
        await work();
      } finally {
        const after = ops.get(workspace);
        put(workspace, kind === "commit" ? { ...after, commit: false } : { ...after, remote: "" });
      }
      return true;
    },
  };
  return ops;
}

export const gitOperations = createGitOperations();
