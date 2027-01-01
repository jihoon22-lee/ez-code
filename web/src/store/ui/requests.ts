import { getSessionForest } from "../../lib/session-forest";
import { commandRefusal, normalizeCommand } from "../../lib/terminal-command";
import { useAppStore } from "../app-store";
import { toast } from "../toast-store";
import { aimedAt, scopedTo, SESSION_COVERS_CLOSED, sidebarShown, toolShown } from "./panels";
import { unfoldedFor } from "./shared-preferences";
import type { FlowRowName } from "../../components/flow/flow-step";
import type { PaletteQuery } from "./dialogs";
import type { UISlice } from "./state";

export interface FileFocusTarget {
  workspaceId: string;
  path: string;
  line?: number;
  diff?: boolean;
  seq: number;
}

export interface MessageFocusTarget {
  sessionKey: string;
  messageId: string;
  query?: string;
  search?: PaletteQuery;
  seq: number;
}

/**
 * One-shot requests one part of the app hands to another (a row to show, a
 * file to open, a quote to insert, a command to run). Each carries a `seq`
 * from one counter, so a repeated request is seen as new; the receiver
 * clears it. Nothing of them is stored. A request also brings up what serves
 * it: the sidebar, or the tools aimed at the request's workspace.
 */
export interface RequestsSlice {
  // Sidebar reveal
  /** Last "사이드바에서 보기" request; the sidebar scrolls to and flashes the row. */
  sidebarReveal: { key: string; seq: number } | null;
  /** Unfolds the project and parents of a session and asks the sidebar to show it. */
  revealInSidebar: (key: string) => void;

