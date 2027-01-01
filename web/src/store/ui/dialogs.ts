import type { PresetDraft } from "../../lib/presets";
import type { UISlice } from "./state";

export type CollabAction = "review" | "compare" | "handoff" | "worktree";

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
  settingsOpen: boolean;
  settingsSection: "update" | undefined;
  attentionOpen: boolean;
  diffReviewOpen: boolean;
  addProjectOpen: boolean;
  projectSettingsId: string | null;
  /** The part of the Project settings that is shown at once. */
  projectSettingsPart: "access" | null;
  /** The Project whose agents are to go on without asking, if the user says so (ProjectAuto.tsx). */
  autoProjectId: string | null;
  /** The role presets; with a draft, the form of a new one that begins with it. */
  presetsDialog: { draft?: Partial<PresetDraft> } | null;
  snippetsOpen: boolean;
  shortcutsOpen: boolean;
  collaborateSessionKey: string | null;
  /** Which collaboration the dialog starts on. */
  collaborateAction: CollabAction;
  setCommandPaletteOpen: (open: boolean, search?: PaletteQuery) => void;
  setSettingsOpen: (open: boolean, section?: "update") => void;
  setAttentionOpen: (open: boolean) => void;
  setDiffReviewOpen: (open: boolean) => void;
  setAddProjectOpen: (open: boolean) => void;
  setProjectSettingsId: (projectId: string | null, part?: "access") => void;
  askAuto: (projectId: string | null) => void;
  setPresetsDialog: (dialog: { draft?: Partial<PresetDraft> } | null) => void;
  setSnippetsOpen: (open: boolean) => void;
  setShortcutsOpen: (open: boolean) => void;
  setCollaborateSessionKey: (sessionKey: string | null, action?: CollabAction) => void;
}

export const createDialogsSlice: UISlice<DialogsSlice> = (set) => ({
  commandPaletteOpen: false,
  paletteQuery: undefined,
  settingsOpen: false,
  settingsSection: undefined,
  attentionOpen: false,
  diffReviewOpen: false,
  addProjectOpen: false,
  projectSettingsId: null,
  projectSettingsPart: null,
  autoProjectId: null,
  presetsDialog: null,
  snippetsOpen: false,
  shortcutsOpen: false,
  collaborateSessionKey: null,
  collaborateAction: "review",
  setCommandPaletteOpen: (commandPaletteOpen, paletteQuery) => set({ commandPaletteOpen, paletteQuery }),
  setSettingsOpen: (settingsOpen, settingsSection) => set({ settingsOpen, settingsSection }),
  setAttentionOpen: (attentionOpen) => set({ attentionOpen }),
  setDiffReviewOpen: (diffReviewOpen) => set({ diffReviewOpen }),
  setAddProjectOpen: (addProjectOpen) => set({ addProjectOpen }),
  setProjectSettingsId: (projectSettingsId, part) => set({ projectSettingsId, projectSettingsPart: part ?? null }),
  askAuto: (autoProjectId) => set({ autoProjectId }),
  setPresetsDialog: (presetsDialog) => set({ presetsDialog }),
  setSnippetsOpen: (snippetsOpen) => set({ snippetsOpen }),
  setShortcutsOpen: (shortcutsOpen) => set({ shortcutsOpen }),
  setCollaborateSessionKey: (collaborateSessionKey, action) => set({ collaborateSessionKey, collaborateAction: action ?? "review" }),
});

// What other concerns change here, inside their own single update.

/** The providers screen opens from the settings dialog, which closes. */
export const SETTINGS_CLOSED = { settingsOpen: false, settingsSection: undefined } as const satisfies Partial<DialogsSlice>;
/** A schedule's edit dialog opens from its notice in the attention dialog, which closes. */
export const ATTENTION_CLOSED = { attentionOpen: false } as const satisfies Partial<DialogsSlice>;
