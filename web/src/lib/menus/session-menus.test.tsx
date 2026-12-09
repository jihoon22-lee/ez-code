import { describe, expect, it } from "vitest";
import { findEntry, flattenEntries, type MenuNode } from "../../ui/menu-model";
import { EMPTY_LAYOUT, openTab } from "../pane-layout";
import type { Provider, Session } from "../types";
import {
  buildChipMenu,
  buildDashboardSessionMenu,
  buildSessionMenu,
  buildTabMenu,
  manageBlock,
  placementOf,
  type SessionMenuActions,
  type SessionMenuState,
  type TabMenuActions,
  type TabMenuState,
} from "./session-menus";

const session = (over: Partial<Session> = {}): Session => ({
  key: "p~s1",
  native: "s1",
  provider: "p",
  project: "proj",
  workspace: "ws",
  title: "작업",
  status: "idle",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...over,
});

const provider = (over: Partial<Provider> & { manage?: boolean; review?: boolean } = {}): Provider =>
  ({
    id: "p",
    name: "OpenCode",
    lifecycle: "running",
    health: { api: true },
    capabilities: { manageSessions: over.manage ?? true, readOnlyGitReview: over.review ?? true, reasons: { manageSessions: "서버가 준비되면 활성화됩니다." } },
    ...over,
  }) as Provider;

const noop = () => {};
const actions = (): SessionMenuActions => ({
  open: noop, openBeside: noop, moveToOtherPane: noop, openParent: noop, togglePin: noop, rename: noop, fork: noop,
  collaborate: noop, toggleChildren: noop, copyId: noop, setArchived: noop, remove: noop,
});

const state = (over: Partial<SessionMenuState> = {}): SessionMenuState => {
  const p = provider();
  return {
    session: session(),
    provider: p,
    providers: [p],
    isChild: false,
    pinned: false,
    childCount: 0,
    childrenExpanded: false,
    subtreeRunning: false,
    placement: { openIn: null, split: false, tabsInPane: 0 },
    splitAvailable: true,
    ...over,
  };
};

const ids = (nodes: MenuNode[]) => flattenEntries(nodes).map((e) => e.id);
const entry = (nodes: MenuNode[], id: string) => findEntry(nodes, id)!;

