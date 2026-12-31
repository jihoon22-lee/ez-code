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
