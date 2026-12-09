import { describe, expect, it } from "vitest";
import {
  activateTab,
  canSplit,
  closeAllTabs,
  closeOtherTabs,
  closePane,
  closeTab,
  closeTabsToRight,
  EMPTY_LAYOUT,
  focusedTab,
  focusedView,
  focusPane,
  MAX_TABS_PER_PANE,
  moveTabToOtherPane,
  normalizeLayout,
  openTab,
  paneOf,
  pickSplitCandidate,
  pruneLayout,
  rehomeTabs,
  retainViews,
  sanitizeLayout,
  selectView,
  splitPane,
  toggleSplit,
  visibleKeys,
  type PaneLayout,
} from "./pane-layout";

const open = (...keys: string[]) => keys.reduce((l, k) => openTab(l, k), EMPTY_LAYOUT);
const split = (left: string[], right: string[], focused: "left" | "right" = "left"): PaneLayout =>
  normalizeLayout({
    left: { tabs: left, active: left[left.length - 1] },
    right: { tabs: right, active: right[right.length - 1] },
    focused,
    mru: [],
    views: {},
  });

describe("openTab", () => {
  it("opens new keys after the active tab of the focused pane", () => {
    let l = open("a", "b");
    l = activateTab(l, "left", "a");
    l = openTab(l, "c");
    expect(l.left).toEqual({ tabs: ["a", "c", "b"], active: "c" });
    expect(l.right).toBeNull();
  });

  it("focuses the pane that already shows the key instead of duplicating it", () => {
    let l = split(["a", "b"], ["c"], "left");
    l = openTab(l, "c");
    expect(l.focused).toBe("right");
    expect(l.left.tabs).toEqual(["a", "b"]);
    expect(l.right?.tabs).toEqual(["c"]);
    l = openTab(l, "a", { target: "other" });
    expect(l.focused).toBe("left");
    expect(l.left.active).toBe("a");
    expect(l.right?.tabs).toEqual(["c"]);
  });

  it("opens into the other pane and creates the split when needed", () => {
    let l = open("a");
    l = openTab(l, "b", { target: "other" });
    expect(l.left.tabs).toEqual(["a"]);
    expect(l.right).toEqual({ tabs: ["b"], active: "b" });
    expect(l.focused).toBe("right");
    l = openTab(l, "c", { target: "other" });
    expect(l.left.tabs).toEqual(["a", "c"]);
    expect(l.focused).toBe("left");
  });

  it("opens new tabs in the focused right pane", () => {
    const l = openTab(split(["a"], ["b"], "right"), "c");
    expect(l.right?.tabs).toEqual(["b", "c"]);
  });

  it("selects or clears the sub-agent view of the tab", () => {
    let l = openTab(EMPTY_LAYOUT, "root", { child: "kid" });
    expect(focusedView(l)).toBe("kid");
    expect(focusedTab(l)).toBe("root");
    l = openTab(l, "root", { child: null });
    expect(focusedView(l)).toBe("root");
    l = selectView(l, "root", "kid");
    l = openTab(l, "root");
    expect(focusedView(l)).toBe("kid");
  });

  it("bounds the tabs of a pane by dropping the least recently used", () => {
    let l = EMPTY_LAYOUT;
    for (let i = 0; i < MAX_TABS_PER_PANE + 3; i++) l = openTab(l, `s${i}`);
    expect(l.left.tabs).toHaveLength(MAX_TABS_PER_PANE);
    expect(l.left.tabs).not.toContain("s0");
    expect(l.left.active).toBe(`s${MAX_TABS_PER_PANE + 2}`);
  });
});

