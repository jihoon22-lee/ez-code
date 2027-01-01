import { describe, expect, it } from "vitest";
import {
  importLegacyUI,
  mergeStoredUI,
  LEGACY_UI_STORAGE_KEY,
  MAX_FLAG_ENTRIES,
  migratePersistedUI,
  readPersistedUI,
  sanitizePersistedUI,
  sharedUIChanges,
  UI_STORAGE_KEY,
  UI_STORAGE_VERSION,
} from "./ui-persist";

const memory = (entries: Record<string, string>) => ({ getItem: (k: string) => entries[k] ?? null });

// Shape written by v0.6.x (zustand persist, name "ez-code-ui-v4").
const v4Split = {
  version: 0,
  state: {
    theme: "light",
    reducedMotion: true,
    desktopNotifications: false,
    leftSidebarOpen: true,
    rightSidebarOpen: true,
    rightTab: "git",
    terminalDockedBottom: false,
    mainView: "session",
    openTabs: ["p~a", "p~b", "p~c"],
    splitMode: true,
    focusedPane: "right",
    activeSessionLeft: "p~a",
    activeSessionRight: "p~c",
    collapsedProjects: { proj1: true, proj2: false },
    pinnedSessions: { "p~b": true },
    workspaceByProject: { proj1: "ws1" },
    runningSendMode: "steer",
  },
};

describe("importLegacyUI", () => {
  it("keeps preferences and turns the shared tab bar into panes", () => {
    const s = importLegacyUI(v4Split);
    expect(s.theme).toBe("light");
    expect(s.reducedMotion).toBe(true);
    expect(s.rightSidebarOpen).toBe(true);
    expect(s.rightTab).toBe("git");
    expect(s.runningSendMode).toBe("steer");
    expect(s.collapsedProjects).toEqual({ proj1: true });
    expect(s.pinnedSessions).toEqual({ "p~b": true });
    expect(s.workspaceByProject).toEqual({ proj1: "ws1" });
    expect(s.mainView).toBe("session");
    expect(s.layout?.left).toEqual({ tabs: ["p~a", "p~b"], active: "p~a" });
    expect(s.layout?.right).toEqual({ tabs: ["p~c"], active: "p~c" });
    expect(s.layout?.focused).toBe("right");
  });

  it("collapses a v4 split that showed the same session twice", () => {
    const s = importLegacyUI({
      state: { ...v4Split.state, activeSessionRight: "p~a", focusedPane: "right" },
    });
    expect(s.layout?.right).toBeNull();
    expect(s.layout?.focused).toBe("left");
    expect(s.layout?.left.tabs).toEqual(["p~a", "p~b", "p~c"]);
  });

  it("adds an active session missing from openTabs", () => {
    const s = importLegacyUI({ state: { openTabs: [], activeSessionLeft: "p~z", mainView: "session" } });
    expect(s.layout?.left).toEqual({ tabs: ["p~z"], active: "p~z" });
  });

  it("never drops the active tab when bounding a large v4 tab list", () => {
    const openTabs = Array.from({ length: 100 }, (_, i) => `p~k${i}`);
    const s = importLegacyUI({ state: { openTabs, activeSessionLeft: "p~k0", mainView: "session" } });
    expect(s.layout?.left.active).toBe("p~k0");
    expect(s.layout?.left.tabs).toContain("p~k0");
    expect(s.layout?.left.tabs.length).toBe(24);
  });

  it("tolerates malformed payloads", () => {
    expect(importLegacyUI(null)).toEqual({});
    expect(importLegacyUI({ state: [] })).toEqual({});
    const s = importLegacyUI({
      state: { theme: "neon", openTabs: "p~a", splitMode: "yes", rightTab: "nope", pinnedSessions: ["x"], collapsedProjects: { a: "true" }, mainView: "session" },
    });
    expect(s.theme).toBeUndefined();
    expect(s.rightTab).toBeUndefined();
    expect(s.pinnedSessions).toEqual({});
    expect(s.collapsedProjects).toEqual({});
    expect(s.layout?.left.tabs).toEqual([]);
    expect(s.mainView).toBe("overview");
  });

  it("bounds flag maps", () => {
    const pins: Record<string, boolean> = {};
    for (let i = 0; i < MAX_FLAG_ENTRIES + 10; i++) pins[`k${i}`] = true;
    const s = importLegacyUI({ state: { pinnedSessions: pins } });
    expect(Object.keys(s.pinnedSessions ?? {})).toHaveLength(MAX_FLAG_ENTRIES);
    expect(s.pinnedSessions?.[`k${MAX_FLAG_ENTRIES + 9}`]).toBe(true);
  });
});

