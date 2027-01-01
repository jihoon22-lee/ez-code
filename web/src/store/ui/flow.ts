import type { ProjectWorktree, PullCheck } from "../../lib/flow";
import type { UISlice } from "./state";

/** The dialogs on the way of a change. Any screen opens them, one at a time. */
export type FlowDialog =
  /** What a run of a command printed. */
  | { kind: "output"; run: string }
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
  | { kind: "failure"; workspace: string; repository?: string; number: number; check: PullCheck; session?: string }
  | { kind: "worktrees"; project: string }
  | { kind: "reclaim"; worktree: ProjectWorktree };

export interface FlowSlice {
  flowDialog: FlowDialog | null;
  setFlowDialog: (dialog: FlowDialog | null) => void;
}

export const createFlowSlice: UISlice<FlowSlice> = (set) => ({
  flowDialog: null,
  setFlowDialog: (flowDialog) => set({ flowDialog }),
});