describe("buildSessionMenu (sidebar root)", () => {
  it("offers the full set for an idle root session", () => {
    const menu = buildSessionMenu(state(), actions());
    expect(ids(menu)).toEqual([
      "open", "open-beside", "pin", "rename", "fork",
      "collab-review", "collab-compare", "collab-handoff",
      "copy-id", "archive", "delete",
    ]);
    expect(flattenEntries(menu).every((e) => !e.disabled)).toBe(true);
  });

  it("labels pin, expand and archive by the current state", () => {
    const menu = buildSessionMenu(state({ pinned: true, childCount: 2, childrenExpanded: true, session: session({ archived: true }) }), actions());
    expect(entry(menu, "pin").label).toBe("고정 해제");
    expect(entry(menu, "toggle-children").label).toBe("서브에이전트 접기");
    expect(entry(menu, "archive").label).toBe("보관 해제");
    expect(findEntry(buildSessionMenu(state({ childCount: 1 }), actions()), "toggle-children")?.label).toBe("서브에이전트 펼치기");
    expect(findEntry(buildSessionMenu(state(), actions()), "toggle-children")).toBeUndefined();
  });

  it("hides the split entries without room for two panes", () => {
    const menu = buildSessionMenu(state({ splitAvailable: false }), actions());
    expect(ids(menu)).not.toContain("open-beside");
    expect(ids(menu)).toContain("open");
  });

  it("offers moving instead of opening beside when the session is already open", () => {
    const split = buildSessionMenu(state({ placement: { openIn: "left", split: true, tabsInPane: 2 } }), actions());
    expect(entry(split, "move-pane").label).toBe("반대 패널로 이동");
    expect(ids(split)).not.toContain("open-beside");
    const single = buildSessionMenu(state({ placement: { openIn: "left", split: false, tabsInPane: 1 } }), actions());
    expect(entry(single, "move-pane").disabled).toBe(true);
    expect(entry(single, "move-pane").reason).toBeTruthy();
    const two = buildSessionMenu(state({ placement: { openIn: "left", split: false, tabsInPane: 2 } }), actions());
    expect(entry(two, "move-pane").disabled).toBe(false);
  });

  it("disables management with the provider's reason when it cannot manage sessions", () => {
    const p = provider({ manage: false });
    const menu = buildSessionMenu(state({ provider: p, providers: [p] }), actions());
    for (const id of ["rename", "fork", "archive", "delete"]) {
      expect(entry(menu, id).disabled).toBe(true);
      expect(entry(menu, id).reason).toBe("서버가 준비되면 활성화됩니다.");
    }
    expect(entry(menu, "open").disabled).toBeFalsy();
    expect(entry(menu, "copy-id").disabled).toBeFalsy();
    expect(entry(menu, "pin").disabled).toBeFalsy();
  });

  it("disables management for an unknown provider and an offline session", () => {
    expect(manageBlock(session(), undefined)).toMatch(/Provider/);
    expect(manageBlock(session({ offline: true }), provider())).toMatch(/오프라인/);
    expect(manageBlock(session(), provider())).toBeUndefined();
  });

  it("blocks archive and delete while the session or a sub-agent runs", () => {
    for (const s of [state({ session: session({ status: "running" }) }), state({ subtreeRunning: true })]) {
      const menu = buildSessionMenu(s, actions());
      expect(entry(menu, "archive").disabled).toBe(true);
      expect(entry(menu, "delete").disabled).toBe(true);
      expect(entry(menu, "rename").disabled).toBeFalsy();
      expect(entry(menu, "fork").disabled).toBeFalsy();
    }
  });

  it("allows restoring an archived session but not pinning, branching or collaborating", () => {
    const menu = buildSessionMenu(state({ session: session({ archived: true }) }), actions());
    expect(entry(menu, "archive").disabled).toBeFalsy();
    expect(entry(menu, "pin").disabled).toBe(true);
    expect(entry(menu, "fork").disabled).toBe(true);
    expect(entry(menu, "collab-review").disabled).toBe(true);
  });

  it("does not branch or collaborate from a read-only review session", () => {
    const menu = buildSessionMenu(state({ session: session({ readOnlyReview: true }) }), actions());
    expect(entry(menu, "fork").disabled).toBe(true);
    expect(entry(menu, "collab-compare").disabled).toBe(true);
    expect(entry(menu, "rename").disabled).toBeFalsy();
  });

  it("gates the review on a provider with read-only Git review", () => {
    const p = provider({ review: false });
    const menu = buildSessionMenu(state({ provider: p, providers: [p] }), actions());
    expect(entry(menu, "collab-review").disabled).toBe(true);
    expect(entry(menu, "collab-review").reason).toMatch(/리뷰/);
    expect(entry(menu, "collab-compare").disabled).toBeFalsy();
    const none = buildSessionMenu(state({ providers: [] }), actions());
    expect(entry(none, "collab-compare").disabled).toBe(true);
    const stopped = provider();
    stopped.lifecycle = "stopped";
    expect(entry(buildSessionMenu(state({ providers: [stopped] }), actions()), "collab-handoff").disabled).toBe(true);
  });

  it("passes the chosen collaboration to the action", () => {
    const seen: string[] = [];
    const menu = buildSessionMenu(state(), { ...actions(), collaborate: (a) => seen.push(a) });
    entry(menu, "collab-handoff").onSelect();
    entry(menu, "collab-review").onSelect();
    expect(seen).toEqual(["handoff", "review"]);
  });
});

describe("buildSessionMenu (sub-agent row)", () => {
  const parent = session({ key: "p~root", native: "root" });
  const child = session({ key: "p~kid", native: "kid", parentNative: "root" });

  it("has no pin, archive or collaboration, and goes to the parent", () => {
    const menu = buildSessionMenu(state({ session: child, isChild: true, parent }), actions());
    expect(ids(menu)).toEqual(["open", "open-beside", "open-parent", "rename", "fork", "copy-id", "delete"]);
  });

  it("opens beside only while its root is not open", () => {
    const menu = buildSessionMenu(state({ session: child, isChild: true, parent, placement: { openIn: "left", split: true, tabsInPane: 2 } }), actions());
    expect(ids(menu)).not.toContain("open-beside");
    expect(ids(menu)).not.toContain("move-pane");
  });
});

describe("buildSessionMenu (dashboard)", () => {
  it("offers open, beside, pin and archive only", () => {
    expect(ids(buildDashboardSessionMenu(state(), actions()))).toEqual(["open", "open-beside", "pin", "archive"]);
  });

  it("keeps the archive block while running", () => {
    const menu = buildDashboardSessionMenu(state({ session: session({ status: "running" }) }), actions());
    expect(entry(menu, "archive").disabled).toBe(true);
  });
});

describe("buildDashboardSessionMenu for a sub-agent", () => {
  it("leaves pin and archive to the parent", () => {
    const child = session({ key: "p~kid", native: "kid", parentNative: "root" });
    const menu = buildDashboardSessionMenu(state({ session: child, isChild: true, parent: session({ key: "p~root" }) }), actions());
    expect(ids(menu)).toEqual(["open", "open-beside", "open-parent"]);
  });
});