describe("closeTab", () => {
  it("activates the most recently used neighbour", () => {
    let l = open("a", "b", "c");
    l = activateTab(l, "left", "a");
    l = activateTab(l, "left", "c");
    l = closeTab(l, "c");
    expect(l.left).toEqual({ tabs: ["a", "b"], active: "a" });
  });

  it("falls back to the adjacent tab without history", () => {
    const l = closeTab(normalizeLayout({ ...EMPTY_LAYOUT, left: { tabs: ["a", "b", "c"], active: "b" } }), "b");
    expect(l.left.active).toBe("c");
  });

  it("closing the last tab of the right pane ends the split", () => {
    const l = closeTab(split(["a", "b"], ["c"], "right"), "c");
    expect(l.right).toBeNull();
    expect(l.focused).toBe("left");
    expect(l.left.tabs).toEqual(["a", "b"]);
  });

  it("closing the last tab of the left pane promotes the right pane", () => {
    const l = closeTab(split(["a"], ["b", "c"], "left"), "a");
    expect(l.right).toBeNull();
    expect(l.left).toEqual({ tabs: ["b", "c"], active: "c" });
  });

  it("closing the last tab overall leaves an empty layout", () => {
    const l = closeTab(open("a"), "a");
    expect(l.left.tabs).toEqual([]);
    expect(visibleKeys(l)).toEqual([]);
  });

  it("forgets the sub-agent view of a closed tab", () => {
    const l = closeTab(openTab(open("x"), "root", { child: "kid" }), "root");
    expect(l.views).toEqual({});
  });

  it("closeOtherTabs keeps only the given tab", () => {
    const l = closeOtherTabs(open("a", "b", "c"), "left", "b");
    expect(l.left).toEqual({ tabs: ["b"], active: "b" });
  });
});

describe("split and move", () => {
  it("splitting with several tabs moves the active one to a new right pane", () => {
    const l = splitPane(open("a", "b", "c"), "");
    expect(l.left.tabs).toEqual(["a", "b"]);
    expect(l.right).toEqual({ tabs: ["c"], active: "c" });
    expect(l.focused).toBe("right");
    expect(l.left.active).not.toBe("c");
  });

  it("splitting a single tab uses the candidate, never an empty pane", () => {
    expect(splitPane(open("a"), "")).toEqual(open("a"));
    expect(canSplit(open("a"), "")).toBe(false);
    expect(canSplit(open("a"), "z")).toBe(true);
    const l = splitPane(open("a"), "z");
    expect(l.right).toEqual({ tabs: ["z"], active: "z" });
  });

  it("picks the most recently used session that is not open as the candidate", () => {
    let l = open("a", "b");
    l = closeTab(l, "b");
    expect(pickSplitCandidate(l, ["q", "a"], () => true)).toBe("b");
    expect(pickSplitCandidate(l, ["q", "a"], (k) => k !== "b")).toBe("q");
    expect(pickSplitCandidate(open("a"), ["a"], () => true)).toBe("");
  });

  it("moves a tab to the other pane and closes an emptied pane", () => {
    let l = moveTabToOtherPane(open("a", "b"), "a");
    expect(l.left.tabs).toEqual(["b"]);
    expect(l.right?.tabs).toEqual(["a"]);
    expect(l.focused).toBe("right");
    l = moveTabToOtherPane(l, "b");
    expect(l.right).toBeNull();
    expect(l.left.tabs).toEqual(["a", "b"]);
    expect(l.left.active).toBe("b");
  });

  it("does not move the only tab of an unsplit layout", () => {
    expect(moveTabToOtherPane(open("a"), "a")).toEqual(open("a"));
  });

  it("closePane merges its tabs into the other pane", () => {
    const l = closePane(split(["a"], ["b", "c"], "right"), "right");
    expect(l.right).toBeNull();
    expect(l.left).toEqual({ tabs: ["a", "b", "c"], active: "a" });
  });

  it("toggleSplit ends the split keeping the focused tab visible", () => {
    const l = toggleSplit(split(["a"], ["b"], "right"), "");
    expect(l.right).toBeNull();
    expect(l.left.active).toBe("b");
    expect(l.left.tabs).toEqual(["a", "b"]);
  });

  it("focusPane ignores a missing right pane", () => {
    expect(focusPane(open("a"), "right").focused).toBe("left");
  });
});

