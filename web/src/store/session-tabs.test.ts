import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { sessionState } from "../../tests/session-state";
import { EMPTY_LAYOUT, openTab, type PaneLayout } from "../lib/pane-layout";
import type { Session } from "../lib/types";
import { useAppStore } from "./app-store";
import { handingOver, paneTabs, tabState, takesOver } from "./session-tabs";
import { useUI } from "./ui-store";

const session = (key: string): Session => ({
  key, native: key, title: key, project: "p", workspace: "w", provider: "x", agent: "build", updated: 1, status: "idle", attention: { known: true, permissions: 0, questions: 0 },
});
/** Two tabs in the left pane and one in the right, which was opened last. */
const split = (): PaneLayout => openTab(openTab(openTab(EMPTY_LAYOUT, "a"), "b"), "c", { target: "other" });
const layout = () => useUI.getState().layout;
const before = useUI.getState();
beforeEach(() => {
  useUI.setState({ layout: split(), mainView: "session" });
  useAppStore.setState(sessionState(["a", "b", "c"].map(session)));
});
afterEach(() => {
  useUI.setState(before, true);
  vi.restoreAllMocks();
});

it("lists the tabs of one pane, and on a phone those of both", () => {
  expect(paneTabs(layout(), "left", true).map((t) => t.key)).toEqual(["a", "b"]);
  expect(paneTabs(layout(), "right", true)).toEqual([{ key: "c", pane: "right" }]);
  expect(paneTabs(layout(), "right", false)).toEqual([{ key: "a", pane: "left" }, { key: "b", pane: "left" }, { key: "c", pane: "right" }]);
});

it("tells where a tab stands, and nothing of a session that has none", () => {
  expect(tabState("b", true)!.place).toEqual({ key: "b", tabKeys: ["a", "b"], split: true, splitAvailable: true, canSplitCandidate: false });
  expect(tabState("b", false)!.place).toMatchObject({ tabKeys: ["a", "b", "c"], split: false, splitAvailable: false });
  expect(tabState("d", true)).toBeUndefined();
  // A tab whose session is not there is not one that can be closed from here.
  useAppStore.setState(sessionState([session("b")]));
  expect(tabState("b", true)!.place.tabKeys).toEqual(["b"]);
});

it("closes the others in one pane on a wide screen, and in both on a phone", () => {
  tabState("b", true)!.actions.closeOthers();
  expect(layout()).toMatchObject({ left: { tabs: ["b"] }, right: { tabs: ["c"] } });
  useUI.setState({ layout: split() });
  tabState("a", false)!.actions.closeOthers();
  expect(layout()).toMatchObject({ left: { tabs: ["a"], active: "a" }, right: null });
  useUI.setState({ layout: split() });
  tabState("c", true)!.actions.closeAll();
  expect(layout()).toMatchObject({ left: { tabs: ["a", "b"] }, right: null });
  useUI.setState({ layout: split() });
  tabState("c", false)!.actions.closeAll();
  expect(layout()).toMatchObject({ left: { tabs: [] }, right: null });
});

it("gives the focus to the same button of the tab that comes to the front, once and not late", () => {
  const now = vi.spyOn(performance, "now").mockReturnValue(1000);
  const run = vi.fn();
  handingOver("menu", run)();
  expect(run).toHaveBeenCalledOnce();
  expect(takesOver("tabs", "c")).toBe(false);
  expect(takesOver("menu", "a")).toBe(false);
  expect(takesOver("menu", "c")).toBe(true);
  expect(takesOver("menu", "c")).toBe(false);
  handingOver("menu", run)();
  now.mockReturnValue(1501);
  expect(takesOver("menu", "c")).toBe(false);
});
