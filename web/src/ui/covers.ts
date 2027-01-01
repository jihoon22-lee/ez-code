import { useLayoutEffect, useRef } from "react";

/** Something that lies over the screen until it is closed: a dialog, and on a phone the drawer and the tools. */
export interface Cover {
  /** As its ✕ does: one that holds something unsaved asks first and stays. */
  close: () => void;
}

const open: Cover[] = [];
const watchers = new Set<() => void>();

/** What is open, the topmost last. */
export const openCovers = (): readonly Cover[] => open;

/** Calls `changed` whenever something opens or closes. Returns what ends that. */
export function watchCovers(changed: () => void): () => void {
  watchers.add(changed);
  return () => void watchers.delete(changed);
}

const tell = () => watchers.forEach((changed) => changed());

/** While `isOpen`, going back closes this before it leaves the screen (store/navigation.ts). */
export function useCover(isOpen: boolean, close: () => void) {
  const latest = useRef(close);
  useLayoutEffect(() => {
    latest.current = close;
  });
  useLayoutEffect(() => {
    if (!isOpen) return;
    const cover: Cover = { close: () => latest.current() };
    open.push(cover);
    tell();
    return () => {
      open.splice(open.indexOf(cover), 1);
      tell();
    };
  }, [isOpen]);
}
