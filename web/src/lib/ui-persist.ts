// Persisted UI preferences and pane layout.
//
// v0.7 stores under a new key. The v0.6 key (`ez-code-ui-v4`) is only read,
// once, when the new key is missing, so rolling the Gateway back to v0.6
// still finds its own untouched state.

import { layoutFromV4, sanitizeLayout, type PaneLayout } from "./pane-layout";

export const UI_STORAGE_KEY = "ez-code-ui-v5";
export const LEGACY_UI_STORAGE_KEY = "ez-code-ui-v4";
export const UI_STORAGE_VERSION = 1;
export const MAX_FLAG_ENTRIES = 200;

export type PersistedTheme = "system" | "dark" | "light";
export type PersistedRightTab = "files" | "git" | "github" | "usage" | "extensions" | "terminal";

export interface PersistedUI {
  theme: PersistedTheme;
  reducedMotion?: boolean;
  desktopNotifications: boolean;
  leftSidebarOpen: boolean;
  rightSidebarOpen: boolean;
  rightTab: PersistedRightTab;
  terminalDockedBottom: boolean;
  mainView: "overview" | "session";
  layout: PaneLayout;
  collapsedProjects: Record<string, boolean>;
  pinnedSessions: Record<string, boolean>;
  expandedSessions: Record<string, boolean>;
  workspaceByProject: Record<string, string>;
  runningSendMode: "queue" | "steer";
}

const RIGHT_TABS: PersistedRightTab[] = ["files", "git", "github", "usage", "extensions", "terminal"];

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
  if (s.theme === "system" || s.theme === "dark" || s.theme === "light") out.theme = s.theme;
  if (typeof s.reducedMotion === "boolean") out.reducedMotion = s.reducedMotion;
  if (typeof s.desktopNotifications === "boolean") out.desktopNotifications = s.desktopNotifications;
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
  return out;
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
