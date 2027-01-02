import type { CommandRun, ProjectWorktree, PullCheck, PullRequest } from "../../lib/flow";
import type { HookRun, ProjectRemoval } from "../../lib/wire.gen";
import type { UISlice } from "./state";

/** A run of a check the user registered, what GitHub checked on a pull request, or a commit or a push that Git or a hook ended. */
export type FailedCheck =
  | { run: Pick<CommandRun, "id" | "name"> }
  | { pull: Pick<PullRequest, "repository" | "number" | "head">; check: PullCheck }
  | { hook: Pick<HookRun, "id" | "step"> };

/** The dialogs on the way of a change. Any screen opens them, one at a time. */
export type FlowDialog =
  /** What a run of a command printed. `session`: as for a review. */
  | { kind: "output"; run: string; session?: string }
  /** The preparation and the checks of a Project. */
  | { kind: "commands"; project: string }
  /**
   * The changes of a Workspace with comments on their lines, which go to
   * `session`, or to one the dialog lets the user pick. `since` says what is
   * compared: the commit the work began at, or what is not committed. `card`:
   * the task whose card it was opened from, for the steps that go on there.
   */
  | { kind: "review"; workspace: string; session?: string; since?: "base" | "open"; card?: string }
  | { kind: "pull"; workspace: string; task?: string; card?: string }
  | { kind: "merge"; workspace: string; task?: string }
  /** A prompt about a failed check, to be looked at and sent. */
  | { kind: "failure"; workspace: string; failed: FailedCheck; session?: string }
  /** `then`: what it was opened from, which comes back when it is closed. */
  | { kind: "worktrees"; project: string; then?: FlowDialog }
  | { kind: "reclaim"; worktree: ProjectWorktree; then?: FlowDialog }
  /** Taking a Project off the list, or one Workspace of it. `look`: what was just found in its way. */
  | { kind: "removal"; project: string; workspace?: string; look?: ProjectRemoval };

export interface FlowSlice {
  flowDialog: FlowDialog | null;
  setFlowDialog: (dialog: FlowDialog | null) => void;
}

export const createFlowSlice: UISlice<FlowSlice> = (set) => ({
  flowDialog: null,
  setFlowDialog: (flowDialog) => set({ flowDialog }),
});
