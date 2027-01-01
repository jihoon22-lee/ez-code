import { mergeValues, onStoreSwitch, visibleValues } from "../session-storage";
import type { StateStorage } from "zustand/middleware";
import { noteSharedEdit } from "../../lib/shared-edits";
import { safeStorage, trySetItem, type StorageLike } from "../../lib/safe-storage";
import { mergeStoredUI, readPersistedUI, sharedUIChanges, UI_STORAGE_KEY, type SharedUI } from "../../lib/ui-persist";
import type { ExternalEditorPreset } from "../../lib/external-editor";
import { resolveLocale, type LocalePreference } from "../../lib/i18n";
import { toast } from "../toast-store";
import type { UISlice, UIStore } from "./state";

export type ThemeMode = "system" | "dark" | "light" | "high-contrast";

/**
 * State that is one value for the user, not for a browser tab
 * (SHARED_UI_KEYS in lib/ui-persist.ts): a preference, pin or folded
 * Project set in one tab holds in every other. This file also holds the
 * storage of the whole UI key, since what keeps one tab from storing over
 * another's change is the merge and adoption of this shared part.
 */
export interface SharedPreferencesSlice {
  // Appearance, Language, CPU rendering saver mode, browser notifications, Rich UI guide & External Editor
  theme: ThemeMode;
  locale: LocalePreference;
  reducedMotion: boolean;
  desktopNotifications: boolean;
  richUIGuide: boolean;
  externalEditor: ExternalEditorPreset;
  externalEditorTemplate: string;
  setTheme: (theme: ThemeMode) => void;
  setLocale: (locale: LocalePreference) => void;
  setReducedMotion: (reduced: boolean) => void;
  setDesktopNotifications: (enabled: boolean) => void;
  setRichUIGuide: (enabled: boolean) => void;
  setExternalEditor: (preset: ExternalEditorPreset) => void;
  setExternalEditorTemplate: (template: string) => void;

  // Sidebar pins & collapse
  collapsedProjects: Record<string, boolean>;
  pinnedSessions: Record<string, boolean>;
  /** Parent sessions whose sub-agent rows are expanded in the sidebar. */
  expandedSessions: Record<string, boolean>;
  /** Folds or unfolds the given projects in the sidebar. */
  setProjectsCollapsed: (projectIds: string[], collapsed: boolean) => void;
  toggleProjectCollapsed: (projectId: string) => void;
  togglePinSession: (key: string) => void;
  toggleSessionExpanded: (key: string) => void;

  /** The worktree last picked for each project. */
  workspaceByProject: Record<string, string>;

  // Per-session composer send mode while running ("queue" | "steer")
  runningSendMode: "queue" | "steer";
  setRunningSendMode: (mode: "queue" | "steer") => void;
}

// The store this slice is part of, for what other tabs or the Daemon hand over.
let store: UIStore | null = null;

function defaultReducedMotion(): boolean {
  if (typeof window === "undefined") return false;
  return window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches ?? false;
}

export const createSharedPreferencesSlice: UISlice<SharedPreferencesSlice> = (set, _get, api) => {
  store = api;
  return {
    theme: "system",
    locale: "auto",
    reducedMotion: defaultReducedMotion(),
    desktopNotifications: false,
    richUIGuide: true,
    externalEditor: "vscode",
    externalEditorTemplate: "",
    setTheme: (theme) => set({ theme }),
    setLocale: (locale) => set({ locale }),
    setReducedMotion: (reducedMotion) => set({ reducedMotion }),
    setDesktopNotifications: (desktopNotifications) => set({ desktopNotifications }),
    setRichUIGuide: (richUIGuide) => set({ richUIGuide }),
    setExternalEditor: (externalEditor) => set({ externalEditor }),
    setExternalEditorTemplate: (externalEditorTemplate) => set({ externalEditorTemplate }),

    collapsedProjects: {},
    pinnedSessions: {},
    expandedSessions: {},
    setProjectsCollapsed: (projectIds, collapsed) =>
      set((s) => {
        const next = { ...s.collapsedProjects };
        for (const id of projectIds) {
          if (collapsed) next[id] = true;
          else delete next[id];
        }
        return { collapsedProjects: next };
      }),
    toggleProjectCollapsed: (projectId) =>
      set((s) => ({
        collapsedProjects: { ...s.collapsedProjects, [projectId]: !s.collapsedProjects[projectId] },
      })),
    togglePinSession: (key) => {
      set((s) => {
        const next = { ...s.pinnedSessions };
        if (next[key]) delete next[key];
        else next[key] = true;
        return { pinnedSessions: next };
      });
      noteSharedEdit("pins", key);
    },
    toggleSessionExpanded: (key) =>
      set((s) => {
        const next = { ...s.expandedSessions };
        if (next[key]) delete next[key];
        else next[key] = true;
        return { expandedSessions: next };
      }),

    workspaceByProject: {},

    runningSendMode: "queue",
    setRunningSendMode: (runningSendMode) => set({ runningSendMode }),
  };
};

