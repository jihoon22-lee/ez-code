import type { PresetDraft } from "../../lib/presets";
import type { UISlice } from "./state";

export type CollabAction = "review" | "compare" | "handoff" | "worktree";

/** The dialogs over the whole app. Nothing of them is stored. */
export interface DialogsSlice {
  commandPaletteOpen: boolean;
  settingsOpen: boolean;
  attentionOpen: boolean;
  diffReviewOpen: boolean;
  addProjectOpen: boolean;
  projectSettingsId: string | null;
  /** The role presets; with a draft, the form of a new one that begins with it. */
  presetsDialog: { draft?: Partial<PresetDraft> } | null;
  collaborateSessionKey: string | null;
  /** Which collaboration the dialog starts on. */
  collaborateAction: CollabAction;
  setCommandPaletteOpen: (open: boolean) => void;
  setSettingsOpen: (open: boolean) => void;
  setAttentionOpen: (open: boolean) => void;
  setDiffReviewOpen: (open: boolean) => void;
  setAddProjectOpen: (open: boolean) => void;
  setProjectSettingsId: (projectId: string | null) => void;
  setPresetsDialog: (dialog: { draft?: Partial<PresetDraft> } | null) => void;
  setCollaborateSessionKey: (sessionKey: string | null, action?: CollabAction) => void;
}

export const createDialogsSlice: UISlice<DialogsSlice> = (set) => ({
  commandPaletteOpen: false,
  settingsOpen: false,
  attentionOpen: false,
  diffReviewOpen: false,
  addProjectOpen: false,
  projectSettingsId: null,
  presetsDialog: null,
  collaborateSessionKey: null,
  collaborateAction: "review",
  setCommandPaletteOpen: (commandPaletteOpen) => set({ commandPaletteOpen }),
  setSettingsOpen: (settingsOpen) => set({ settingsOpen }),
  setAttentionOpen: (attentionOpen) => set({ attentionOpen }),
  setDiffReviewOpen: (diffReviewOpen) => set({ diffReviewOpen }),
  setAddProjectOpen: (addProjectOpen) => set({ addProjectOpen }),
  setProjectSettingsId: (projectSettingsId) => set({ projectSettingsId }),
  setPresetsDialog: (presetsDialog) => set({ presetsDialog }),
  setCollaborateSessionKey: (collaborateSessionKey, action) => set({ collaborateSessionKey, collaborateAction: action ?? "review" }),
});

// What other concerns change here, inside their own single update.

/** The providers screen opens from the settings dialog, which closes. */
export const SETTINGS_CLOSED = { settingsOpen: false } as const satisfies Partial<DialogsSlice>;
/** A schedule's edit dialog opens from its notice in the attention dialog, which closes. */
export const ATTENTION_CLOSED = { attentionOpen: false } as const satisfies Partial<DialogsSlice>;