  // File/diff jump
  fileTarget: FileFocusTarget | null;
  /** Makes the tools show `workspaceId`, so the panel of that workspace serves the request. */
  jumpToFile: (workspaceId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  clearFileTarget: () => void;

  // A row of the card "변경과 PR"
  flowTarget: { workspace: string; row: FlowRowName; card?: string; seq: number } | null;
  /** Shows the change tool on a Workspace with that row of the card in sight, or the row of a task's card, which is there already. */
  showFlowRow: (workspace: string, row: FlowRowName, card?: string) => void;
  clearFlowTarget: () => void;

  // Message jump from global full-body search
  messageTarget: MessageFocusTarget | null;
  jumpToMessage: (sessionKey: string, messageId: string, query?: string, search?: PaletteQuery) => void;
  clearMessageTarget: (seq?: number) => void;

  // Chat quote insertion (e.g. from FilesPanel "@path:L10-L20")
  pendingQuote: { sessionKey: string; text: string; seq: number } | null;
  insertQuote: (sessionKey: string, text: string) => void;
  clearQuote: () => void;

  // Inline A2UI card action dispatch (send immediately / prefill Composer)
  pendingInlineAction: { sessionKey: string; mode: "send" | "prefill"; text: string; seq: number } | null;
  triggerInlineAction: (sessionKey: string, mode: "send" | "prefill", text: string) => void;
  clearInlineAction: () => void;

  // Per-session Rich UI Guide overrides (undefined inherits global richUIGuide)
  richUIGuideBySession: Record<string, boolean>;
  setSessionRichUIGuide: (sessionKey: string, enabled: boolean | null) => void;

  // Run shell snippet from Markdown code block directly in workspace terminal
  pendingTerminalCommand: { workspaceId: string; command: string; seq: number; at: number } | null;
  /** Refuses (with a toast) a command that has control or bidi characters. */
  runInTerminal: (workspaceId: string, command: string) => void;
  clearTerminalCommand: () => void;
  /** A request for a NEW terminal that starts in a workspace-relative folder ("" = root). */
  pendingTerminalOpen: { workspaceId: string; cwd: string; seq: number; at: number } | null;
  openTerminalIn: (workspaceId: string, cwd: string) => void;
  clearTerminalOpen: () => void;
}

let jumpSeq = 0;

export const createRequestsSlice: UISlice<RequestsSlice> = (set) => ({
  sidebarReveal: null,
  revealInSidebar: (key) =>
    set((s) => {
      const { listed, sessionsByKey } = useAppStore.getState();
      const session = sessionsByKey[key];
      if (!session) return s;
      // The user's own search and archive filter stay as they set them; the
      // sidebar says so when the row is hidden by one of them.
      const above = getSessionForest(listed).ancestors(key);
      // A pinned session stands on top, with its sub-agents, and a folded Project does not hide it.
      const pinned = !session.archived && s.pinnedSessions[above.at(-1) ?? key];
      // Crossings: the Project and parent rows unfold (shared preferences)
      // and the sidebar opens (panels).
      return {
        ...unfoldedFor(s, pinned ? undefined : session.project, above),
        ...sidebarShown(),
        sidebarReveal: { key, seq: ++jumpSeq },
      };
    }),
  fileTarget: null,
  jumpToFile: (workspaceId, path, opts) =>
    set((s) => ({
      fileTarget: { workspaceId, path, line: opts?.line, diff: opts?.diff, seq: ++jumpSeq },
      ...aimedAt(s, workspaceId),
      ...toolShown(s, opts?.diff ? "git" : "files"),
    })),
  clearFileTarget: () => set({ fileTarget: null }),

  flowTarget: null,
  showFlowRow: (workspace, row, card) =>
    set((s) => ({
      flowTarget: { workspace, row, card, seq: ++jumpSeq },
      ...(!card && { ...scopedTo(s, workspace), ...toolShown(s, "git"), ...SESSION_COVERS_CLOSED }),
    })),
  clearFlowTarget: () => set({ flowTarget: null }),

  messageTarget: null,
  jumpToMessage: (sessionKey, messageId, query, search) =>
    set({ messageTarget: { sessionKey, messageId, query, search, seq: ++jumpSeq } }),
  clearMessageTarget: (seq) => set((s) => seq === undefined || seq === s.messageTarget?.seq ? { messageTarget: null } : s),

  pendingQuote: null,
  insertQuote: (sessionKey, text) =>
    set({ pendingQuote: { sessionKey, text, seq: ++jumpSeq } }),
  clearQuote: () => set({ pendingQuote: null }),

  pendingInlineAction: null,
  triggerInlineAction: (sessionKey, mode, text) =>
    set({ pendingInlineAction: { sessionKey, mode, text, seq: ++jumpSeq } }),
  clearInlineAction: () => set({ pendingInlineAction: null }),

  richUIGuideBySession: {},
  setSessionRichUIGuide: (sessionKey, enabled) =>
    set((s) => {
      const next = { ...s.richUIGuideBySession };
      if (enabled === null) delete next[sessionKey];
      else next[sessionKey] = enabled;
      return { richUIGuideBySession: next };
    }),

  pendingTerminalCommand: null,
  runInTerminal: (workspaceId, rawCommand) => {
    const command = normalizeCommand(rawCommand);
    const refusal = commandRefusal(command);
    if (refusal) {
      toast("터미널에서 실행하지 않았습니다", "error", refusal);
      return;
    }
    set((s) => ({
      pendingTerminalCommand: { workspaceId, command, seq: ++jumpSeq, at: Date.now() },
      ...aimedAt(s, workspaceId),
      ...toolShown(s, "terminal"),
    }));
  },
  clearTerminalCommand: () => set({ pendingTerminalCommand: null }),
  pendingTerminalOpen: null,
  openTerminalIn: (workspaceId, cwd) =>
    set((s) => ({
      pendingTerminalOpen: { workspaceId, cwd, seq: ++jumpSeq, at: Date.now() },
      // The request is for this workspace's terminal: the tools are scoped to it.
      ...scopedTo(s, workspaceId),
      ...toolShown(s, "terminal"),
    })),
  clearTerminalOpen: () => set({ pendingTerminalOpen: null }),
});
