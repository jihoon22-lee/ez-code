import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, type MenuNode } from "../../ui/menu-model";
import type { Project, Workspace } from "../types";
import {
  buildProjectMenu,
  buildWorkspaceMenu,
  type ProjectMenuActions,
  type ProjectMenuState,
  type WorkspaceMenuActions,
} from "./project-menus";

const noop = () => {};
const ws = (over: Partial<Workspace> = {}): Workspace => ({ id: "w1", host: "h", directory: "/r/app", ...over });
const project = (over: Partial<Project> = {}): Project => ({ id: "proj", name: "app", directory: "/r/app", workspaces: [ws()], ...over }) as Project;
const actions: ProjectMenuActions = {
  newSession: noop, openTerminal: noop, openFiles: noop, showWorktrees: noop, openGit: noop, toggleFavorite: noop, collapseAll: noop,
  expandAll: noop, copyPath: noop, settings: noop, unregister: noop,
};
const state = (over: Partial<ProjectMenuState> = {}): ProjectMenuState => ({
  project: project(), canStartSession: true, projectCount: 3, collapsedCount: 1, ...over,
});
const entry = (nodes: MenuNode[], id: string) => findEntry(nodes, id)!;

describe("buildProjectMenu", () => {
  it("lists the project actions in order", () => {
    expect(flattenEntries(buildProjectMenu(state(), actions)).map((e) => e.id)).toEqual([
      "new-session", "terminal", "files", "git", "worktrees", "favorite", "collapse-all", "expand-all", "copy-path", "settings", "unregister",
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

  it("always leads to the end of a registration: what is in its way is told there", () => {
    const unregister = entry(buildProjectMenu(state(), actions), "unregister");
    expect(unregister).toMatchObject({ danger: true });
    expect(unregister.disabled).toBeFalsy();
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