describe("normalize, prune and rehome", () => {
  it("removes a key duplicated across panes and collapses an empty right pane", () => {
    const l = normalizeLayout({
      left: { tabs: ["a", "b"], active: "b" },
      right: { tabs: ["b"], active: "b" },
      focused: "right",
      mru: [],
      views: {},
    });
    expect(l.right).toBeNull();
    expect(l.focused).toBe("left");
    expect(paneOf(l, "b")).toBe("left");
  });

  it("prunes gone sessions from tabs, views and history", () => {
    let l = openTab(split(["a", "b"], ["c"], "right"), "c", { child: "gone-kid" });
    l = pruneLayout(l, (k) => k !== "c" && k !== "b" && k !== "gone-kid");
    expect(l.right).toBeNull();
    expect(l.left.tabs).toEqual(["a"]);
    expect(l.views).toEqual({});
    expect(l.mru).not.toContain("c");
  });

  it("folds a tab whose session became a sub-agent into its root's tab", () => {
    let l = open("root", "kid");
    l = rehomeTabs(l, (k) => (k === "kid" ? "root" : k));
    expect(l.left.tabs).toEqual(["root"]);
    expect(focusedView(l)).toBe("kid");

    let m = split(["x"], ["kid"], "right");
    m = rehomeTabs(m, (k) => (k === "kid" ? "root" : k));
    expect(m.right).toEqual({ tabs: ["root"], active: "root" });
    expect(focusedView(m)).toBe("kid");
  });

  it("drops a sub-agent view whose child left the root's tree", () => {
    const l = openTab(open("x"), "root", { child: "kid" });
    expect(retainViews(l, () => true)).toBe(l);
    const m = retainViews(l, (child, root) => !(child === "kid" && root === "root"));
    expect(m.views).toEqual({});
    expect(focusedView(m)).toBe("root");
  });

  it("sanitizes malformed persisted layouts", () => {
    expect(sanitizeLayout(null)).toEqual(EMPTY_LAYOUT);
    expect(sanitizeLayout("x")).toEqual(EMPTY_LAYOUT);
    const l = sanitizeLayout({ left: { tabs: ["a", 3, "a", null], active: 9 }, right: { tabs: "b" }, focused: "up", views: { a: 1, b: "c" } });
    expect(l.left).toEqual({ tabs: ["a"], active: "a" });
    expect(l.right).toBeNull();
    expect(l.focused).toBe("left");
    expect(l.views).toEqual({});
  });
});

describe("the per-pane tab bound", () => {
  const keys = (prefix: string, n: number) => Array.from({ length: n }, (_, i) => `${prefix}${i}`);
  const split = () =>
    normalizeLayout({
      left: { tabs: keys("l", 20), active: "l0" },
      right: { tabs: keys("r", 20), active: "r19" },
      focused: "right",
      mru: ["r19", "l0", "l3"],
      views: {},
    });

  it("holds after a merge and keeps the active and recently used tabs", () => {
    const merged = closePane(split(), "left");
    expect(merged.left.tabs).toHaveLength(MAX_TABS_PER_PANE);
    expect(merged.left.active).toBe("r19");
    expect(merged.left.tabs).toEqual(expect.arrayContaining(["r19", "l0", "l3"]));
  });

  it("survives a reload round trip without losing the active tab (reviewer's case)", () => {
    // 40 tabs, active r19, as a pre-fix layout could have stored it.
    const stored = JSON.parse(
      JSON.stringify({ left: { tabs: [...keys("l", 20), ...keys("r", 20)], active: "r19" }, right: null, focused: "left", mru: ["r19"], views: {} }),
    );
    const loaded = sanitizeLayout(stored);
    expect(loaded.left.tabs).toHaveLength(MAX_TABS_PER_PANE);
    expect(loaded.left.active).toBe("r19");
  });

  it("a tab menu acts on a tab that is not active: activating it first keeps it through the merge", () => {
    // Mobile folds both panes into one before "다른 탭 닫기" / "오른쪽 탭 닫기".
    const target = "r3";
    // Every other tab was used more recently than the target.
    const withMru = (l: PaneLayout): PaneLayout => ({ ...l, mru: [...l.left.tabs, ...(l.right?.tabs ?? [])].filter((k) => k !== target) });
    const bare = closePane(withMru(split()), "left");
    expect(bare.left.tabs).not.toContain(target); // an inactive, long unused tab is the bound's victim
    const activated = closePane(activateTab(withMru(split()), "right", target), "left");
    expect(activated.left.tabs).toContain(target);
    expect(closeOtherTabs(activated, "left", target).left.tabs).toEqual([target]);
  });

  it("holds after moving tabs into a full pane", () => {
    let l = normalizeLayout({
      left: { tabs: keys("l", 24), active: "l5" },
      right: { tabs: keys("r", 3), active: "r0" },
      focused: "right",
      mru: [],
      views: {},
    });
    l = moveTabToOtherPane(l, "r0");
    expect(l.left.tabs).toHaveLength(MAX_TABS_PER_PANE);
    expect(l.left.active).toBe("r0");
    expect(l.left.tabs).toContain("r0");
  });
});

