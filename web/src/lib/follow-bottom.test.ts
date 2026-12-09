import { describe, expect, it } from "vitest";
import { followBottomOnResize } from "./follow-bottom";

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

// scrollHeight 1000, clientHeight 400: the bottom is scrollTop 600.
function scroller(scrollTop: number, clientHeight = 400) {
  return { scrollTop, scrollHeight: 1000, clientHeight } as unknown as Element & { scrollTop: number; scrollHeight: number; clientHeight: number };
}

function setup(el: ReturnType<typeof scroller>, pinned: boolean) {
  const moves: number[] = [];
  const content = {} as Element;
  const stop = followBottomOnResize(el, content, { pinned: () => pinned, moved: (top) => moves.push(top) }, StubObserver);
  const observer = StubObserver.last!;
  return { moves, content, stop, observer };
}

describe("followBottomOnResize", () => {
  it("observes the scroller and its content and disconnects on stop", () => {
    const el = scroller(600);
    const { observer, content, stop } = setup(el, true);
    expect(observer.observed).toEqual([el, content]);
    stop();
    expect(observer.disconnected).toBe(true);
  });

  it("moves a pinned scroller back to the bottom when it shrinks", () => {
    const el = scroller(600);
    const { observer, moves } = setup(el, true);
    // A 34 px bar above the composer takes room from the scroller.
    (el as { clientHeight: number }).clientHeight = 366;
    observer.fire();
    expect(el.scrollTop).toBe(1000);
    expect(moves).toEqual([1000]);
  });

  it("leaves a reader who scrolled up where they are", () => {
    const el = scroller(200);
    const { observer, moves } = setup(el, false);
    (el as { clientHeight: number }).clientHeight = 366;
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
});
