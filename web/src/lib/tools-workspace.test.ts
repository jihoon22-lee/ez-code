import { describe, expect, it } from "vitest";
import { aimToolsAt, resolveToolsWorkspace, TOOLS_PICK_LIMIT, toolsPickKey, withToolsPick, type ToolsWorkspaceInput } from "./tools-workspace";
import type { Project } from "./types";

const projects = [
  { id: "p1", name: "one", directory: "/one", workspaces: [{ id: "a", directory: "/one" }, { id: "b", directory: "/one-b" }] },
  { id: "p2", name: "two", directory: "/two", workspaces: [{ id: "c", directory: "/two" }] },
] as Project[];
const onA = { key: "x~1", project: "p1", workspace: "a" };
const onC = { key: "x~2", project: "p2", workspace: "c" };

const input = (over: Partial<ToolsWorkspaceInput> = {}): ToolsWorkspaceInput => ({
  projects,
  focusedKey: over.session?.key ?? "",
  toolsScope: null,
  picked: {},
  workspaceByProject: {},
  ...over,
});
const shown = (over: Partial<ToolsWorkspaceInput> = {}) => {
  const r = resolveToolsWorkspace(input(over));
  return [r.project?.id, r.workspace?.id];
};

describe("resolveToolsWorkspace", () => {
  it("follows the focused session's workspace", () => {
    expect(shown({ session: onA })).toEqual(["p1", "a"]);
    expect(shown({ session: onC })).toEqual(["p2", "c"]);
  });

  it("uses the worktree picked by hand for that session, and only for it", () => {
    const picked = { [toolsPickKey("p1", onA.key)]: "b" };
    expect(shown({ session: onA, picked })).toEqual(["p1", "b"]);
    // Another session of the same project is not stuck with that choice.
    expect(shown({ session: { key: "x~9", project: "p1", workspace: "a" }, picked })).toEqual(["p1", "a"]);
    // A pick that names a workspace the project no longer has is ignored.
    expect(shown({ session: onA, picked: { [toolsPickKey("p1", onA.key)]: "gone" } })).toEqual(["p1", "a"]);
  });

  it("without a focused session shows the first project, on the worktree last picked for it", () => {
    expect(shown()).toEqual(["p1", "a"]);
    expect(shown({ workspaceByProject: { p1: "b" } })).toEqual(["p1", "b"]);
    expect(shown({ picked: { [toolsPickKey("p1", "")]: "b" } })).toEqual(["p1", "b"]);
    // With a session focused, its own workspace wins over the project's last pick.
    expect(shown({ session: onA, workspaceByProject: { p1: "b" } })).toEqual(["p1", "a"]);
  });

  it("without a focused session stays where the tools were, and in that project when the worktree is gone", () => {
    const last = { projectId: "p2", workspaceId: "c" };
    expect(shown({ last })).toEqual(["p2", "c"]);
    expect(shown({ last: { projectId: "p1", workspaceId: "b" } })).toEqual(["p1", "b"]);
    // The worktree was put away, and the session that worked in it went with it.
    expect(shown({ last: { projectId: "p2", workspaceId: "gone" }, workspaceByProject: { p2: "gone" } })).toEqual(["p2", "c"]);
    // So was the project: nothing but the first one is left to show.
    expect(shown({ last: { projectId: "gone", workspaceId: "c" } })).toEqual(["p1", "a"]);
    // A session and a menu say where; what was before them does not matter.
    expect(shown({ session: onA, last })).toEqual(["p1", "a"]);
    expect(shown({ last, toolsScope: { projectId: "p1", workspaceId: "b", forKey: "" } })).toEqual(["p1", "b"]);
  });

  it("goes where a sidebar menu pointed the tools, while the same session stays focused", () => {
    const toolsScope = { projectId: "p2", workspaceId: "c", forKey: onA.key };
    expect(shown({ session: onA, toolsScope })).toEqual(["p2", "c"]);
    expect(shown({ session: onA, toolsScope, picked: { [toolsPickKey("p2", onA.key)]: "c" } })).toEqual(["p2", "c"]);
    // Another session is focused: the pointer does not apply.
    expect(shown({ session: { key: "x~9", project: "p1", workspace: "b" }, toolsScope })).toEqual(["p1", "b"]);
    // A pointer at a project that is gone falls back to the session.
    expect(shown({ session: onA, toolsScope: { projectId: "nope", workspaceId: "c", forKey: onA.key } })).toEqual(["p1", "a"]);
  });

  it("has no project when the focused session's project is not registered", () => {
    expect(shown({ session: { key: "x~3", project: "nope", workspace: "z" } })).toEqual([undefined, undefined]);
    expect(resolveToolsWorkspace(input({ projects: [] }))).toEqual({});
  });

  it("falls back to the project's first workspace when the session's own is gone", () => {
    expect(shown({ session: { key: "x~4", project: "p1", workspace: "removed" } })).toEqual(["p1", "a"]);
  });
});

describe("withToolsPick", () => {
  it("records the newest pick and stays bounded", () => {
    let picked: Record<string, string> = {};
    for (let i = 0; i < TOOLS_PICK_LIMIT + 5; i++) picked = withToolsPick(picked, `k${i}`, "w");
    expect(Object.keys(picked)).toHaveLength(TOOLS_PICK_LIMIT);
    expect(picked.k0).toBeUndefined();
    picked = withToolsPick(picked, "k5", "other");
    expect(Object.keys(picked).at(-1)).toBe("k5");
    expect(picked.k5).toBe("other");
  });
});

describe("aimToolsAt", () => {
  const picked = { [toolsPickKey("p1", onA.key)]: "b" };
  const after = (over: Partial<ToolsWorkspaceInput>, workspaceId: string) => {
    const base = input(over);
    const aimed = aimToolsAt(base, workspaceId);
    return { ...aimed, shown: resolveToolsWorkspace({ ...base, ...aimed }).workspace?.id };
  };

  it("drops a hand-picked worktree when a request is for the session's own workspace", () => {
    // Files show worktree b; a file link in the conversation is for a.
    const r = after({ session: onA, picked }, "a");
    expect(r.shown).toBe("a");
    expect(r.picked).toEqual({});
    expect(r.toolsScope).toBeNull();
  });

  it("changes nothing when the tools already show the requested workspace", () => {
    const base = input({ session: onA, picked });
    const r = aimToolsAt(base, "b");
    expect(r.picked).toBe(base.picked);
    expect(r.toolsScope).toBeNull();
  });

  it("keeps a menu's pointer at the requested workspace and drops one at another", () => {
    const toC = { projectId: "p2", workspaceId: "c", forKey: onA.key };
    expect(after({ session: onA, toolsScope: toC }, "c").toolsScope).toEqual(toC);
    const r = after({ session: onA, toolsScope: toC }, "a");
    expect(r.toolsScope).toBeNull();
    expect(r.shown).toBe("a");
  });

  it("points the tools at a workspace that neither the session nor a pick leads to", () => {
    const r = after({ session: onA }, "c");
    expect(r.toolsScope).toEqual({ projectId: "p2", workspaceId: "c", forKey: onA.key });
    expect(r.shown).toBe("c");
    // With no session focused, a request for the second worktree of the first project.
    expect(after({}, "b").shown).toBe("b");
  });

  it("leaves the pointers alone for a workspace that is not registered", () => {
    const r = after({ session: onA }, "unknown");
    expect(r.toolsScope).toBeNull();
    expect(r.shown).toBe("a");
  });
});
