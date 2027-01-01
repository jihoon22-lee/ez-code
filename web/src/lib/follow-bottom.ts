import { defaultRangeExtractor } from "@tanstack/react-virtual";

/** The scroll geometry the follower reads and writes. */
export interface BottomScroller {
  scrollTop: number;
  readonly scrollHeight: number;
  readonly clientHeight: number;
}

type ObserverConstructor = new (callback: () => void) => Pick<ResizeObserver, "observe" | "disconnect">;

/** How long a reader's click or key press in the transcript owns the growth of its row. */
export const READER_ACTION_MS = 1000;

/** The reader is on the last line when at most this much is below the view (sub-pixel layouts never reach 0). */
export const BOTTOM_GAP = 1;

/** How long after a wheel, touch, key or scrollbar input a scroll counts as the reader's. */
export const READER_SCROLL_MS = 1000;

// Without an input from the reader, an upward move counts as theirs only when
// it is this large and ends this far from the last line (a scrollbar the page
// got no event for, find-in-page, a search jump). Anything smaller is a
// re-measured row or a clamp, seen before the list height caught up.
const UNSEEN_STEP = 4;
const UNSEEN_GAP = 100;

const SCROLL_KEYS = new Set(["ArrowUp", "ArrowDown", "PageUp", "PageDown", "Home", "End", " ", "Tab"]);

/**
 * Whether an event on the transcript scroller is the reader moving the view:
 * the wheel, a touch drag, a scroll key (Tab moves focus, and the view with
 * it), a press on the scrollbar (`onScroller`: the scroller itself was hit,
 * not its content) or the middle button's auto-scroll.
 */
export function readerScrollInput(e: { type: string; key?: string; button?: number; onScroller?: boolean }): boolean {
  if (e.type === "wheel" || e.type === "touchmove") return true;
  if (e.type === "keydown") return SCROLL_KEYS.has(e.key ?? "");
  if (e.type === "pointerdown") return Boolean(e.onScroller) || e.button === 1;
  return false;
}

/** Whether the reader's last scroll input (`inputAt`) is recent enough to own a scroll seen at `now`. */
export function readerIsScrolling(inputAt: number, now: number): boolean {
  return now - inputAt <= READER_SCROLL_MS;
}

/**
 * Whether the transcript follows its last line after a scroll event.
 *
 * The reader is pinned on the last line and nowhere else: scrolling back down
 * pins again only when the last line is reached. Any move up that the reader
 * made (`reader`: an input of theirs was just seen) and that leaves the last
 * line releases them, however small, so streaming never pulls back a reader
 * who started to scroll up. A move up nobody asked for keeps a pinned reader
 * pinned unless it is large and ends far from the last line.
 */
export function followAfterScroll(s: { pinned: boolean; prevTop: number; top: number; gap: number; reader: boolean }): boolean {
  if (s.gap <= BOTTOM_GAP) return true;
  if (!s.pinned || s.top >= s.prevTop) return s.pinned;
  if (s.reader) return false;
  return !(s.prevTop - s.top > UNSEEN_STEP && s.gap >= UNSEEN_GAP);
}

/**
 * Keeps a pinned scroller on its last line when the scroller itself or its
 * content changes size: a bar taking room above the composer, the composer
 * growing, a code block or image laying out. Message-driven follows stay with
 * the caller; this covers size changes that come without a new message.
 * A reader who is not pinned is never moved.
 *
 * Growth of the row the reader just clicked or pressed Enter/Space in (a card
 * or step they expanded) is theirs: the view stays where it is so what they
 * opened does not slide away, and if the bottom is now out of view the reader
 * is released (`released`) instead of pinned. A size change that leaves an
 * unpinned reader on the last line (collapsing it again) pins them again
 * (`rejoined`).
 *
 * `settle` is for whoever sizes the content while a frame's sizes are being
 * observed. An observer hears of an element in that frame only if nothing
 * deeper in the page was heard of before it: rows come first, so the list
 * they made longer is heard of a frame late. Until then all that stands below
 * them is drawn lower, and a button there is gone from under a press.
 */
export function followBottomOnResize(
  scroller: BottomScroller & Element,
  content: Element,
  follow: { row: string; pinned(): boolean; moved(top: number, height: number): void; released(): void; rejoined(): void },
  Observer: ObserverConstructor = ResizeObserver,
  now: () => number = () => performance.now(),
): { settle(): void; stop(): void } {
  let clientHeight = scroller.clientHeight;
  let action: { row: Element; height: number; at: number } | null = null;
  const onAction = (e: Event) => {
    if (e.type === "keydown" && (e as KeyboardEvent).key !== "Enter" && (e as KeyboardEvent).key !== " ") return;
    const target = e.target as Element | null;
    const row = typeof target?.closest === "function" ? target.closest(follow.row) : null;
    action = row ? { row, height: row.getBoundingClientRect().height, at: now() } : null;
  };
  const settle = () => {
    const outside = scroller.clientHeight !== clientHeight;
    clientHeight = scroller.clientHeight;
    const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    if (action && now() - action.at > READER_ACTION_MS) action = null;
    if (!outside && action && action.row.getBoundingClientRect().height !== action.height) {
      action = null;
      if (follow.pinned() && gap > BOTTOM_GAP) follow.released();
      else if (!follow.pinned() && gap <= BOTTOM_GAP) follow.rejoined();
      return;
    }
    if (!follow.pinned()) {
      if (gap <= BOTTOM_GAP) follow.rejoined();
      return;
    }
    if (gap <= BOTTOM_GAP) return;
    scroller.scrollTop = scroller.scrollHeight;
    follow.moved(scroller.scrollTop, scroller.clientHeight);
  };
  const observer = new Observer(settle);
  observer.observe(scroller);
  observer.observe(content);
  content.addEventListener("click", onAction, true);
  content.addEventListener("keydown", onAction, true);
  return {
    settle,
    stop() {
      observer.disconnect();
      content.removeEventListener("click", onAction, true);
      content.removeEventListener("keydown", onAction, true);
    },
  };
}

