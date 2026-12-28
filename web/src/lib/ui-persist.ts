// Persisted UI preferences and pane layout.
//
// v0.7 stores under a new key. The v0.6 key (`ez-code-ui-v4`) is only read,
// once, when the new key is missing, so rolling the Gateway back to v0.6
// still finds its own untouched state.

import { layoutFromV4, sanitizeLayout, type PaneLayout } from "./pane-layout";
import type { ExternalEditorPreset } from "./external-editor";
import type { LocalePreference } from "./i18n";

export const UI_STORAGE_KEY = "ez-code-ui-v5";
export const LEGACY_UI_STORAGE_KEY = "ez-code-ui-v4";
export const UI_STORAGE_VERSION = 1;
export const MAX_FLAG_ENTRIES = 200;
const MAX_ID_LENGTH = 200;

export type PersistedTheme = "system" | "dark" | "light" | "high-contrast";
// A web before v0.9.1 does not know "surfaces": it drops the saved value and opens "files".
export type PersistedRightTab = "files" | "git" | "github" | "usage" | "extensions" | "terminal" | "surfaces" | "media";

export interface PersistedUI {
  theme: PersistedTheme;
  locale?: LocalePreference;
  reducedMotion?: boolean;
  desktopNotifications: boolean;
  richUIGuide?: boolean;
  externalEditor?: ExternalEditorPreset;
  externalEditorTemplate?: string;
  leftSidebarOpen: boolean;
  rightSidebarOpen: boolean;
  rightTab: PersistedRightTab;
  terminalDockedBottom: boolean;
  mainView: "overview" | "session" | "draft";
  /** The Project (and workspace) of the new-session screen; only with `mainView: "draft"`. */
  draftProjectId?: string;
  draftWorkspaceId?: string;
  layout: PaneLayout;
  collapsedProjects: Record<string, boolean>;
  pinnedSessions: Record<string, boolean>;
  expandedSessions: Record<string, boolean>;
  workspaceByProject: Record<string, string>;
  runningSendMode: "queue" | "steer";
}

const RIGHT_TABS: PersistedRightTab[] = ["files", "git", "github", "usage", "extensions", "terminal", "surfaces", "media"];

function flags(v: unknown): Record<string, boolean> {
  const out: Record<string, boolean> = {};
  if (!v || typeof v !== "object" || Array.isArray(v)) return out;
  for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
    if (val === true) out[k] = true;
  }
  const keys = Object.keys(out);
  for (const k of keys.slice(0, Math.max(0, keys.length - MAX_FLAG_ENTRIES))) delete out[k];
  return out;
}

function strings(v: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (!v || typeof v !== "object" || Array.isArray(v)) return out;
  for (const [k, val] of Object.entries(v as Record<string, unknown>)) {
    if (typeof val === "string") out[k] = val;
  }
  return out;
}

