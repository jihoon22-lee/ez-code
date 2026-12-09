import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, type MenuNode } from "../../ui/menu-model";
import type { Project, Provider, Session, Workspace } from "../types";
import {
  buildProjectMenu,
  buildWorkspaceMenu,
  primaryWorkspace,
  unregisterBlock,
  type ProjectMenuActions,
  type ProjectMenuState,
  type WorkspaceMenuActions,
} from "./project-menus";

const noop = () => {};
const ws = (over: Partial<Workspace> = {}): Workspace => ({ id: "w1", directory: "/r/app", ...over });
const project = (over: Partial<Project> = {}): Project => ({ id: "proj", name: "app", directory: "/r/app", workspaces: [ws()], ...over }) as Project;
const session = (over: Partial<Session> = {}): Session => ({
  key: "p~1", native: "1", provider: "p", project: "proj", workspace: "w1", title: "t", status: "idle", updated: 1,
  attention: { known: true, permissions: 0, questions: 0 }, ...over,
});
const actions: ProjectMenuActions = {
  newSession: noop, openTerminal: noop, openFiles: noop, openGit: noop, toggleFavorite: noop, collapseAll: noop,
  expandAll: noop, copyPath: noop, settings: noop, unregister: noop,
};
const state = (over: Partial<ProjectMenuState> = {}): ProjectMenuState => ({
  project: project(), canStartSession: true, projectCount: 3, collapsedCount: 1, ...over,
});
const entry = (nodes: MenuNode[], id: string) => findEntry(nodes, id)!;

describe("buildProjectMenu", () => {
  it("lists the project actions in order", () => {
    expect(flattenEntries(buildProjectMenu(state(), actions)).map((e) => e.id)).toEqual([
      "new-session", "terminal", "files", "git", "favorite", "collapse-all", "expand-all", "copy-path", "settings", "unregister",
    ]);
  });

  it("disables a new session without a running provider", () => {
    const menu = buildProjectMenu(state({ canStartSession: false }), actions);
    expect(entry(menu, "new-session").disabled).toBe(true);
    expect(entry(menu, "new-session").reason).toBeTruthy();
  });

  it("disables the workspace tools for a project without a workspace", () => {
    const menu = buildProjectMenu(state({ project: project({ workspaces: [] }) }), actions);
    for (const id of ["terminal", "files", "git"]) expect(entry(menu, id).disabled).toBe(true);
  });

  it("labels the favorite toggle by its state", () => {
    expect(entry(buildProjectMenu(state(), actions), "favorite").label).toBe("즐겨찾기");
    expect(entry(buildProjectMenu(state({ project: project({ favorite: true }) }), actions), "favorite").label).toBe("즐겨찾기 해제");
  });

  it("offers only the bulk fold action that would change something", () => {
    const ids = (n: number) => flattenEntries(buildProjectMenu(state({ collapsedCount: n }), actions)).map((e) => e.id);
    expect(ids(0)).toContain("collapse-all");
    expect(ids(0)).not.toContain("expand-all");
    expect(ids(3)).toContain("expand-all");
    expect(ids(3)).not.toContain("collapse-all");
    expect(ids(1)).toEqual(expect.arrayContaining(["collapse-all", "expand-all"]));
  });

  it("keeps the unregistration block and its reason, and marks it dangerous", () => {
    const menu = buildProjectMenu(state({ unregisterBlock: "실행 중인 작업이 1개 있습니다" }), actions);
    expect(entry(menu, "unregister").disabled).toBe(true);
    expect(entry(menu, "unregister").reason).toBe("실행 중인 작업이 1개 있습니다");
    expect(entry(menu, "unregister").danger).toBe(true);
    expect(entry(buildProjectMenu(state(), actions), "unregister").disabled).toBe(false);
  });
});

describe("unregisterBlock", () => {
  it("allows a project that is idle and known", () => {
    expect(unregisterBlock(project(), [session()])).toBeUndefined();
    expect(unregisterBlock(project(), [])).toBeUndefined();
  });

  it("blocks on running work, pending requests and unknown state of its own sessions only", () => {
    expect(unregisterBlock(project(), [session({ status: "running" })])).toMatch(/실행 중/);
    expect(unregisterBlock(project(), [session({ attention: { known: true, permissions: 1, questions: 1 } })])).toMatch(/2건/);
    expect(unregisterBlock(project(), [session({ attention: { known: false, permissions: 0, questions: 0 } })])).toMatch(/확인할 수 없습니다/);
    expect(unregisterBlock(project(), [session({ project: "other", status: "running" })])).toBeUndefined();
  });

  it("blocks while any provider is not ready, as the Daemon does", () => {
    const ready = { id: "p", name: "OpenCode", lifecycle: "running", health: { api: true } } as Provider;
    expect(unregisterBlock(project(), [], [ready])).toBeUndefined();
    expect(unregisterBlock(project(), [], [{ ...ready, lifecycle: "restarting" } as Provider])).toMatch(/OpenCode/);
    expect(unregisterBlock(project(), [], [{ ...ready, health: { api: false } } as Provider])).toMatch(/확인할 수 없습니다/);
  });

  it("does not count an offline session as running", () => {
    expect(unregisterBlock(project(), [session({ status: "running", offline: true })])).toBeUndefined();
  });
});

describe("primaryWorkspace", () => {
  it("prefers the primary flag, then the project's own directory, then the first", () => {
    const a = ws({ id: "a", directory: "/r/wt" });
    const b = ws({ id: "b", directory: "/r/app" });
    const c = ws({ id: "c", directory: "/r/x", primary: true });
    expect(primaryWorkspace(project({ workspaces: [a, b, c] }))?.id).toBe("c");
    expect(primaryWorkspace(project({ workspaces: [a, b] }))?.id).toBe("b");
    expect(primaryWorkspace(project({ workspaces: [a] }))?.id).toBe("a");
    expect(primaryWorkspace(project({ workspaces: [] }))).toBeUndefined();
  });
});

describe("buildWorkspaceMenu", () => {
  const wa: WorkspaceMenuActions = { newSession: noop, openTerminal: noop, openFiles: noop, copyPath: noop, copyBranch: noop };
  it("offers session, tools and copies", () => {
    const menu = buildWorkspaceMenu({ workspace: ws({ branch: "main" }), canStartSession: true }, wa);
    expect(flattenEntries(menu).map((e) => e.id)).toEqual(["new-session", "terminal", "files", "copy-path", "copy-branch"]);
    expect(entry(menu, "copy-branch").disabled).toBe(false);
  });

  it("disables the branch copy without a branch and the session without a provider", () => {
    const menu = buildWorkspaceMenu({ workspace: ws(), canStartSession: false }, wa);
    expect(entry(menu, "copy-branch").disabled).toBe(true);
    expect(entry(menu, "new-session").disabled).toBe(true);
  });
});