describe("closeTabsToRight", () => {
  it("closes only the tabs after the key in its pane", () => {
    const l = closeTabsToRight(split(["a", "b", "c"], ["x", "y"]), "b");
    expect(l.left.tabs).toEqual(["a", "b"]);
    expect(l.right?.tabs).toEqual(["x", "y"]);
  });

  it("moves the active tab to the key when the active tab was closed", () => {
    let l = activateTab(open("a", "b", "c"), "left", "c");
    l = closeTabsToRight(l, "a");
    expect(l.left).toEqual({ tabs: ["a"], active: "a" });
  });

  it("keeps an active tab that stays and drops views of closed tabs", () => {
    let l = open("a", "b", "c");
    l = selectView(l, "c", "kid");
    l = activateTab(l, "left", "a");
    l = closeTabsToRight(l, "b");
    expect(l.left).toEqual({ tabs: ["a", "b"], active: "a" });
    expect(l.views).toEqual({});
  });

  it("does nothing for the last tab or an unknown key", () => {
    const l = open("a", "b");
    expect(closeTabsToRight(l, "b")).toBe(l);
    expect(closeTabsToRight(l, "zzz")).toBe(l);
  });

  it("keeps the key in at most one pane and the active tab among the tabs", () => {
    const l = closeTabsToRight(split(["a", "b"], ["c", "d", "e"], "left"), "c");
    expect(l.right).toEqual({ tabs: ["c"], active: "c" });
    expect(l.focused).toBe("right");
    const all = [...l.left.tabs, ...(l.right?.tabs ?? [])];
    expect(new Set(all).size).toBe(all.length);
  });
});

describe("closeAllTabs", () => {
  it("empties a single layout", () => {
    expect(closeAllTabs(open("a", "b"), "left")).toEqual(EMPTY_LAYOUT);
    expect(closeAllTabs(open("a", "b"))).toEqual(EMPTY_LAYOUT);
  });

  it("closing the right pane ends the split and keeps the left tabs", () => {
    const l = closeAllTabs(split(["a", "b"], ["c"], "right"), "right");
    expect(l.right).toBeNull();
    expect(l.left.tabs).toEqual(["a", "b"]);
    expect(l.focused).toBe("left");
  });

  it("closing the left pane lets the right pane take its place", () => {
    let l = selectView(split(["a", "b"], ["c", "d"], "left"), "d", "kid");
    l = selectView(l, "a", "old");
    l = closeAllTabs(l, "left");
    expect(l.right).toBeNull();
    expect(l.left).toEqual({ tabs: ["c", "d"], active: "d" });
    expect(l.views).toEqual({ d: "kid" });
    expect(l.mru.some((k) => k === "a" || k === "b")).toBe(false);
  });

  it("closes both panes when no pane is given", () => {
    expect(closeAllTabs(split(["a"], ["b"]))).toEqual(EMPTY_LAYOUT);
  });
});