// What other concerns change here, each inside their own single update (one
// update stores the UI once, as it did before the store was split).

/** A worktree picked in the tools is remembered for its Project. */
export function rememberedWorkspace(s: SharedPreferencesSlice, projectId: string, workspaceId: string): Pick<SharedPreferencesSlice, "workspaceByProject"> {
  return { workspaceByProject: { ...s.workspaceByProject, [projectId]: workspaceId } };
}

/** A row the sidebar is asked to show: the sessions above it unfold, and its Project when it stands in one. */
export function unfoldedFor(
  s: SharedPreferencesSlice,
  projectId: string | undefined,
  ancestors: Iterable<string>,
): Pick<SharedPreferencesSlice, "collapsedProjects" | "expandedSessions"> {
  const expandedSessions = { ...s.expandedSessions };
  for (const a of ancestors) expandedSessions[a] = true;
  return { collapsedProjects: projectId === undefined ? s.collapsedProjects : { ...s.collapsedProjects, [projectId]: false }, expandedSessions };
}

/**
 * Pins and unfolded rows of the sessions that still exist; the same objects
 * when nothing is dropped, so an unchanged prune stores nothing.
 */
export function sessionFlagsKept(
  s: SharedPreferencesSlice,
  exists: (key: string) => boolean,
): Pick<SharedPreferencesSlice, "pinnedSessions" | "expandedSessions"> {
  const keep = (flags: Record<string, boolean>) => {
    const next: Record<string, boolean> = {};
    let changed = false;
    for (const k of Object.keys(flags)) {
      if (exists(k)) next[k] = true;
      else changed = true;
    }
    return changed ? next : flags;
  };
  return { pinnedSessions: keep(s.pinnedSessions), expandedSessions: keep(s.expandedSessions) };
}

/** Takes over pins as the Daemon holds them (false removes one); not a toggle made here. */
export function adoptSharedPins(changes: ReadonlyMap<string, boolean>) {
  store?.setState((s) => {
    const next = { ...s.pinnedSessions };
    let changed = false;
    for (const [key, pinned] of changes) {
      if (pinned === Boolean(next[key])) continue;
      if (pinned) next[key] = true;
      else delete next[key];
      changed = true;
    }
    return changed ? { pinnedSessions: next } : s;
  });
}

// Every tab stores the whole UI state under one key. Three things keep a tab
// from storing its own copy over another tab's change: it stores only when its
// own stored part changed; it takes over the shared part (pins, preferences)
// as soon as another tab stores it, without storing in turn; and a write
// merges with what is stored (mergeStoredUI), for the moment between another
// tab's write and its storage event reaching this one.
let lastStoredUI: string | null = null;
let adoptingStoredUI = false;
// The stored payload this tab's shared part was last in step with.
let uiBase: string | null = null;

// Storage can be blocked (cookies off) or full. The UI keeps working from
// memory then; what cannot be saved is said once instead of failing every click.
let localStore: StorageLike | null | undefined;
function uiStorage(): StorageLike | null {
  if (localStore === undefined) localStore = safeStorage();
  return localStore;
}
let warnedUnsaved = false;

function storeUI(name: string, value: string) {
  if (name === UI_STORAGE_KEY) {
    if (adoptingStoredUI) {
      lastStoredUI = value;
      return;
    }
    if (value === lastStoredUI) return;
    lastStoredUI = value;
    storeMergedUI(value);
    return;
  }
  storeOrWarn(name, value);
}

