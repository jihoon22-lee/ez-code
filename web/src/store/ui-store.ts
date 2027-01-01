import { create } from "zustand";
import { createJSONStorage, persist, type PersistStorage, type StorageValue } from "zustand/middleware";
import { paneOf } from "../lib/pane-layout";
import { migratePersistedUI, UI_STORAGE_KEY, UI_STORAGE_VERSION, type PersistedUI } from "../lib/ui-persist";
import { onStoreSwitch } from "./session-storage";
import { providerOfSessionKey } from "./removed-sessions";
import { setOpenSessionCheck } from "./composer-memory";
import { createDialogsSlice } from "./ui/dialogs";
import { adoptStoredDrafts, createDraftsSlice, DRAFTS_STORAGE_KEY, flushDrafts } from "./ui/drafts";
import { createFlowSlice } from "./ui/flow";
import { createListFiltersSlice } from "./ui/list-filters";
import { createPanelsSlice } from "./ui/panels";
import { createRequestsSlice } from "./ui/requests";
import { createScreenSlice } from "./ui/screen";
import { adoptStoredUI, createSharedPreferencesSlice, uiStateStorage } from "./ui/shared-preferences";
import type { UIState } from "./ui/state";
import { createWorkSlice } from "./ui/work";

export type { CollabAction } from "./ui/dialogs";
export { adoptSharedDrafts } from "./ui/drafts";
export type { SidebarFilter } from "./ui/list-filters";
export { toolsWorkspaceInput, type RightTab } from "./ui/panels";
export type { FileFocusTarget, MessageFocusTarget } from "./ui/requests";
export { canSplitFocused, getFocusedSessionKey, splitCandidateKey, type CollectionFilter, type MainView } from "./ui/screen";
export { adoptSharedPins, applyDocumentPreferences, type ThemeMode } from "./ui/shared-preferences";

// Short-circuit zustand persist before JSON.stringify when only non-persisted
// ephemeral fields (e.g. composer drafts on every keystroke) changed.
const baseUIStorage = createJSONStorage<PersistedUI>(() => uiStateStorage);
let lastPersistedValue: StorageValue<PersistedUI> | null = null;

function sameShallowRecord(a: Record<string, unknown>, b: Record<string, unknown>): boolean {
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  for (const k of keysA) {
    if (!Object.is(a[k], b[k])) return false;
  }
  return true;
}

const skippingUIStorage: PersistStorage<PersistedUI> | undefined = baseUIStorage
  ? {
      getItem: (name) => {
        const res = baseUIStorage.getItem(name);
        lastPersistedValue = null;
        return res;
      },
      setItem: (name, value) => {
        if (
          lastPersistedValue &&
          lastPersistedValue.version === value.version &&
          sameShallowRecord(
            lastPersistedValue.state as unknown as Record<string, unknown>,
            value.state as unknown as Record<string, unknown>,
          )
        ) {
          return;
        }
        lastPersistedValue = value;
        return baseUIStorage.setItem(name, value);
      },
      removeItem: (name) => {
        lastPersistedValue = null;
        return baseUIStorage.removeItem(name);
      },
    }
  : undefined;

/**
 * The UI store: one zustand store composed of one slice per concern (ui/).
 * Where an action of one concern changes another's state (a screen change
 * closing the phone drawers, a request opening the tools, pruning dropping
 * pins), it spreads a helper the owning slice exports into its own single
 * update, so every action still notifies and stores once. What is stored,
 * under which key and in which shape, is lib/ui-persist.ts with the
 * partialize below.
 */
export const useUI = create<UIState>()(
  persist(
    (set, get, api) => ({
      ...createSharedPreferencesSlice(set, get, api),
      ...createPanelsSlice(set, get, api),
      ...createRequestsSlice(set, get, api),
      ...createDialogsSlice(set, get, api),
      ...createListFiltersSlice(set, get, api),
      ...createDraftsSlice(set, get, api),
      ...createScreenSlice(set, get, api),
      ...createWorkSlice(set, get, api),
      ...createFlowSlice(set, get, api),
    }),
    {
      name: UI_STORAGE_KEY,
      version: UI_STORAGE_VERSION,
      storage: skippingUIStorage,
      migrate: (persisted, version) => migratePersistedUI(persisted, version) as unknown as PersistedUI,
      merge: (persisted, current) => ({ ...current, ...(migratePersistedUI(persisted, UI_STORAGE_VERSION) as Partial<UIState>) }),
      partialize: (s): PersistedUI => ({
        theme: s.theme,
        locale: s.locale,
        reducedMotion: s.reducedMotion,
        desktopNotifications: s.desktopNotifications,
        richUIGuide: s.richUIGuide,
        externalEditor: s.externalEditor,
        externalEditorTemplate: s.externalEditorTemplate,
        leftSidebarOpen: s.leftSidebarOpen,
        rightSidebarOpen: s.rightSidebarOpen,
        rightTab: s.rightTab,
        toolsBefore: s.toolsBefore,
        terminalDockedBottom: s.terminalDockedBottom,
        // What a reload comes back to: the last session, or the new-session
        // screen of a Project. Every other screen starts on 전체 프로젝트, so
        // an older web reading this after a rollback never meets a screen it
        // does not know (사용량, 진단).
        mainView: s.mainView === "session" ? "session" : s.mainView === "draft" && s.draftProjectId ? "draft" : "overview",
        ...(s.mainView === "draft" && s.draftProjectId ? { draftProjectId: s.draftProjectId, draftWorkspaceId: s.draftWorkspaceId } : {}),
        layout: s.layout,
        collapsedProjects: s.collapsedProjects,
        pinnedSessions: s.pinnedSessions,
        expandedSessions: s.expandedSessions,
        workspaceByProject: s.workspaceByProject,
        runningSendMode: s.runningSendMode,
      }),
    },
  ),
);

// One-shot requests and dialogs aimed at the old row cannot follow a reused key.
onStoreSwitch((changed) => {
  lastPersistedValue = null;
  const ui = useUI.getState();
  const switched = (key?: string | null) => key && changed.has(providerOfSessionKey(key));
  if (switched(ui.pendingQuote?.sessionKey)) ui.clearQuote();
  if (switched(ui.messageTarget?.sessionKey)) ui.clearMessageTarget();
  if (switched(ui.renamingKey)) ui.stopRename();
  if (switched(ui.collaborateSessionKey)) ui.setCollaborateSessionKey(null);
  if (switched(ui.sessionDialog?.session)) ui.setSessionDialog(null);
}, "before");

// Another tab stored something (`storage` fires only in the other tabs), or
// this tab is looked at again: take over what is shared. Storage is read
// again each time; the event's own value may already be out of date.
if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
  window.addEventListener("storage", (e) => {
    if (e.key === UI_STORAGE_KEY || e.key === null) adoptStoredUI();
    if (e.key === DRAFTS_STORAGE_KEY || e.key === null) adoptStoredDrafts();
  });
  window.addEventListener("focus", () => {
    adoptStoredUI();
    adoptStoredDrafts();
  });
  // A draft typed within the last 300 ms is saved before the page goes away.
  window.addEventListener("pagehide", flushDrafts);
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "hidden") {
        flushDrafts();
        return;
      }
      adoptStoredUI();
      adoptStoredDrafts();
    });
  }
}

// Composer memory never evicts a session that is open in a pane (as a tab or
// as the sub-agent shown in one).
setOpenSessionCheck((key) => {
  const { layout } = useUI.getState();
  return paneOf(layout, key) !== null || Object.values(layout.views).includes(key);
});