/** Validates every field; unknown or malformed values fall back to defaults. */
export function sanitizePersistedUI(raw: unknown, layout?: PaneLayout): Partial<PersistedUI> {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return {};
  const s = raw as Record<string, unknown>;
  const out: Partial<PersistedUI> = {};
  if (s.theme === "system" || s.theme === "dark" || s.theme === "light" || s.theme === "high-contrast") out.theme = s.theme;
  if (s.locale === "auto" || s.locale === "ko" || s.locale === "en") out.locale = s.locale;
  if (typeof s.reducedMotion === "boolean") out.reducedMotion = s.reducedMotion;
  if (typeof s.desktopNotifications === "boolean") out.desktopNotifications = s.desktopNotifications;
  if (typeof s.richUIGuide === "boolean") out.richUIGuide = s.richUIGuide;
  if (s.externalEditor === "vscode" || s.externalEditor === "cursor" || s.externalEditor === "zed" || s.externalEditor === "custom") {
    out.externalEditor = s.externalEditor;
  }
  if (typeof s.externalEditorTemplate === "string" && s.externalEditorTemplate.length <= 512) {
    out.externalEditorTemplate = s.externalEditorTemplate;
  }
  if (typeof s.leftSidebarOpen === "boolean") out.leftSidebarOpen = s.leftSidebarOpen;
  if (typeof s.rightSidebarOpen === "boolean") out.rightSidebarOpen = s.rightSidebarOpen;
  if (typeof s.rightTab === "string" && RIGHT_TABS.includes(s.rightTab as PersistedRightTab)) {
    out.rightTab = s.rightTab as PersistedRightTab;
  }
  if (typeof s.terminalDockedBottom === "boolean") out.terminalDockedBottom = s.terminalDockedBottom;
  if (s.runningSendMode === "queue" || s.runningSendMode === "steer") out.runningSendMode = s.runningSendMode;
  out.collapsedProjects = flags(s.collapsedProjects);
  out.pinnedSessions = flags(s.pinnedSessions);
  out.expandedSessions = flags(s.expandedSessions);
  out.workspaceByProject = strings(s.workspaceByProject);
  out.layout = layout ?? sanitizeLayout(s.layout);
  out.mainView = s.mainView === "session" && out.layout.left.tabs.length > 0 ? "session" : "overview";
  // The new-session screen is restored as the screen of a Project. Whether
  // that Project is still registered is known only after the first snapshot.
  const id = (v: unknown) => (typeof v === "string" && v.length <= MAX_ID_LENGTH ? v : "");
  if (s.mainView === "draft" && id(s.draftProjectId)) {
    out.mainView = "draft";
    out.draftProjectId = id(s.draftProjectId);
    out.draftWorkspaceId = id(s.draftWorkspaceId);
  }
  return out;
}

/**
 * State that is one value for the user, not for a browser tab: a pin or a
 * preference set in one tab holds in every other. Panes, the screen shown and
 * the sidebars stay with the tab they belong to.
 */
export const SHARED_UI_KEYS = [
  "theme",
  "locale",
  "reducedMotion",
  "desktopNotifications",
  "richUIGuide",
  "externalEditor",
  "externalEditorTemplate",
  "collapsedProjects",
  "pinnedSessions",
  "expandedSessions",
  "workspaceByProject",
  "runningSendMode",
] as const satisfies readonly (keyof PersistedUI)[];

export type SharedUI = Pick<PersistedUI, (typeof SHARED_UI_KEYS)[number]>;

function sameValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (!a || !b || typeof a !== "object" || typeof b !== "object") return false;
  const x = a as Record<string, unknown>;
  const y = b as Record<string, unknown>;
  const keys = Object.keys(x);
  return keys.length === Object.keys(y).length && keys.every((k) => x[k] === y[k]);
}

/**
 * The shared state in the stored payload (the v5 zustand envelope) that
 * differs from this tab's, or null when there is none. Every tab stores the
 * whole state, so a tab that did not take these over first would store its
 * own older pins and preferences back over another tab's change.
 */
export function sharedUIChanges(current: SharedUI, raw: string | null): Partial<SharedUI> | null {
  if (raw === null) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  const state = parsed && typeof parsed === "object" ? (parsed as { state?: unknown }).state : undefined;
  if (!state || typeof state !== "object" || Array.isArray(state)) return null;
  const stored = sanitizePersistedUI(state) as Record<string, unknown>;
  const changes: Record<string, unknown> = {};
  for (const key of SHARED_UI_KEYS) {
    // A key the payload lacks (or has wrong) says nothing about the value.
    if (!(key in state) || stored[key] === undefined) continue;
    if (!sameValue(current[key], stored[key])) changes[key] = stored[key];
  }
  return Object.keys(changes).length > 0 ? (changes as Partial<SharedUI>) : null;
}

const SHARED_MAPS = new Set<string>(["collapsedProjects", "pinnedSessions", "expandedSessions", "workspaceByProject"]);

