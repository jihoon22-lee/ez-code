// Times that run. One timer serves the whole page, and what a component gets
// is its text, so it draws again only when that text changes.
import { useSyncExternalStore } from "react";
import { daemonNow } from "../lib/daemon-clock";
import { durationText } from "../lib/progress";
import { formatRelativeTime } from "../lib/utils";

const readers = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;
let now = 0;

/** The time of the last tick, the same for every text on the page; the Daemon's clock. */
export function tickTime(): number {
  return timer === undefined ? daemonNow() : now;
}

export function onTick(read: () => void): () => void {
  if (timer === undefined) {
    now = daemonNow();
    timer = setInterval(() => {
      now = daemonNow();
      for (const reader of readers) reader();
    }, 1000);
  }
  readers.add(read);
  return () => {
    readers.delete(read);
    if (readers.size) return;
    clearInterval(timer);
    timer = undefined;
  };
}

/** A text that depends on the time. */
export function useTimeText(text: (now: number) => string): string {
  const read = () => text(tickTime());
  return useSyncExternalStore(onTick, read, read);
}

/** How long something has gone on. */
export function Elapsed({ since, className }: { since: number; className?: string }) {
  const text = useTimeText((time) => durationText(time - since));
  return <span className={className}>{text}</span>;
}

/** How long ago something was. */
export function Ago({ at, className }: { at: number; className?: string }) {
  const text = useTimeText((time) => formatRelativeTime(at, time));
  return <span className={className}>{text}</span>;
}
