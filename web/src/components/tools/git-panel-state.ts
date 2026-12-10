// State of the Git panel that outlives one mount of it.
//
// The panel itself is mounted once per workspace (keyed by the workspace id),
// so its status, stash list, selection and open confirmations can never be a
// previous workspace's. An unfinished commit message is the one thing worth
// keeping across a switch: it is kept here per workspace and comes back only
// in the workspace it was typed for.

export const COMMIT_DRAFT_LIMIT = 24;

export function createCommitDrafts(limit = COMMIT_DRAFT_LIMIT) {
  const drafts = new Map<string, string>();
  return {
    get(workspace: string): string {
      return drafts.get(workspace) ?? "";
    },
    /** Keeps the message for this workspace; an empty one (committed or cleared) is forgotten. */
    set(workspace: string, message: string) {
      drafts.delete(workspace);
      if (!workspace || !message) return;
      drafts.set(workspace, message);
      // Bounded: the workspace written longest ago goes first.
      while (drafts.size > limit) drafts.delete(drafts.keys().next().value as string);
    },
  };
}

export const commitDrafts = createCommitDrafts();
