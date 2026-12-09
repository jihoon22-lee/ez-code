/** The scroll geometry the follower reads and writes. */
export interface BottomScroller {
  scrollTop: number;
  readonly scrollHeight: number;
  readonly clientHeight: number;
}

type ObserverConstructor = new (callback: () => void) => Pick<ResizeObserver, "observe" | "disconnect">;

/**
 * Keeps a pinned scroller on its last line when the scroller itself or its
 * content changes size: a bar taking room above the composer, the composer
 * growing, a code block or image laying out. Message-driven follows stay with
 * the caller; this covers size changes that come without a new message.
 * A reader who is not pinned is never moved. Returns the disconnect function.
 */
export function followBottomOnResize(
  scroller: BottomScroller & Element,
  content: Element,
  follow: { pinned(): boolean; moved(top: number): void },
  Observer: ObserverConstructor = ResizeObserver,
): () => void {
  const observer = new Observer(() => {
    if (!follow.pinned()) return;
    if (scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <= 1) return;
    scroller.scrollTop = scroller.scrollHeight;
    follow.moved(scroller.scrollTop);
  });
  observer.observe(scroller);
  observer.observe(content);
  return () => observer.disconnect();
}
