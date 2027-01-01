// @vitest-environment happy-dom
import { act, useRef } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture } from "../../tests/component-fixture";
import { useHeld } from "./use-held";

const { render, get } = componentFixture();
beforeEach(() => void vi.useFakeTimers());

function List({ value, menu }: { value: string; menu?: boolean }) {
  const area = useRef<HTMLDivElement>(null);
  return (
    <div ref={area} data-area>
      <span data-shown>{useHeld(area, value)}</span>
      {menu && <button data-state="open" />}
    </div>
  );
}
const shown = () => get("[data-shown]").textContent;
const pass = (ms: number) => act(async () => { vi.advanceTimersByTime(ms); });
const pointer = (type: string, at = 0, pointerType = "mouse", target: EventTarget = get("[data-shown]")) =>
  act(async () => { target.dispatchEvent(new PointerEvent(type, { bubbles: type !== "pointerleave", pointerType, clientX: at, clientY: at })); });
const send = (event: Event) => act(async () => { get("[data-area]").dispatchEvent(event); });

it("shows every change while no hand is there", async () => {
  await render(<List value="a" />);
  await render(<List value="b" />);
  expect(shown()).toBe("b");
});

it("keeps what the hand found until nothing moved for two seconds", async () => {
  await render(<List value="a" />);
  await pointer("pointermove", 1);
  await render(<List value="b" />);
  expect(shown()).toBe("a");
  await pass(1500);
  await pointer("pointermove", 2);
  await render(<List value="c" />);
  await pass(1500);
  expect(shown()).toBe("a");
  // A row that moved under the resting mouse is no sign of a hand.
  await pointer("pointermove", 2);
  await pass(500);
  expect(shown()).toBe("c");
  await render(<List value="d" />);
  expect(shown()).toBe("d");
});

it("lets go when the mouse leaves, and not when a finger is lifted", async () => {
  await render(<List value="a" />);
  await pointer("pointermove", 1);
  await render(<List value="b" />);
  await pointer("pointerleave", 0, "mouse", get("[data-area]"));
  expect(shown()).toBe("b");

  await pointer("pointerdown", 3, "touch");
  await render(<List value="c" />);
  await pointer("pointerup", 3, "touch", window);
  await pointer("pointerleave", 3, "touch", get("[data-area]"));
  // The click of the tap is still to come.
  expect(shown()).toBe("b");
  await pass(2000);
  expect(shown()).toBe("c");
});

it("holds on as long as a button is down, and for a while after", async () => {
  await render(<List value="a" />);
  await pointer("pointerdown", 1);
  await render(<List value="b" />);
  await pass(10_000);
  expect(shown()).toBe("a");
  // Released somewhere else on the page.
  await pointer("pointerup", 500, "mouse", window);
  await pass(1900);
  expect(shown()).toBe("a");
  await pass(100);
  expect(shown()).toBe("b");
});

it("holds on while a menu is open that was opened there", async () => {
  await render(<List value="a" />);
  await pointer("pointerdown", 1);
  await pointer("pointerup", 1);
  await render(<List value="b" menu />);
  await pass(10_000);
  await pointer("pointerleave", 0, "mouse", get("[data-area]"));
  expect(shown()).toBe("a");
  await render(<List value="b" />);
  await pass(250);
  expect(shown()).toBe("b");
});

it("takes what is there now when the list is scrolled, and holds that", async () => {
  await render(<List value="a" />);
  // Scrolled by the page itself: nothing to hold.
  await send(new Event("scroll"));
  await render(<List value="b" />);
  expect(shown()).toBe("b");
  await send(new Event("wheel"));
  await render(<List value="c" />);
  expect(shown()).toBe("b");
  await send(new Event("scroll"));
  expect(shown()).toBe("c");
  await render(<List value="d" />);
  expect(shown()).toBe("c");
  await pass(2000);
  expect(shown()).toBe("d");
});

it("leaves no timer and no listener behind", async () => {
  await render(<List value="a" />);
  await pointer("pointermove", 1);
  await render(null);
  expect(vi.getTimerCount()).toBe(0);
  await pointer("pointerup", 1, "mouse", window);
  expect(vi.getTimerCount()).toBe(0);
});
