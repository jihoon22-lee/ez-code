import { describe, expect, it } from "vitest";
import { followBottomOnResize, READER_ACTION_MS } from "./follow-bottom";

class StubObserver {
  static last: StubObserver | undefined;
  observed: unknown[] = [];
  disconnected = false;
  constructor(readonly callback: () => void) {
    StubObserver.last = this;
  }
  observe(target: unknown) {
    this.observed.push(target);
  }
  disconnect() {
    this.disconnected = true;
  }
  fire() {
    this.callback();
  }
}

type Listener = (e: Event) => void;

/** A transcript row: a box whose height the test changes. */
function row(height: number) {
  const el = { height, getBoundingClientRect: () => ({ height: el.height }) };
  return el;
}

/** The content wrapper; `target` is what the reader clicked, inside `rowEl` (or no row). */
function content() {
  const listeners: Record<string, Listener[]> = {};
  return {
    listeners,
    addEventListener(type: string, fn: Listener) {
      (listeners[type] ??= []).push(fn);
    },
    removeEventListener(type: string, fn: Listener) {
      listeners[type] = (listeners[type] ?? []).filter((l) => l !== fn);
    },
    dispatch(type: string, rowEl: ReturnType<typeof row> | null, key?: string) {
      const target = { closest: (selector: string) => (selector === "[data-row]" ? rowEl : null) };
      for (const fn of listeners[type] ?? []) fn({ type, target, key } as unknown as Event);
    },
  };
}

// scrollHeight 1000, clientHeight 400: the bottom is scrollTop 600.
function scroller(scrollTop: number, clientHeight = 400, scrollHeight = 1000) {
  return { scrollTop, scrollHeight, clientHeight } as unknown as Element & { scrollTop: number; scrollHeight: number; clientHeight: number };
}

function setup(el: ReturnType<typeof scroller>, pinned: boolean) {
  const moves: number[] = [];
  const state = { pinned, released: 0, rejoined: 0, time: 0 };
  const wrapper = content();
  const stop = followBottomOnResize(
    el,
    wrapper as unknown as Element,
    { row: "[data-row]", pinned: () => state.pinned, moved: (top) => moves.push(top), released: () => { state.released++; state.pinned = false; }, rejoined: () => { state.rejoined++; state.pinned = true; } },
    StubObserver,
    () => state.time,
  );
  const observer = StubObserver.last!;
  return { moves, wrapper, stop, observer, state };
}

const set = (el: object, values: Record<string, number>) => Object.assign(el, values);