describe("readPersistedUI", () => {
  it("prefers the v5 key and never consults v4 when it exists", () => {
    const v5 = JSON.stringify({ state: { theme: "dark" }, version: 1 });
    expect(readPersistedUI(memory({ [UI_STORAGE_KEY]: v5, [LEGACY_UI_STORAGE_KEY]: JSON.stringify(v4Split) }))).toBe(v5);
  });

  it("imports v4 once when v5 is missing", () => {
    const raw = readPersistedUI(memory({ [LEGACY_UI_STORAGE_KEY]: JSON.stringify(v4Split) }));
    const parsed = JSON.parse(raw!);
    expect(parsed.version).toBe(UI_STORAGE_VERSION);
    expect(parsed.state.layout.right.tabs).toEqual(["p~c"]);
  });

  it("returns null for missing or corrupt legacy data", () => {
    expect(readPersistedUI(memory({}))).toBeNull();
    expect(readPersistedUI(memory({ [LEGACY_UI_STORAGE_KEY]: "{not json" }))).toBeNull();
    expect(readPersistedUI(memory({ [LEGACY_UI_STORAGE_KEY]: "42" }))).toBeNull();
  });
});

describe("migratePersistedUI", () => {
  it("re-sanitizes an older v5 payload", () => {
    const s = migratePersistedUI({ layout: { left: { tabs: ["a", "a"], active: "a" } }, mainView: "session", expandedSessions: { a: true, b: 1 } }, 0);
    expect(s.layout?.left.tabs).toEqual(["a"]);
    expect(s.mainView).toBe("session");
    expect(s.expandedSessions).toEqual({ a: true });
  });
});

describe("sharedUIChanges", () => {
  const mine = {
    theme: "dark" as const,
    reducedMotion: false,
    desktopNotifications: false,
    collapsedProjects: { p1: true },
    pinnedSessions: { "p~a": true },
    expandedSessions: {},
    workspaceByProject: { p1: "w1" },
    runningSendMode: "queue" as const,
  };
  // What another tab stored: the whole state, with its own panes and sidebars.
  const stored = (change: Record<string, unknown>) =>
    JSON.stringify({
      state: {
        ...mine,
        leftSidebarOpen: false,
        rightSidebarOpen: true,
        rightTab: "git",
        terminalDockedBottom: true,
        mainView: "session",
        layout: { left: { tabs: ["p~z"], active: "p~z" }, right: null, focused: "left", views: {} },
        ...change,
      },
      version: UI_STORAGE_VERSION,
    });

  it("takes a pin and a preference another tab stored, and nothing that belongs to a tab", () => {
    expect(sharedUIChanges(mine, stored({ pinnedSessions: { "p~a": true, "p~b": true }, theme: "light" }))).toEqual({
      pinnedSessions: { "p~a": true, "p~b": true },
      theme: "light",
    });
  });

  it("takes an unpin, an unfolded project and a worktree choice too", () => {
    expect(sharedUIChanges(mine, stored({ pinnedSessions: {}, collapsedProjects: {}, workspaceByProject: { p1: "w2" } }))).toEqual({
      pinnedSessions: {},
      collapsedProjects: {},
      workspaceByProject: { p1: "w2" },
    });
  });

  it("is null when the shared state is the same, in whatever order it was stored", () => {
    expect(sharedUIChanges(mine, stored({}))).toBeNull();
    const two = { ...mine, pinnedSessions: { a: true, b: true } };
    expect(sharedUIChanges(two, stored({ pinnedSessions: { b: true, a: true } }))).toBeNull();
  });

  it("keeps this tab's value for a key the stored state does not have or has wrong", () => {
    const partial = JSON.stringify({ state: { theme: "light", runningSendMode: "nope" }, version: UI_STORAGE_VERSION });
    expect(sharedUIChanges(mine, partial)).toEqual({ theme: "light" });
  });

  it("is null for missing or unreadable storage", () => {
    expect(sharedUIChanges(mine, null)).toBeNull();
    expect(sharedUIChanges(mine, "{not json")).toBeNull();
    expect(sharedUIChanges(mine, "42")).toBeNull();
    expect(sharedUIChanges(mine, JSON.stringify({ version: 1 }))).toBeNull();
  });
});