/**
 * The rows the transcript draws: those in view with one neighbour on either
 * side, so that a prepend can still measure the row after a re-keyed first
 * answer, and at the end `tail` of them, which copying, the keyboard and a
 * stream use.
 *
 * While the view follows the last line, the end can be out of view for a
 * moment: a message came, or the keyboard of a phone took the lower part of
 * the screen. The view is about to go there, so its rows stay: made anew they
 * would forget what was opened, sorted or played in them.
 */
export function transcriptRange(tail: number, follow: { readonly pinned: boolean }): typeof defaultRangeExtractor {
  return (range) => {
    const below = range.count - 1 - range.endIndex;
    return defaultRangeExtractor(below <= (follow.pinned ? tail : 0) ? { ...range, overscan: tail } : range);
  };
}

/** A scroll input as the transcript sees it. */
export interface ReaderInput {
  type: string;
  key?: string;
  button?: number;
  onScroller?: boolean;
  /** The wheel's vertical delta (negative: up). */
  deltaY?: number;
  shiftKey?: boolean;
  /** The key went to a field (a form in the transcript), where it moves a caret, not the view. */
  editable?: boolean;
}

const UP_KEYS = new Set(["ArrowUp", "PageUp", "Home"]);

/**
 * Whether an input of the reader moves the view up: the wheel turned up, or
 * a key that scrolls up (outside a field). The browser applies it before its
 * scroll event is sent, and a follow write in between would put the view back.
 */
export function readerMovesUp(e: ReaderInput): boolean {
  if (e.type === "wheel") return (e.deltaY ?? 0) < 0;
  if (e.type !== "keydown" || e.editable) return false;
  return UP_KEYS.has(e.key ?? "") || (e.key === " " && Boolean(e.shiftKey));
}

/**
 * The transcript's follow of its last line: whether the reader is pinned
 * there, and the three things that write the view (a new message or text, the
 * frame after it, a size change) and the scroll events that read it.
 * `show` says whether the "맨 아래로" button is due.
 */
export function createTranscriptFollow(
  show: (button: boolean) => void,
  now: () => number = () => performance.now(),
  frame: (fn: () => void) => number = (fn) => window.requestAnimationFrame(fn),
  cancelFrame: (id: number) => void = (id) => window.cancelAnimationFrame(id),
) {
  let lastTop = 0;
  let lastHeight = 0;
  let autoScrolling = false;
  let inputAt = -Infinity;
  const follow = {
    pinned: true,
    /** The transcript changed: a pinned reader is put on the last line, now and in the next frame. */
    follow(el: BottomScroller): () => void {
      if (!follow.pinned) return () => {};
      autoScrolling = true;
      el.scrollTop = el.scrollHeight;
      follow.moved(el.scrollTop, el.clientHeight);
      const id = frame(() => {
        if (follow.pinned) {
          el.scrollTop = el.scrollHeight;
          follow.moved(el.scrollTop, el.clientHeight);
        }
        autoScrolling = false;
      });
      return () => {
        cancelFrame(id);
        autoScrolling = false;
      };
    },
    /** A scroll event. */
    scrolled(el: BottomScroller) {
      const prevTop = lastTop;
      const prevHeight = lastHeight;
      const top = el.scrollTop;
      const height = el.clientHeight;
      follow.moved(top, height);
      const reader = readerIsScrolling(inputAt, now());
      // The follow's own scroll says nothing; a reader who scrolls during it is still heard.
      if (autoScrolling && !reader) return;
      // A collapsing card can clamp scrollTop to the old viewport's
      // bottom. If the composer then grows in the same frame, scroll fires
      // before ResizeObserver and the apparent gap is just the lost height.
      // Leave the pin for the resize handler unless the reader moved.
      const remaining = el.scrollHeight - top;
      if (follow.pinned && !reader && top < prevTop && height < prevHeight &&
          Math.abs(remaining - prevHeight) <= BOTTOM_GAP) return;
      const pinned = followAfterScroll({ pinned: follow.pinned, prevTop, top, gap: remaining - height, reader });
      follow.pinned = pinned;
      show(!pinned);
    },
    /**
     * Wheel, touch drag, scroll keys and the scrollbar: a scroll right after
     * one of these is the reader's. One that moves the view up, where it can
     * move, releases the follow at once: the browser may move the view before
     * its scroll event comes, and a stream update in between must not take
     * the reader back down.
     */
    input(e: ReaderInput, el?: BottomScroller) {
      if (!readerScrollInput(e)) return;
      inputAt = now();
      if (follow.pinned && el && el.scrollTop > 0 && readerMovesUp(e)) {
        follow.pinned = false;
        show(true);
      }
    },
    /** The "맨 아래로" button. */
    toBottom(el: BottomScroller) {
      follow.pinned = true;
      autoScrolling = true;
      el.scrollTop = el.scrollHeight;
      follow.moved(el.scrollTop, el.clientHeight);
      show(false);
      frame(() => {
        autoScrolling = false;
      });
    },
    /** The view was put somewhere by other code (an older page loaded above). */
    moved(top: number, height: number) {
      lastTop = top;
      lastHeight = height;
    },
    released() {
      follow.pinned = false;
      show(true);
    },
    rejoined() {
      follow.pinned = true;
      show(false);
    },
  };
  return follow;
}
