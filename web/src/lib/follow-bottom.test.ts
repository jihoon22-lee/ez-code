import { describe, expect, it } from "vitest";
import {
  followAfterScroll,
  followBottomOnResize,
  READER_ACTION_MS,
  READER_SCROLL_MS,
  readerIsScrolling,
  readerScrollInput,
  createTranscriptFollow,
  transcriptRange,
} from "./follow-bottom";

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
  const { settle, stop } = followBottomOnResize(
    el,
    wrapper as unknown as Element,
    { row: "[data-row]", pinned: () => state.pinned, moved: (top) => moves.push(top), released: () => { state.released++; state.pinned = false; }, rejoined: () => { state.rejoined++; state.pinned = true; } },
    StubObserver,
    () => state.time,
  );
  const observer = StubObserver.last!;
  return { moves, wrapper, settle, stop, observer, state };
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

  it("settles as soon as it is told of rows that were measured, with nothing left for the observer", () => {
    const el = scroller(600);
    const { observer, wrapper, moves, state, settle } = setup(el, true);
    set(el, { scrollHeight: 1022 });
    settle();
    expect(el.scrollTop).toBe(1022);
    observer.fire();
    expect(moves).toEqual([1022]);
    // What the reader opens is theirs here too, and stays so.
    const card = row(120);
    wrapper.dispatch("click", card);
    card.height = 420;
    set(el, { scrollTop: 622, scrollHeight: 1322 });
    settle();
    observer.fire();
    expect(state.released).toBe(1);
    expect(moves).toEqual([1022]);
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

// scrollHeight 1000, clientHeight 400: the last line is at scrollTop 600.
const at = (top: number, prevTop: number, extra: { pinned?: boolean; reader?: boolean; scrollHeight?: number } = {}) =>
  followAfterScroll({
    pinned: extra.pinned ?? true,
    prevTop,
    top,
    gap: (extra.scrollHeight ?? 1000) - top - 400,
    reader: extra.reader ?? false,
  });

describe("transcriptRange", () => {
  const drawn = (pinned: boolean, startIndex: number, endIndex: number, tail = 8) => {
    const rows = transcriptRange(tail, { pinned })({ startIndex, endIndex, overscan: 1, count: 100 });
    return [rows[0], rows.at(-1), rows.length];
  };

  it("draws the recent turns at the end, and one neighbour on either side elsewhere", () => {
    expect(drawn(true, 96, 99)).toEqual([88, 99, 12]);
    expect(drawn(false, 96, 99)).toEqual([88, 99, 12]);
    expect(drawn(true, 96, 99, 2)).toEqual([94, 99, 6]);
    expect(drawn(false, 40, 43)).toEqual([39, 44, 6]);
  });

  it("keeps the turns at the end while the view is about to go there", () => {
    // The view got lower, or two messages came: the end is out of view until the follower has scrolled.
    expect(drawn(true, 95, 97)).toEqual([87, 99, 13]);
    expect(drawn(true, 96, 97, 2)).toEqual([94, 99, 6]);
  });

  it("does not keep them for a reader who scrolled up", () => {
    expect(drawn(false, 95, 97)).toEqual([94, 98, 5]);
  });

  it("does not draw more at the start of a long conversation that is being opened", () => {
    expect(drawn(true, 0, 4)).toEqual([0, 5, 6]);
  });
});

describe("followAfterScroll", () => {
  it("a reader's small scroll up during streaming detaches", () => {
    // 3 px of a touch drag, one notch of a trackpad: well inside the old 100 px zone.
    expect(at(597, 600, { reader: true })).toBe(false);
    expect(at(540, 600, { reader: true })).toBe(false);
    expect(at(590, 600, { reader: true, scrollHeight: 1040 })).toBe(false);
  });

  it("stays pinned while content grows under a pinned reader", () => {
    expect(at(600, 600, { scrollHeight: 1040 })).toBe(true);
    expect(at(600, 600, { scrollHeight: 1040, reader: true })).toBe(true);
    // The follow's own jump to the new last line.
    expect(at(640, 600, { scrollHeight: 1040 })).toBe(true);
  });

  it("a clamp that leaves the reader on the last line keeps them pinned", () => {
    // Content shrank (a card collapsed, the composer shrank): scrollTop went down, the gap is gone.
    expect(at(300, 600, { scrollHeight: 700 })).toBe(true);
    expect(at(300, 600, { scrollHeight: 700, reader: true })).toBe(true);
    expect(at(599.4, 600, { reader: true })).toBe(true);
  });

  it("a small shift the reader did not make does not detach", () => {
    // A row above re-measured a few pixels shorter before the list height caught up.
    expect(at(597, 600)).toBe(true);
    expect(at(540, 600)).toBe(true);
  });

  it("a long way up detaches even when no input was seen (a scrollbar, find-in-page, a search jump)", () => {
    expect(at(400, 600)).toBe(false);
    expect(at(0, 600)).toBe(false);
  });

  it("pins again only on the last line", () => {
    // Scrolling back down: 50 px short is still reading earlier text.
    expect(at(550, 300, { pinned: false, reader: true })).toBe(false);
    expect(at(550, 300, { pinned: false })).toBe(false);
    expect(at(600, 550, { pinned: false, reader: true })).toBe(true);
    expect(at(599.5, 550, { pinned: false })).toBe(true);
  });

  it("a released reader stays released while scrolling around", () => {
    expect(at(200, 300, { pinned: false, reader: true })).toBe(false);
    expect(at(298, 300, { pinned: false })).toBe(false);
    expect(at(300, 300, { pinned: false, scrollHeight: 1200 })).toBe(false);
  });
});

describe("readerScrollInput", () => {
  it("counts the wheel, a touch drag and scroll keys", () => {
    expect(readerScrollInput({ type: "wheel" })).toBe(true);
    expect(readerScrollInput({ type: "touchmove" })).toBe(true);
    for (const key of ["ArrowUp", "PageUp", "Home", " ", "Tab"]) expect(readerScrollInput({ type: "keydown", key })).toBe(true);
    expect(readerScrollInput({ type: "keydown", key: "a" })).toBe(false);
    expect(readerScrollInput({ type: "keydown", key: "Enter" })).toBe(false);
  });

  it("counts a press on the scrollbar or the middle button, not a click on content", () => {
    expect(readerScrollInput({ type: "pointerdown", onScroller: true, button: 0 })).toBe(true);
    expect(readerScrollInput({ type: "pointerdown", onScroller: false, button: 1 })).toBe(true);
    expect(readerScrollInput({ type: "pointerdown", onScroller: false, button: 0 })).toBe(false);
  });

  it("an input counts for a short while only", () => {
    expect(readerIsScrolling(1000, 1000 + READER_SCROLL_MS)).toBe(true);
    expect(readerIsScrolling(1000, 1001 + READER_SCROLL_MS)).toBe(false);
    expect(readerIsScrolling(-Infinity, 5)).toBe(false);
  });
});

describe("createTranscriptFollow", () => {
  function rig() {
    // A scroller clamps its position as a browser does.
    let top = 900;
    const el = {
      scrollHeight: 1000,
      clientHeight: 100,
      get scrollTop() {
        return top;
      },
      set scrollTop(v: number) {
        top = Math.max(0, Math.min(v, this.scrollHeight - this.clientHeight));
      },
    };
    const frames: (() => void)[] = [];
    let t = 0;
    const shown: boolean[] = [];
    const follow = createTranscriptFollow(
      (b) => shown.push(b),
      () => t,
      (fn) => frames.push(fn),
      () => {},
    );
    const tick = (ms: number) => {
      t += ms;
      for (const fn of frames.splice(0)) fn();
    };
    return { el, follow, tick, shown };
  }

  it("recognises the old bottom when a card collapses and the composer grows before the scroll event", () => {
    const { el, follow, tick } = rig();
    const wrapper = content();
    const card = row(264);
    el.scrollHeight = 1716;
    el.clientHeight = 525;
    follow.toBottom(el);
    tick(16);
    expect(el.scrollTop).toBe(1191);
    const { stop } = followBottomOnResize(el as unknown as Element & typeof el, wrapper as unknown as Element, {
      row: "[data-row]", pinned: () => follow.pinned, moved: follow.moved,
      released: follow.released, rejoined: follow.rejoined,
    }, StubObserver);
    wrapper.dispatch("click", card);
    card.height -= 124;
    el.scrollHeight -= 124;
    el.scrollTop = 1191; // the browser clamps it to the collapsed content
    expect(el.scrollTop).toBe(1067);
    el.clientHeight -= 109;
    follow.scrolled(el);
    StubObserver.last!.fire();
    expect(follow.pinned).toBe(true);
    expect(el.scrollTop).toBe(el.scrollHeight - el.clientHeight);
    stop();
  });

  it("still honours a touch drag to the previous bottom during a resize", () => {
    const { el, follow, tick } = rig();
    el.clientHeight = 300;
    follow.follow(el);
    tick(16);
    follow.input({ type: "touchmove" }, el);
    el.scrollHeight -= 150;
    el.scrollTop = 550;
    el.clientHeight = 180;
    follow.scrolled(el);
    expect(follow.pinned).toBe(false);
    expect(el.scrollTop).toBe(550);
  });

  it("does not undo a wheel move up that a stream update meets before its scroll event", () => {
    const { el, follow, tick, shown } = rig();
    follow.follow(el);
    tick(16);
    follow.scrolled(el);
    expect(el.scrollTop).toBe(900);
    // The reader turns the wheel up; the browser moves the view at once, and
    // its scroll event comes with the next frame.
    follow.input({ type: "wheel", deltaY: -100 }, el);
    el.scrollTop = 800;
    // A batch of streamed text lands first.
    el.scrollHeight = 1100;
    follow.follow(el);
    tick(16);
    follow.scrolled(el);
    expect(el.scrollTop).toBe(800);
    expect(follow.pinned).toBe(false);
    expect(shown.at(-1)).toBe(true);
  });

  it("keeps following after a wheel turned down, or up where the view cannot move", () => {
    const { el, follow, tick } = rig();
    follow.follow(el);
    tick(16);
    follow.input({ type: "wheel", deltaY: 100 }, el);
    el.scrollHeight = 1100;
    follow.follow(el);
    tick(16);
    expect(el.scrollTop).toBe(1000);
    expect(follow.pinned).toBe(true);

    const short = { scrollTop: 0, scrollHeight: 100, clientHeight: 100 };
    follow.input({ type: "wheel", deltaY: -100 }, short);
    expect(follow.pinned).toBe(true);
  });

  it("lets a scroll key typed into a field of the transcript leave the follow alone", () => {
    const { el, follow, tick } = rig();
    follow.follow(el);
    tick(16);
    follow.input({ type: "keydown", key: "ArrowUp", editable: true }, el);
    expect(follow.pinned).toBe(true);
    follow.input({ type: "keydown", key: "PageUp" }, el);
    expect(follow.pinned).toBe(false);
  });
});
