import type { TaskDraft } from "../../lib/work";
import { useAppStore } from "../app-store";
import type { ListedNote, ListedTask } from "../work";
import { DRAWERS_CLOSED } from "./panels";
import type { UISlice } from "./state";

export type WorkTab = "list" | "board" | "calendar" | "notes";

/** A task or a note. `id` "" of a note is one that is being written. */
export interface WorkItem {
  kind: "task" | "note";
  project: string;
  id: string;
}

/**
 * The dialogs about a task or a note. Any screen opens them (the shell shows
 * them), one at a time.
 */
export type WorkDialog =
  /** A new task, filled with what is known; without a Project the dialog asks for it. */
  | { kind: "new"; project?: string; draft?: Partial<TaskDraft> }
  /** Give the task to a session, or schedule that; ask before it is deleted. */
  /** `fresh`: to a new session, also when one has it already. */
  | { kind: "assign"; task: ListedTask; fresh?: boolean }
  | { kind: "schedule"; task: ListedTask }
  /** Have the work of its session held against its criteria. */
  | { kind: "review"; task: ListedTask }
  /** Write down where the work of a session stands. */
  | { kind: "handoff"; session: string }
  | { kind: "remove"; task: ListedTask }
  | { kind: "remove-note"; note: Pick<ListedNote, "project" | "id" | "title"> };

/**
 * The 작업과 메모 screen: which part of it shows and what is open in it, and
 * the Project it is about (a filter of the user's: opening the screen keeps
 * it).
 */
export interface WorkSlice {
  workTab: WorkTab;
  /** "" for all Projects. */
  workProject: string;
  workItem: WorkItem | null;
  workDialog: WorkDialog | null;
  /** Opens the screen; with an item, that one in it, in a part that lists its kind unless `tab` says another. */
  openWork: (tab?: WorkTab, item?: WorkItem) => void;
  /** Shows another part of the screen and leaves open what is open. */
  setWorkTab: (tab: WorkTab) => void;
  setWorkProject: (project: string) => void;
  showWorkItem: (item: WorkItem | null) => void;
  setWorkDialog: (dialog: WorkDialog | null) => void;
}

const listing = (item: WorkItem | undefined, now: WorkTab): WorkTab => (item?.kind === "note" ? "notes" : item && now === "notes" ? "list" : now);

export const createWorkSlice: UISlice<WorkSlice> = (set) => ({
  workTab: "list",
  workProject: "",
  workItem: null,
  workDialog: null,
  openWork: (tab, item) =>
    set((s) => ({
      mainView: "work",
      workTab: tab ?? listing(item, s.workTab),
      workItem: item ?? null,
      // A filter that would hide what is opened gives way.
      workProject: item && s.workProject && s.workProject !== item.project ? "" : s.workProject,
      ...DRAWERS_CLOSED,
    })),
  setWorkTab: (workTab) => set({ workTab }),
  setWorkProject: (workProject) => set({ workProject }),
  showWorkItem: (workItem) => set({ workItem }),
  setWorkDialog: (workDialog) => set({ workDialog }),
});

/** The Project of the filter, unless it was unregistered since. */
export function useKnownProject(id: string): string {
  return useAppStore((s) => (s.projects.some((p) => p.id === id) ? id : ""));
}
