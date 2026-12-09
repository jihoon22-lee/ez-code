/** The scroll geometry the follower reads and writes. */
export interface BottomScroller {
  scrollTop: number;
  readonly scrollHeight: number;
  readonly clientHeight: number;
}

type ObserverConstructor = new (callback: () => void) => Pick<ResizeObserver, "observe" | "disconnect">;

/** How long a reader's click or key press in the transcript owns the growth of its row. */
export const READER_ACTION_MS = 1000;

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
 * (`rejoined`). Returns the disconnect function.
 */
export function followBottomOnResize(
  scroller: BottomScroller & Element,
  content: Element,
  follow: { row: string; pinned(): boolean; moved(top: number): void; released(): void; rejoined(): void },
  Observer: ObserverConstructor = ResizeObserver,
  now: () => number = () => performance.now(),
): () => void {
  let clientHeight = scroller.clientHeight;
  let action: { row: Element; height: number; at: number } | null = null;
  const onAction = (e: Event) => {
    if (e.type === "keydown" && (e as KeyboardEvent).key !== "Enter" && (e as KeyboardEvent).key !== " ") return;
    const target = e.target as Element | null;
    const row = typeof target?.closest === "function" ? target.closest(follow.row) : null;
    action = row ? { row, height: row.getBoundingClientRect().height, at: now() } : null;
  };
  const observer = new Observer(() => {
    const outside = scroller.clientHeight !== clientHeight;
    clientHeight = scroller.clientHeight;
    const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
    if (action && now() - action.at > READER_ACTION_MS) action = null;
    if (!outside && action && action.row.getBoundingClientRect().height !== action.height) {
      action = null;
      if (follow.pinned() && gap > 1) follow.released();
      else if (!follow.pinned() && gap <= 1) follow.rejoined();
      return;
    }
    if (!follow.pinned()) {
      if (gap <= 1) follow.rejoined();
      return;
    }
    if (gap <= 1) return;
    scroller.scrollTop = scroller.scrollHeight;
    follow.moved(scroller.scrollTop);
  });
  observer.observe(scroller);
  observer.observe(content);
  content.addEventListener("click", onAction, true);
  content.addEventListener("keydown", onAction, true);
  return () => {
    observer.disconnect();
    content.removeEventListener("click", onAction, true);
    content.removeEventListener("keydown", onAction, true);
  };
}