// Pins and expanded rows coexist with other stores in the persisted
// UI. Feed only this tab's values to the normal cross-tab merge.
function scopedFlags(value: string | null, preserve?: string | null) {
  if (!value) return value;
  try {
    const payload = JSON.parse(value);
    const old = preserve ? JSON.parse(preserve)?.state : null;
    for (const field of ["pinnedSessions", "expandedSessions"]) {
      const flags = payload?.state?.[field];
      if (!flags || typeof flags !== "object") continue;
      payload.state[field] = preserve === undefined ? visibleValues(flags) : mergeValues(old?.[field] ?? {}, flags);
    }
    return JSON.stringify(payload);
  } catch { return value; }
}

onStoreSwitch(() => {
  uiBase = null;
  lastStoredUI = null;
  let flags: Partial<SharedUI> = {};
  try {
    uiBase = scopedFlags(uiStorage()?.getItem(UI_STORAGE_KEY) ?? null);
    if (uiBase) flags = JSON.parse(uiBase)?.state ?? {};
  } catch { /* a blocked store cannot supply pins */ }
  adoptUI({ pinnedSessions: flags.pinnedSessions ?? {}, expandedSessions: flags.expandedSessions ?? {} });
});

function storeMergedUI(value: string) {
  let stored: string | null = null;
  try {
    stored = uiStorage()?.getItem(UI_STORAGE_KEY) ?? null;
  } catch { /* unreadable: this tab's state is stored as it is */ }
  const { payload, adopted } = mergeStoredUI(uiBase, value, scopedFlags(stored));
  if (storeOrWarn(UI_STORAGE_KEY, scopedFlags(payload, stored) ?? payload)) uiBase = payload;
  if (adopted) adoptUI(adopted);
}

/** Writes one value; a write that fails is said once. */
function storeOrWarn(name: string, value: string): boolean {
  if (trySetItem(uiStorage(), name, value)) return true;
  if (warnedUnsaved) return false;
  warnedUnsaved = true;
  toast("화면 설정을 저장하지 못했습니다", "error", "브라우저 저장소를 쓸 수 없어 새로고침하면 설정이 초기화될 수 있습니다.");
  return false;
}

/** Takes over what another tab stored of the shared part (storage event, focus, visibility). */
export function adoptStoredUI() {
  if (typeof window === "undefined" || !store) return;
  let changes: ReturnType<typeof sharedUIChanges>;
  try {
    const raw = scopedFlags(window.localStorage.getItem(UI_STORAGE_KEY));
    changes = sharedUIChanges(store.getState(), raw);
    uiBase = raw;
  } catch {
    return;
  }
  if (changes) adoptUI(changes);
}

/** Takes over another tab's shared state without storing it back. */
function adoptUI(changes: Partial<SharedUI>) {
  adoptingStoredUI = true;
  try {
    store?.setState(changes);
  } finally {
    adoptingStoredUI = false;
  }
}

/** The raw storage of the UI key, for zustand's persist (wrapped in createJSONStorage). */
export const uiStateStorage: StateStorage = {
  getItem: (name) => {
    const storage = uiStorage();
    if (!storage) return null;
    try {
      if (name !== UI_STORAGE_KEY) return storage.getItem(name);
      uiBase = scopedFlags(readPersistedUI(storage));
      return uiBase;
    } catch {
      return null;
    }
  },
  setItem: storeUI,
  removeItem: (name) => {
    try {
      uiStorage()?.removeItem?.(name);
    } catch { /* nothing stored, nothing to remove */ }
  },
};

export function applyDocumentPreferences(theme: ThemeMode, reducedMotion: boolean, locale: LocalePreference = "auto") {
  const root = document.documentElement;
  const resolved =
    theme === "system"
      ? window.matchMedia?.("(prefers-color-scheme: light)")?.matches
        ? "light"
        : "dark"
      : theme;
  root.dataset.theme = resolved;
  root.lang = resolveLocale(locale);
  if (reducedMotion) {
    root.dataset.motion = "reduced";
  } else {
    delete root.dataset.motion;
  }
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) {
    meta.setAttribute("content", resolved === "light" ? "#f8f7f4" : resolved === "high-contrast" ? "#000000" : "#0c0c0e");
  }
}
