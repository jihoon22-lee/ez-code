import { describe, expect, it } from "vitest";
import { buildSessionForest, getSessionForest, matchWithAncestors, parentKeyOf, runningRoots } from "./session-forest";
import type { Session } from "./types";

let clock = 1000;
function s(native: string, opts: Partial<Session> = {}): Session {
  return {
    key: `p~${native}`,
    native,
    provider: "p",
    project: "proj",
    workspace: "ws",
    title: native,
    status: "idle",
    updated: clock--,
    attention: { known: true, permissions: 0, questions: 0 },
    ...opts,
  };
}

describe("buildSessionForest", () => {
  it("nests children and grandchildren under their root", () => {
    const f = buildSessionForest([s("root"), s("kid", { parentNative: "root" }), s("grand", { parentNative: "kid" }), s("other")]);
    expect(f.roots.map((r) => r.native)).toEqual(["root", "other"]);
    expect(f.children.get("p~root")?.map((c) => c.native)).toEqual(["kid"]);
    expect(f.rootOf("p~grand")).toBe("p~root");
    expect(f.depthOf("p~grand")).toBe(2);
    expect(f.ancestors("p~grand")).toEqual(["p~kid", "p~root"]);
    expect(f.descendants("p~root").map((d) => [d.session.native, d.depth])).toEqual([["kid", 1], ["grand", 2]]);
    expect(f.rootOf("p~unknown")).toBe("p~unknown");
  });

  it("builds the parent key from provider and Native ID", () => {
    expect(parentKeyOf({ provider: "provider-v2", parentNative: "ses_1" })).toBe("provider-v2~ses_1");
    expect(parentKeyOf({ provider: "provider-v2" })).toBe("");
  });

  it("treats orphans as roots: missing parent, other workspace or project, other archive state, other provider", () => {
    const f = buildSessionForest([
      s("parent"),
      s("missing", { parentNative: "nope" }),
      s("otherWs", { parentNative: "parent", workspace: "ws2" }),
      s("otherProject", { parentNative: "parent", project: "proj2" }),
      s("archived", { parentNative: "parent", archived: true }),
      { ...s("otherProvider", { parentNative: "parent" }), provider: "q", key: "q~otherProvider" },
    ]);
    expect(f.roots).toHaveLength(6);
    expect(f.children.size).toBe(0);
  });

  it("breaks parent cycles deterministically", () => {
    const f = buildSessionForest([s("b", { parentNative: "a" }), s("a", { parentNative: "b" }), s("c", { parentNative: "c" })]);
    expect(f.roots.map((r) => r.key).sort()).toEqual(["p~a", "p~c"]);
    expect(f.parentOf.get("p~b")).toBe("p~a");
    expect(f.rootOf("p~b")).toBe("p~a");
  });

  it("orders children running first, then newest, keeping roots in input order", () => {
    const f = buildSessionForest([
      s("root"),
      s("old", { parentNative: "root", updated: 1 }),
      s("new", { parentNative: "root", updated: 5 }),
      s("busy", { parentNative: "root", updated: 2, status: "running" }),
      s("offlineBusy", { parentNative: "root", updated: 3, status: "running", offline: true }),
    ]);
    expect(f.children.get("p~root")?.map((c) => c.native)).toEqual(["busy", "new", "offlineBusy", "old"]);
  });

  it("aggregates running and pending counts of the subtree", () => {
    const f = buildSessionForest([
      s("root", { attention: { known: true, permissions: 1, questions: 0 } }),
      s("kid", { parentNative: "root", status: "running" }),
      s("grand", { parentNative: "kid", attention: { known: true, permissions: 1, questions: 2 } }),
      s("idle"),
    ]);
    expect(f.stats("p~root")).toEqual({ count: 2, running: 1, pending: 3 });
    expect(runningRoots(f).map((r) => r.native)).toEqual(["root"]);
  });

  it("is memoized per array identity", () => {
    const list = [s("x")];
    expect(getSessionForest(list)).toBe(getSessionForest(list));
    expect(getSessionForest([...list])).not.toBe(getSessionForest(list));
  });
});

describe("matchWithAncestors", () => {
  it("shows a matching child under its expanded ancestors", () => {
    const f = buildSessionForest([s("root"), s("kid", { parentNative: "root" }), s("grand", { parentNative: "kid", title: "needle" }), s("x")]);
    const { visible, expand } = matchWithAncestors(f, (x) => x.title.includes("needle"));
    expect([...visible].sort()).toEqual(["p~grand", "p~kid", "p~root"]);
    expect([...expand].sort()).toEqual(["p~kid", "p~root"]);
  });
});