describe("followBottomOnResize", () => {
  it("observes the scroller and its content and disconnects on stop", () => {
    const el = scroller(600);
    const { observer, wrapper, stop } = setup(el, true);
    expect(observer.observed).toEqual([el, wrapper]);
    expect(wrapper.listeners.click).toHaveLength(1);
    stop();
    expect(observer.disconnected).toBe(true);
    expect(wrapper.listeners.click).toHaveLength(0);
    expect(wrapper.listeners.keydown).toHaveLength(0);
  });

  it("moves a pinned scroller back to the bottom when it shrinks", () => {
    const el = scroller(600);
    const { observer, moves } = setup(el, true);
    // A 34 px bar above the composer takes room from the scroller.
    set(el, { clientHeight: 366 });
    observer.fire();
    expect(el.scrollTop).toBe(1000);
    expect(moves).toEqual([1000]);
  });

  it("leaves a reader who scrolled up where they are", () => {
    const el = scroller(200);
    const { observer, moves } = setup(el, false);
    set(el, { clientHeight: 366 });
    observer.fire();
    expect(el.scrollTop).toBe(200);
    expect(moves).toEqual([]);
  });

  it("does nothing when a pinned scroller is already at the bottom", () => {
    const el = scroller(600);
    const { observer, moves } = setup(el, true);
    observer.fire();
    expect(el.scrollTop).toBe(600);
    expect(moves).toEqual([]);
  });

  it("follows content that grows without a reader action (streaming, late layout)", () => {
    const el = scroller(600);
    const { observer, moves, state } = setup(el, true);
    set(el, { scrollHeight: 1300 });
    observer.fire();
    expect(el.scrollTop).toBe(1300);
    expect(moves).toEqual([1300]);
    expect(state.released).toBe(0);
  });

  it("keeps the view and releases the reader when the row they clicked grows past the bottom", () => {
    const el = scroller(600);
    const { observer, wrapper, moves, state } = setup(el, true);
    const card = row(120);
    wrapper.dispatch("click", card);
    card.height = 420;
    set(el, { scrollHeight: 1300 });
    observer.fire();
    expect(el.scrollTop).toBe(600);
    expect(moves).toEqual([]);
    expect(state.released).toBe(1);
    // Later growth (streaming) no longer pulls the reader down.
    set(el, { scrollHeight: 1400 });
    observer.fire();
    expect(el.scrollTop).toBe(600);
  });

  it("treats Enter and Space on a focused header like a click, other keys not", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    const card = row(120);
    wrapper.dispatch("keydown", card, "Tab");
    card.height = 420;
    set(el, { scrollHeight: 1300 });
    observer.fire();
    expect(state.released).toBe(0);
    expect(el.scrollTop).toBe(1300);

    const other = row(80);
    wrapper.dispatch("keydown", other, " ");
    other.height = 380;
    set(el, { scrollHeight: 2000 });
    observer.fire();
    expect(state.released).toBe(1);
    expect(el.scrollTop).toBe(1300);
  });

  it("a click that changes no layout does not unpin: growth elsewhere keeps following", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    // e.g. the turn menu or copy button of an earlier turn.
    wrapper.dispatch("click", row(120));
    set(el, { scrollHeight: 1100 });
    observer.fire();
    expect(state.released).toBe(0);
    expect(el.scrollTop).toBe(1100);
  });

  it("a reader action expires", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    const card = row(120);
    wrapper.dispatch("click", card);
    state.time = READER_ACTION_MS + 1;
    card.height = 420;
    set(el, { scrollHeight: 1300 });
    observer.fire();
    expect(state.released).toBe(0);
    expect(el.scrollTop).toBe(1300);
  });

  it("the scroller changing size still re-pins, even right after a reader action", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    const card = row(120);
    wrapper.dispatch("click", card);
    card.height = 160;
    set(el, { clientHeight: 366, scrollHeight: 1040 });
    observer.fire();
    expect(state.released).toBe(0);
    expect(el.scrollTop).toBe(1040);
  });

  it("collapsing what the reader expanded brings the last line back and pins them again", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    const card = row(120);
    wrapper.dispatch("click", card);
    card.height = 420;
    set(el, { scrollHeight: 1300 });
    observer.fire();
    expect(state.pinned).toBe(false);
    wrapper.dispatch("keydown", card, "Enter");
    card.height = 120;
    set(el, { scrollHeight: 1000 });
    observer.fire();
    expect(el.scrollTop).toBe(600);
    expect(state.rejoined).toBe(1);
    expect(state.pinned).toBe(true);
  });

  it("a reader who scrolled up is not pinned again while the bottom stays out of view", () => {
    const el = scroller(200);
    const { observer, state } = setup(el, false);
    set(el, { clientHeight: 366 });
    observer.fire();
    expect(state.rejoined).toBe(0);
  });

  it("collapsing back at the bottom keeps the reader pinned", () => {
    const el = scroller(600);
    const { observer, wrapper, state } = setup(el, true);
    const card = row(420);
    wrapper.dispatch("click", card);
    card.height = 120;
    // The browser clamps scrollTop: the last line is still at the bottom.
    set(el, { scrollHeight: 700, scrollTop: 300 });
    observer.fire();
    expect(state.released).toBe(0);
    expect(state.pinned).toBe(true);
  });
});
