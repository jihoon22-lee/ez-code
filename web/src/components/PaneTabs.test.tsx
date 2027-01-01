// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, key, session } from "../../tests/component-fixture";
import { sessionState } from "../../tests/session-state";
import { PANE_TERMS } from "../lib/pane-terms";
import { buildSessionForest } from "../lib/session-forest";
import { useAppStore } from "../store/app-store";
import { useProgressStore } from "../store/progress";
import { PaneTabStrip, SubAgentStrip, type TabEntry } from "./PaneTabs";

const other = { ...session, key: "fixture~two", native: "two", project: "p2", title: "다음 작업" };
const child = { ...session, key: "fixture~child", native: "child", title: "자료 정리", parentNative: session.native };
const grand = { ...session, key: "fixture~grand", native: "grand", title: "문서", parentNative: child.native };
const newer = { ...child, key: "fixture~newer", native: "newer", title: "구현", updated: 200 };
const rows = sessionState([session, other, child, grand, newer]);
const entries: TabEntry[] = [session, other].map((s) => ({ key: s.key, pane: "left", session: s }));
const forest = buildSessionForest(rows.listed);
const names = new Map([["p", "팀 노트"], ["p2", "다른 프로젝트"]]);
const onActivate = vi.fn();
const onClose = vi.fn();
const onRename = vi.fn();
const onSplit = vi.fn();
const onSelect = vi.fn();
const menu = () => [{ label: "선택", onSelect: () => {} }];
const { render, button, get, click } = componentFixture();
const tabs = () => Array.from(document.querySelectorAll<HTMLButtonElement>('[role="tab"]'));
const show = (activeKey = session.key, split = false) =>
  render(<PaneTabStrip entries={entries} activeKey={activeKey} pane="left" focused={!split} split={split}
    forest={forest} projectNames={names} canSplit tabMenu={menu}
    onActivate={onActivate} onClose={onClose} onRename={onRename} onSplit={onSplit} />);
const menuOpen = (el: HTMLElement) => act(async () => {
  el.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 }));
});
beforeEach(() => {
  vi.clearAllMocks();
  useAppStore.setState(rows);
  vi.spyOn(HTMLElement.prototype, "scrollIntoView").mockImplementation(() => {});
});

it("roves within one strip and supports activation, rename, and pointer or keyboard close", async () => {
  await show();
  const [one, two] = tabs();
  expect(one.title).toContain("서브에이전트 3");
  expect(two.textContent).toContain("다른 프로젝트");
  expect(one.tabIndex).toBe(0);
  expect(two.tabIndex).toBe(-1);
  expect((await key(one, "ArrowLeft")).defaultPrevented).toBe(true);
  expect(document.activeElement).toBe(two);
  expect(onActivate).toHaveBeenLastCalledWith(entries[1]);
  await key(two, "ArrowRight");
  expect(document.activeElement).toBe(one);
  await key(one, "End");
  await key(two, "Home");
  expect(onActivate).toHaveBeenLastCalledWith(entries[0]);
  expect((await key(one, "x")).defaultPrevented).toBe(false);
  await act(async () => {
    two.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    two.dispatchEvent(new MouseEvent("auxclick", { bubbles: true, button: 1 }));
  });
  expect(onRename).toHaveBeenCalledWith(entries[1]);
  expect(onClose).toHaveBeenCalledWith(other.key);
  // The owner updates activeKey in response to onClose before the next frame.
  vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
  await key(one, "Delete");
  await show(other.key);
  vi.advanceTimersToNextFrame();
  expect(document.activeElement).toBe(two);
  expect(onClose).toHaveBeenCalledWith(session.key);
  await click(PANE_TERMS.splitBeside);
  expect(onSplit).toHaveBeenCalledOnce();
});

it("keeps the touch action and overflow buttons outside the tablist and chooses a hidden tab", async () => {
  vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(700);
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(240);
  await show();
  expect(document.querySelector("[role=tablist] button[aria-haspopup]")).toBeNull();
  expect(button("다음 작업 탭 작업")).toBeTruthy();
  const scroller = get(".ez-tab-scroller");
  await act(async () => {
    scroller.scrollLeft = 450;
    scroller.dispatchEvent(new Event("scroll"));
  });
  await menuOpen(get("[aria-label^='열린 탭 목록']"));
  const item = Array.from(document.querySelectorAll<HTMLElement>('[role="menuitem"]')).find((n) => n.textContent?.includes(other.title));
  await click(item!);
  expect(onActivate).toHaveBeenCalledWith(entries[1]);
  await show(other.key, true);
  expect(get("[role=tablist]").getAttribute("aria-label")).toContain("왼쪽");
  expect(document.querySelector('[aria-label="' + PANE_TERMS.splitBeside + '"]')).toBeNull();
});

it.each([
  ["beside the split button", false, 40],
  ["in a box of its own", true, 52],
])("takes the list of open tabs away once they fit without it: %s", async (_where, split, takes) => {
  const resized: (() => void)[] = [];
  vi.stubGlobal("ResizeObserver", class {
    constructor(told: () => void) { resized.push(told); }
    observe() {}
    disconnect() {}
  });
  const list = () => document.querySelector("[aria-label^='열린 탭 목록']");
  // The tabs take 430px. The list takes 40 of what the strip has, 52 with a box of its own.
  let room = 400;
  const left = () => room - (list() ? takes : 0);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    return new DOMRect(0, 0, this === list() ? 40 : 52, 20);
  });
  vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(left);
  vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockImplementation(() => Math.max(430, left()));
  const wide = async (px: number) => {
    room = px;
    // Each answer changes the width once more.
    for (let i = 0; i < 4; i++) await act(async () => resized.forEach((told) => told()));
    return Boolean(list());
  };
  await show(session.key, split);
  expect(list()).not.toBeNull();
  expect([await wide(429), await wide(430), await wide(429), await wide(428)]).toEqual([true, false, false, true]);
});

it("orders working children before idle siblings and restores focus to a remounted descendant", async () => {
  const intent: { current: string | null } = { current: null };
  useProgressStore.setState({ places: { [child.key]: { group: "working", at: 10 } } });
  const strip = (selected: string) => render(<SubAgentStrip key={selected} root={session.key} forest={forest} selected={selected}
    onSelect={onSelect} focusIntent={intent} chipMenu={menu} place="팀 노트" />);
  await strip("");
  expect(tabs().map((b) => b.textContent)).toEqual(["메인", "자료 정리", "문서", "구현"]);
  await key(tabs()[0], "ArrowRight");
  expect(onSelect).toHaveBeenCalledWith(child.key);
  expect(intent.current).toBe(child.key);
  await strip(child.key);
  expect(document.activeElement).toBe(tabs()[1]);
  expect(intent.current).toBeNull();
  await key(tabs()[2], "Enter");
  expect(intent.current).toBe(grand.key);
  await strip(grand.key);
  await menuOpen(get("[aria-label^='서브에이전트 목록']"));
  const items = Array.from(document.querySelectorAll<HTMLElement>('[role=menuitem]'));
  expect(items.some((n) => n.textContent?.includes("↳ 문서"))).toBe(true);
  await click(items[0]);
  expect(onSelect).toHaveBeenLastCalledWith(null);
  await render(<SubAgentStrip root={other.key} forest={forest} selected="" onSelect={onSelect} chipMenu={menu} />);
  expect(tabs()).toHaveLength(0);
});
