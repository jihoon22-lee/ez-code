// @vitest-environment happy-dom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useKeptScroll } from "./use-kept-scroll";

const history = vi.hoisted(() => ({ back: false }));
vi.mock("../store/navigation", () => ({ cameBack: () => history.back }));

function Screen({ name }: { name: string }) {
  return <div data-box ref={useKeptScroll(name)} />;
}

let root: Root;
let host: HTMLElement;
/** How far the box can be scrolled: what is in it may still be on its way. */
let end = 10_000;
let frames: (() => void)[] = [];
const box = () => host.querySelector<HTMLElement>("[data-box]")!;
const own = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollTop");

/** Shows a screen, opened anew or gone back to. */
async function show(name: string, how: "opened" | "back" = "opened") {
  history.back = how === "back";
  await act(async () => root.render(<Screen name={name} />));
}
/** Another kind of screen, without such a box. */
const leave = () => act(async () => root.render(<p />));
function scrollTo(top: number) {
  box().scrollTop = top;
  box().dispatchEvent(new Event("scroll"));
}
function frame() {
  const due = frames;
  frames = [];
  due.forEach((run) => run());
}

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("requestAnimationFrame", (run: () => void) => frames.push(run));
  vi.stubGlobal("cancelAnimationFrame", () => (frames = []));
  const tops = new WeakMap<object, number>();
  Object.defineProperty(HTMLElement.prototype, "scrollTop", {
    configurable: true,
    get(this: object) {
      return Math.min(tops.get(this) ?? 0, end);
    },
    set(this: object, top: number) {
      tops.set(this, Math.min(top, end));
    },
  });
  end = 10_000;
  frames = [];
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  if (own) Object.defineProperty(HTMLElement.prototype, "scrollTop", own);
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("shows the part of a screen that was seen last when the user goes back to it", async () => {
  await show("a-list");
  scrollTo(300);
  await leave();
  await show("a-list", "back");
  expect(box().scrollTop).toBe(300);
  expect(frames).toEqual([]);
});

it("starts at the top when it is opened anew, and has been there from then on", async () => {
  await show("b-list");
  scrollTo(300);
  await leave();
  await show("b-list");
  expect(box().scrollTop).toBe(0);
  await leave();
  await show("b-list", "back");
  expect(box().scrollTop).toBe(0);
});

it("keeps screens that share a box apart", async () => {
  await show("c-overview");
  scrollTo(300);
  await show("c-running");
  expect(box().scrollTop).toBe(0);
  scrollTo(40);
  await show("c-overview", "back");
  expect(box().scrollTop).toBe(300);
  await show("c-running", "back");
  expect(box().scrollTop).toBe(40);
});

it("waits for what is still being read to be as long as it was", async () => {
  await show("d-list");
  scrollTo(300);
  await leave();
  end = 100;
  await show("d-list", "back");
  box().dispatchEvent(new Event("scroll"));
  frame();
  expect(box().scrollTop).toBe(100);
  // Left before it was there: the place is still known.
  await leave();
  await show("d-list", "back");
  end = 5_000;
  frame();
  expect(box().scrollTop).toBe(300);
  expect(frames).toEqual([]);
  scrollTo(200);
  await leave();
  await show("d-list", "back");
  expect(box().scrollTop).toBe(200);
});

it.each(["wheel", "touchstart", "pointerdown", "keydown"])("leaves the place to the user, who was quicker (%s)", async (kind) => {
  const name = `e-${kind}`;
  await show(name);
  scrollTo(300);
  await leave();
  end = 100;
  await show(name, "back");
  box().dispatchEvent(new Event(kind));
  end = 5_000;
  frame();
  expect(box().scrollTop).toBe(100);
  scrollTo(120);
  await leave();
  await show(name, "back");
  expect(box().scrollTop).toBe(120);
});

it("does not wait for long", async () => {
  vi.useFakeTimers({ toFake: ["performance"] });
  await show("f-list");
  scrollTo(300);
  await leave();
  end = 100;
  await show("f-list", "back");
  vi.advanceTimersByTime(2_900);
  frame();
  expect(frames).toHaveLength(1);
  vi.advanceTimersByTime(200);
  frame();
  expect(frames).toEqual([]);
});