describe("the screen to restore", () => {
  const tabs = { left: { tabs: ["p~a"], active: "p~a" } };

  it("restores a Project's new-session screen with its Project and workspace", () => {
    const s = sanitizePersistedUI({ mainView: "draft", draftProjectId: "proj1", draftWorkspaceId: "ws2", layout: tabs });
    expect(s).toMatchObject({ mainView: "draft", draftProjectId: "proj1", draftWorkspaceId: "ws2" });
    expect(sanitizePersistedUI({ mainView: "draft", draftProjectId: "proj1" })).toMatchObject({
      mainView: "draft",
      draftProjectId: "proj1",
      draftWorkspaceId: "",
    });
  });

  it("starts on 전체 프로젝트 for a new-session screen that names no Project", () => {
    for (const raw of [{ mainView: "draft" }, { mainView: "draft", draftProjectId: "" }, { mainView: "draft", draftProjectId: 7 }]) {
      const s = sanitizePersistedUI(raw);
      expect(s.mainView).toBe("overview");
      expect(s.draftProjectId).toBeUndefined();
    }
  });

  it("restores the last session, and no Project of an earlier new-session screen with it", () => {
    const s = sanitizePersistedUI({ mainView: "session", draftProjectId: "proj1", layout: tabs });
    expect(s.mainView).toBe("session");
    expect(s.draftProjectId).toBeUndefined();
    expect(sanitizePersistedUI({ mainView: "usage", layout: tabs }).mainView).toBe("overview");
  });

  it("starts on 전체 프로젝트 for a screen only a newer web knows, such as 진단", () => {
    // A web rolled back from v0.8 may find the newer screen's name stored.
    for (const mainView of ["diagnostics", "providers", "collection", "something-later"]) {
      expect(sanitizePersistedUI({ mainView, layout: tabs }).mainView, mainView).toBe("overview");
    }
    expect(migratePersistedUI({ mainView: "diagnostics", layout: tabs }, 0).mainView).toBe("overview");
  });
});

describe("mergeStoredUI", () => {
  const env = (state: Record<string, unknown>) => JSON.stringify({ state, version: 1 });
  const stateOf = (payload: string) => JSON.parse(payload).state;

  it("keeps this tab's edits and takes the other tab's, entry by entry", () => {
    const base = env({ theme: "dark", pinnedSessions: { a: true, b: true }, collapsedProjects: { p: true } });
    const mine = env({ theme: "dark", pinnedSessions: { a: true }, collapsedProjects: { p: true, q: true }, rightTab: "git" });
    const stored = env({ theme: "light", pinnedSessions: { a: true, b: true, c: true }, collapsedProjects: {}, rightTab: "files" });
    const { payload, adopted } = mergeStoredUI(base, mine, stored);
    expect(stateOf(payload)).toEqual({ theme: "light", pinnedSessions: { a: true, c: true }, collapsedProjects: { q: true }, rightTab: "git" });
    expect(adopted).toEqual({ theme: "light", pinnedSessions: { a: true, c: true }, collapsedProjects: { q: true } });
  });

  it("lets this tab's change win when both tabs changed the same value", () => {
    const base = env({ theme: "dark", pinnedSessions: { a: true } });
    const mine = env({ theme: "system", pinnedSessions: {} });
    const stored = env({ theme: "light", pinnedSessions: { a: true } });
    expect(mergeStoredUI(base, mine, stored)).toEqual({ payload: mine, adopted: null });
  });

  it("stores this tab's state as it is when storage holds nothing readable or nothing shared", () => {
    const mine = env({ theme: "dark", pinnedSessions: { a: true } });
    expect(mergeStoredUI(null, mine, null)).toEqual({ payload: mine, adopted: null });
    expect(mergeStoredUI(mine, mine, "{not json")).toEqual({ payload: mine, adopted: null });
    expect(mergeStoredUI(mine, mine, env({ layout: {} }))).toEqual({ payload: mine, adopted: null });
  });

  it("takes entries another tab added when this tab read nothing at load", () => {
    const mine = env({ theme: "dark", pinnedSessions: { a: true } });
    const { adopted } = mergeStoredUI(null, mine, env({ theme: "light", pinnedSessions: { b: true } }));
    // Without a base, a single value is this tab's; a map entry this tab never had is the other tab's.
    expect(adopted).toEqual({ pinnedSessions: { a: true, b: true } });
  });
});

describe("the tools seen before the one shown", () => {
  const seen = (toolsBefore: unknown, rightTab: unknown = "git") => sanitizePersistedUI({ rightTab, toolsBefore }).toolsBefore;

  it("are restored in their order", () => {
    expect(seen(["files", "usage"])).toEqual(["files", "usage"]);
  });

  it("are those this web knows, each once, without the one shown", () => {
    expect(seen(["files", "panels", 3, "usage", "files", "git"])).toEqual(["files", "usage"]);
  });

  it("are left as they start when what an older web stored has none, or has something else", () => {
    expect(sanitizePersistedUI({ rightTab: "git" })).not.toHaveProperty("toolsBefore");
    expect(sanitizePersistedUI({ rightTab: "git", toolsBefore: "usage" })).not.toHaveProperty("toolsBefore");
  });
});

describe("the Surface tab", () => {
  it("is restored as the tools tab that was open", () => {
    expect(sanitizePersistedUI({ rightTab: "surfaces" }).rightTab).toBe("surfaces");
  });

  it("is dropped when the value is not a tab this web knows, as a web before v0.9.1 drops it", () => {
    expect(sanitizePersistedUI({ rightTab: "panels" }).rightTab).toBeUndefined();
  });
});
