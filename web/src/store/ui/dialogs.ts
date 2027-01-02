import type { PresetDraft } from "../../lib/presets";
import type { UISlice } from "./state";

export type CollabAction = "review" | "compare" | "handoff" | "worktree";

/** Where a session's menu was opened. */
export type MenuPlace = "list" | "overview" | "tab";

/** Renaming or deleting a session, from the menu at `from`: the session's row there gets the focus back. */
export interface SessionDialog {
  kind: "rename" | "delete";
  session: string;
  from: MenuPlace;
}

/** Whether the Git hooks of a Project's repository are to run (ProjectHooks.tsx). */
export interface HooksQuestion {
  project: string;
  /** A push from that Workspace waits for the answer: with the hooks, this once without them, or not at all. Only the first answer counts. */
  push?: { workspace: string; go: (answer: "on" | "skip" | "") => void };
}

/** The dialogs over the whole app. Nothing of them is stored. */
export interface PaletteQuery {
  query: string;
  project?: string;
  provider?: string;
  period?: "" | "1d" | "7d" | "30d";
  workspace?: string;
}

export interface DialogsSlice {
  paletteQuery: PaletteQuery | undefined;
  commandPaletteOpen: boolean;
  attentionOpen: boolean;
  diffReviewOpen: boolean;
  addProjectOpen: boolean;
  /** The Project whose agents are to go on without asking, if the user says so (ProjectAuto.tsx). */
  autoProjectId: string | null;
  hooksQuestion: HooksQuestion | null;
  /** The role presets; with a draft, the form of a new one that begins with it. */
  presetsDialog: { draft?: Partial<PresetDraft> } | null;
  snippetsOpen: boolean;
  shortcutsOpen: boolean;
  sessionDialog: SessionDialog | null;
  collaborateSessionKey: string | null;
  /** Which collaboration the dialog starts on. */
  collaborateAction: CollabAction;
  setCommandPaletteOpen: (open: boolean, search?: PaletteQuery) => void;
  setAttentionOpen: (open: boolean) => void;
  setDiffReviewOpen: (open: boolean) => void;
  setAddProjectOpen: (open: boolean) => void;
  askAuto: (projectId: string | null) => void;
  askHooks: (question: HooksQuestion | null) => void;
  setPresetsDialog: (dialog: { draft?: Partial<PresetDraft> } | null) => void;
  setSnippetsOpen: (open: boolean) => void;
  setShortcutsOpen: (open: boolean) => void;
  setSessionDialog: (dialog: SessionDialog | null) => void;
  setCollaborateSessionKey: (sessionKey: string | null, action?: CollabAction) => void;
}

export const createDialogsSlice: UISlice<DialogsSlice> = (set, get) => ({
  commandPaletteOpen: false,
  paletteQuery: undefined,
  attentionOpen: false,
  diffReviewOpen: false,
  addProjectOpen: false,
  autoProjectId: null,
  hooksQuestion: null,
  presetsDialog: null,
  snippetsOpen: false,
  shortcutsOpen: false,
  sessionDialog: null,
  collaborateSessionKey: null,
  collaborateAction: "review",
  setCommandPaletteOpen: (commandPaletteOpen, paletteQuery) => set({ commandPaletteOpen, paletteQuery }),
  setAttentionOpen: (attentionOpen) => set({ attentionOpen }),
  setDiffReviewOpen: (diffReviewOpen) => set({ diffReviewOpen }),
  setAddProjectOpen: (addProjectOpen) => set({ addProjectOpen }),
  askAuto: (autoProjectId) => set({ autoProjectId }),
  askHooks: (hooksQuestion) => {
    // Nobody can answer the one before any more.
    get().hooksQuestion?.push?.go("");
    set({ hooksQuestion });
  },
  setPresetsDialog: (presetsDialog) => set({ presetsDialog }),
  setSnippetsOpen: (snippetsOpen) => set({ snippetsOpen }),
  setShortcutsOpen: (shortcutsOpen) => set({ shortcutsOpen }),
  setSessionDialog: (sessionDialog) => set({ sessionDialog }),
  setCollaborateSessionKey: (collaborateSessionKey, action) => set({ collaborateSessionKey, collaborateAction: action ?? "review" }),
});

// What other concerns change here, inside their own single update.

/** What shows something behind the attention dialog closes it: a session, its schedule, a tool. */
export const ATTENTION_CLOSED = { attentionOpen: false } as const satisfies Partial<DialogsSlice>;