/** The shared keys a stored payload (zustand envelope) holds, sanitized; null when unreadable. */
function storedShared(raw: string | null): Record<string, unknown> | null {
  if (raw === null) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return null;
  }
  const state = parsed && typeof parsed === "object" ? (parsed as { state?: unknown }).state : undefined;
  if (!state || typeof state !== "object" || Array.isArray(state)) return null;
  const clean = sanitizePersistedUI(state) as Record<string, unknown>;
  const out: Record<string, unknown> = {};
  for (const key of SHARED_UI_KEYS) {
    if (key in state && clean[key] !== undefined) out[key] = clean[key];
  }
  return out;
}

/**
 * What this tab stores when storage holds another tab's write that this tab
 * has not heard of yet (its `storage` event is still on the way).
 *
 * `mine` is this tab's whole state as it would store it, `stored` what
 * storage holds now, and `base` the payload this tab was last in step with
 * (what it read at load, stored itself or took over). The shared part is
 * merged three ways, each entry of a map on its own: what this tab changed
 * since `base` is its own, anything else is taken from `stored`. The rest
 * (panes, screen, sidebars) belongs to this tab and is stored as it is.
 * `adopted` is what this tab takes over from the other tab's write.
 */
export function mergeStoredUI(base: string | null, mine: string, stored: string | null): { payload: string; adopted: Partial<SharedUI> | null } {
  const theirs = storedShared(stored);
  let envelope: { state?: Record<string, unknown> };
  try {
    envelope = JSON.parse(mine) as { state?: Record<string, unknown> };
  } catch {
    return { payload: mine, adopted: null };
  }
  const own = envelope?.state;
  if (!theirs || !own || typeof own !== "object") return { payload: mine, adopted: null };
  const before = storedShared(base) ?? {};
  const adopted: Record<string, unknown> = {};
  for (const key of SHARED_UI_KEYS) {
    if (!(key in theirs)) continue;
    let merged: unknown;
    if (SHARED_MAPS.has(key)) {
      const m = (own[key] ?? {}) as Record<string, unknown>;
      const b = (before[key] ?? {}) as Record<string, unknown>;
      const t = theirs[key] as Record<string, unknown>;
      const out: Record<string, unknown> = {};
      for (const entry of new Set([...Object.keys(m), ...Object.keys(t), ...Object.keys(b)])) {
        const value = m[entry] === b[entry] ? t[entry] : m[entry];
        if (value !== undefined) out[entry] = value;
      }
      merged = out;
    } else {
      merged = sameValue(own[key], before[key]) ? theirs[key] : own[key];
    }
    if (!sameValue(merged, own[key])) adopted[key] = merged;
  }
  if (Object.keys(adopted).length === 0) return { payload: mine, adopted: null };
  return {
    payload: JSON.stringify({ ...envelope, state: { ...own, ...adopted } }),
    adopted: adopted as Partial<SharedUI>,
  };
}

/** Converts a raw `ez-code-ui-v4` payload (zustand envelope) to the v5 state. */
export function importLegacyUI(raw: unknown): Partial<PersistedUI> {
  const state = raw && typeof raw === "object" ? (raw as { state?: unknown }).state : undefined;
  if (!state || typeof state !== "object" || Array.isArray(state)) return {};
  return sanitizePersistedUI(state, layoutFromV4(state as Record<string, unknown>));
}

/** zustand `migrate`: older versions of the v5 key are re-sanitized. */
export function migratePersistedUI(persisted: unknown, _version: number): Partial<PersistedUI> {
  return sanitizePersistedUI(persisted);
}

interface KeyValueStore {
  getItem(key: string): string | null;
}

/**
 * Reads the v5 key; when it is missing, returns the imported v4 state in the
 * zustand envelope. Never writes or removes the legacy key.
 */
export function readPersistedUI(store: KeyValueStore): string | null {
  const current = store.getItem(UI_STORAGE_KEY);
  if (current !== null) return current;
  const legacy = store.getItem(LEGACY_UI_STORAGE_KEY);
  if (legacy === null) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(legacy);
  } catch {
    return null;
  }
  const state = importLegacyUI(parsed);
  if (Object.keys(state).length === 0) return null;
  return JSON.stringify({ state, version: UI_STORAGE_VERSION });
}