describe("placementOf", () => {
  it("reads the pane and tab count from the layout", () => {
    let l = openTab(openTab(EMPTY_LAYOUT, "a"), "b");
    expect(placementOf(l, "a")).toEqual({ openIn: "left", split: false, tabsInPane: 2 });
    expect(placementOf(l, "zz")).toEqual({ openIn: null, split: false, tabsInPane: 0 });
    l = openTab(l, "c", { target: "other" });
    expect(placementOf(l, "c")).toEqual({ openIn: "right", split: true, tabsInPane: 1 });
  });
});

const tabState = (over: Partial<TabMenuState> = {}): TabMenuState => ({
  session: session(),
  provider: provider(),
  pinned: false,
  tabKeys: ["p~a", "p~s1", "p~c"],
  split: false,
  splitAvailable: true,
  canSplitCandidate: true,
  ...over,
});
const tabActions = (): TabMenuActions => ({ close: noop, closeOthers: noop, closeRight: noop, closeAll: noop, moveToOtherPane: noop, splitBeside: noop, closePane: noop, togglePin: noop, rename: noop, reveal: noop });

describe("buildTabMenu", () => {
  it("lists the close family, split, pin, rename and reveal", () => {
    expect(ids(buildTabMenu(tabState(), tabActions()))).toEqual(["close", "close-others", "close-right", "close-all", "split", "pin", "rename", "reveal"]);
  });

  it("disables closing others and to the right when there is nothing to close", () => {
    const single = buildTabMenu(tabState({ tabKeys: ["p~s1"] }), tabActions());
    expect(entry(single, "close-others").disabled).toBe(true);
    expect(entry(single, "close-right").disabled).toBe(true);
    const last = buildTabMenu(tabState({ tabKeys: ["p~a", "p~s1"] }), tabActions());
    expect(entry(last, "close-right").disabled).toBe(true);
    expect(entry(last, "close-others").disabled).toBe(false);
    expect(entry(buildTabMenu(tabState(), tabActions()), "close-right").disabled).toBe(false);
  });

  it("moves to the other pane in a split and offers closing the pane", () => {
    const menu = buildTabMenu(tabState({ split: true }), tabActions());
    expect(ids(menu)).toContain("move-pane");
    expect(ids(menu)).toContain("close-pane");
    expect(ids(menu)).not.toContain("split");
  });

  it("splits a single tab only when there is a session to put beside it", () => {
    const calls: string[] = [];
    const only = buildTabMenu(tabState({ tabKeys: ["p~s1"], canSplitCandidate: false }), tabActions());
    expect(entry(only, "split").disabled).toBe(true);
    const ok = buildTabMenu(tabState({ tabKeys: ["p~s1"] }), { ...tabActions(), splitBeside: () => calls.push("beside"), moveToOtherPane: () => calls.push("move") });
    entry(ok, "split").onSelect();
    const many = buildTabMenu(tabState(), { ...tabActions(), splitBeside: () => calls.push("beside"), moveToOtherPane: () => calls.push("move") });
    entry(many, "split").onSelect();
    expect(calls).toEqual(["beside", "move"]);
  });

  it("has no split entries on mobile", () => {
    const ids2 = ids(buildTabMenu(tabState({ splitAvailable: false }), tabActions()));
    expect(ids2).not.toContain("split");
    expect(ids2).not.toContain("move-pane");
  });

  it("gates rename on session management and pin on archive", () => {
    const menu = buildTabMenu(tabState({ provider: provider({ manage: false }), session: session({ archived: true }) }), tabActions());
    expect(entry(menu, "rename").disabled).toBe(true);
    expect(entry(menu, "pin").disabled).toBe(true);
    expect(entry(buildTabMenu(tabState({ pinned: true }), tabActions()), "pin").label).toBe("고정 해제");
  });
});

describe("buildChipMenu", () => {
  const chipActions = { open: noop, rename: noop, copyId: noop };
  it("offers open, rename and copy for a sub-agent", () => {
    const menu = buildChipMenu({ session: session(), provider: provider(), isMain: false, selected: false }, chipActions);
    expect(ids(menu)).toEqual(["open", "rename", "copy-id"]);
    expect(entry(menu, "open").disabled).toBeFalsy();
  });

  it("marks the shown chip, and the main chip has no rename", () => {
    const menu = buildChipMenu({ session: session(), provider: provider(), isMain: true, selected: true }, chipActions);
    expect(ids(menu)).toEqual(["open", "copy-id"]);
    expect(entry(menu, "open").current).toBe(true);
    expect(entry(menu, "open").disabled).toBe(true);
  });

  it("blocks rename when the provider cannot manage sessions", () => {
    const menu = buildChipMenu({ session: session(), provider: provider({ manage: false }), isMain: false, selected: false }, chipActions);
    expect(entry(menu, "rename").disabled).toBe(true);
  });
});
