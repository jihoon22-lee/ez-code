// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture } from "../../tests/component-fixture";
import { ActionMenu, ContextMenuArea } from "./action-menu";

const { get, render } = componentFixture(() => ({}));
beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

const entries = () => Array.from(document.querySelectorAll("[role=menuitem]"), (n) => n.textContent);
/** A finger that stays on an element as long as it takes for the menu of what is under it. */
async function hold(target: Element) {
  await act(async () => {
    target.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, cancelable: true, button: 0, pointerType: "touch" }));
    vi.advanceTimersByTime(1000);
  });
}

it("opens the menu of a button inside a text that keeps the browser's own menu", async () => {
  await render(
    <ContextMenuArea items={[{ label: "줄 메뉴", onSelect: () => {} }]}>
      <div>
        <p id="row">줄</p>
        <div data-native-menu="">
          <p id="text">글</p>
          <ActionMenu trigger={<button type="button">…</button>} items={[{ label: "단추 메뉴", onSelect: () => {} }]} />
        </div>
      </div>
    </ContextMenuArea>,
  );
  await hold(get("#text"));
  expect(entries()).toEqual([]);
  await hold(get("button"));
  expect(entries()).toEqual(["단추 메뉴"]);
  await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
  await hold(get("#row"));
  expect(entries()).toEqual(["줄 메뉴"]);
});

it("is called by its heading, which the line below it describes", async () => {
  const described = (el: Element) => document.getElementById(el.getAttribute("aria-describedby") ?? "")?.textContent;
  await render(<ActionMenu header="일정 점검" detail={<b>팀 노트</b>} trigger={<button type="button">…</button>} items={[{ label: "복사", onSelect: () => {} }]} />);
  await hold(get("button"));
  expect([get("[role=menu]").getAttribute("aria-label"), described(get("[role=menu]"))]).toEqual(["일정 점검", "팀 노트"]);
  // Radix names it by its trigger, and that would count for more.
  expect(get("[role=menu]").hasAttribute("aria-labelledby")).toBe(false);
  await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
  await render(<ActionMenu header="일정 점검" trigger={<button type="button">…</button>} items={[{ label: "복사", onSelect: () => {} }]} />);
  await hold(get("button"));
  expect(get("[role=menu]").hasAttribute("aria-describedby")).toBe(false);
});

/** Everything a menu shows, its headings too. */
const menu = () => get("[role=menu]");
const touch = () => vi.spyOn(window, "matchMedia").mockImplementation((query) => ({ matches: query === "(pointer: coarse)" }) as MediaQueryList);
const item = (label: string) => Array.from(document.querySelectorAll<HTMLElement>("[role=menuitem]")).find((n) => n.textContent?.startsWith(label))!;

it("unfolds a submenu below its name on a touch screen, and says why another does not", async () => {
  touch();
  const chosen = vi.fn();
  await render(
    <ActionMenu
      header="일정 점검"
      detail="팀 노트 / main · Local"
      trigger={<button type="button">…</button>}
      items={[
        { label: "협업", items: [{ label: "리뷰", onSelect: chosen }, { label: "비교", onSelect: () => {} }] },
        { label: "작업", disabled: true, reason: "보관된 세션은 먼저 복원하세요", items: [{ label: "새 작업", onSelect: () => {} }] },
        { label: "복사", onSelect: () => {} },
      ]}
    />,
  );
  await hold(get("button"));
  expect(entries()).toEqual(["협업", "작업보관된 세션은 먼저 복원하세요", "복사"]);
  // The line of facts is read, and is not the menu's name.
  expect(menu().textContent).toContain("팀 노트 / main · Local");
  expect(menu().getAttribute("aria-label")).toBe("일정 점검");

  await act(async () => { item("협업").click(); });
  expect(item("협업").getAttribute("aria-expanded")).toBe("true");
  expect(entries()).toEqual(["협업", "리뷰", "비교", "작업보관된 세션은 먼저 복원하세요", "복사"]);
  expect(get("[role=group]").getAttribute("aria-label")).toBe("협업");
  await act(async () => { item("작업").click(); });
  expect(entries()).toHaveLength(5);
  await act(async () => { item("협업").click(); });
  expect(entries()).toHaveLength(3);
  await act(async () => { item("협업").click(); });
  await act(async () => { item("리뷰").click(); });
  expect(chosen).toHaveBeenCalledTimes(1);
  expect(document.querySelector("[role=menu]")).toBeNull();
});

it("keeps the room of every line while it is open, whatever becomes of what the line said", async () => {
  const show = (running: boolean, label = "보관") => render(
    <ActionMenu
      trigger={<button type="button">…</button>}
      items={() => [
        { id: "archive", label, disabled: running, reason: "실행 중에는 보관할 수 없습니다", onSelect: () => {} },
        { id: "attach", label: "첨부", detail: running ? undefined : "이미지와 텍스트", disabled: running, reason: "실행 중입니다", onSelect: () => {} },
        { id: "tasks", label: "작업", disabled: running, reason: "실행 중에는 맡길 수 없습니다", items: [{ label: "새 작업", onSelect: () => {} }] },
        { id: "copy", label: "복사", disabled: !running, reason: "복사할 답변이 없습니다", onSelect: () => {} },
      ]}
    />,
  );
  const row = (id: string) => get(`[data-menu-id="${id}"]`);
  const held = (id: string) => Array.from(row(id).querySelectorAll("[data-held]"), (n) => n.getAttribute("data-held"));
  await show(true);
  await hold(get("button"));
  expect(entries()).toEqual(["보관실행 중에는 보관할 수 없습니다", "첨부실행 중입니다", "작업실행 중에는 맡길 수 없습니다", "복사"]);
  await show(false);
  // Nobody reads or finds what no longer holds, and the rows have the lines they had.
  expect(entries()).toEqual(["보관", "첨부이미지와 텍스트", "작업", "복사"]);
  expect(row("archive").hasAttribute("data-disabled")).toBe(false);
  expect(held("archive")).toEqual(["실행 중에는 보관할 수 없습니다"]);
  // Another text there may be shorter than the one before.
  expect(held("attach")).toEqual(["실행 중입니다"]);
  expect(held("tasks")).toEqual(["실행 중에는 맡길 수 없습니다"]);
  // What comes while it is open is told without a line of its own.
  expect(held("copy")).toEqual([]);
  expect(row("copy").getAttribute("title")).toBe("복사할 답변이 없습니다");
  await act(async () => { document.activeElement!.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })); });
  await hold(get("button"));
  expect(entries()).toEqual(["보관", "첨부이미지와 텍스트", "작업", "복사복사할 답변이 없습니다"]);
  expect(document.querySelector("[data-held]")).toBeNull();
});
