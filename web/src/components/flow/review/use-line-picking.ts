// Which lines a comment is about: a press on a line number, a drag over them,
// Shift with a press, or (on a phone) 범위 and then the last line. With the
// keyboard the arrows walk over the numbers. One set of listeners on the box
// around the hunks serves every line.
import { useEffect, useRef, useState, type KeyboardEvent, type MouseEvent, type RefObject } from "react";
import { spotOf, type LineSpot, type Placed } from "../../../lib/review-comments";
import type { DiffHunk } from "../../../lib/turn-grouping";

interface Line {
  hunk: number;
  line: number;
  side: LineSpot["side"];
}

/** The line of the diff an event is on; with `number`, only when it is on its number. */
function lineAt(target: EventTarget, number = false): Line | null {
  const element = target as Element;
  if (number && !element.closest("[data-pick]")) return null;
  const row = element.closest<HTMLElement>("[data-line]");
  const hunk = row?.closest<HTMLElement>("[data-hunk]");
  return row && hunk ? { hunk: Number(hunk.dataset.hunk), line: Number(row.dataset.line), side: row.dataset.side as Line["side"] } : null;
}

const numbers = (box: HTMLElement | null) => [...(box?.querySelectorAll<HTMLElement>("[data-pick]") ?? [])];

/** Focuses the number of a line; it may stand on both sides. */
export function focusLine(box: HTMLElement | null, hunk: number, line: number) {
  box?.querySelector<HTMLElement>(`[data-hunk="${hunk}"] [data-line="${line}"] [data-pick]`)?.focus({ preventScroll: true });
}

export interface LinePicking {
  box: RefObject<HTMLDivElement | null>;
  hunks: readonly DiffHunk[];
  /** The lines of the comment that is open. */
  open: (Placed & Pick<LineSpot, "side">) | null;
  picking: boolean;
  /** `extends`: they are other lines for the comment that is open. */
  onPick: (spot: LineSpot, extend: boolean) => void;
}

export function useLinePicking({ box, hunks, open, picking, onPick }: LinePicking) {
  const [dragged, setDragged] = useState<{ hunk: number; first: number; last: number } | null>(null);
  const drag = useRef<{ from: Line; spot: LineSpot | null } | null>(null);
  const last = useRef<Line | null>(null);
  /** The line a press with Shift counts from: `last` as it was before that press took the focus. */
  const anchor = useRef<Line | null>(null);
  const pick = useRef(onPick);
  useEffect(() => {
    pick.current = onPick;
  });

  const between = (from: Line, to: Line) => (from.hunk === to.hunk ? spotOf(hunks[from.hunk].lines, from.line, to.line, from.side) : null);

  // The one number that Tab stops at: the last that had the focus, else the first that changed.
  useEffect(() => {
    const all = numbers(box.current);
    if (all.length && !all.some((n) => n.tabIndex === 0)) {
      const changed = all.find((n) => {
        const at = lineAt(n)!;
        return hunks[at.hunk]?.lines[at.line]?.kind !== "context";
      });
      (changed ?? all[0]).tabIndex = 0;
    }
  });

  useEffect(() => {
    const end = () => {
      const spot = drag.current?.spot;
      drag.current = null;
      setDragged(null);
      if (spot) pick.current(spot, false);
    };
    window.addEventListener("mouseup", end);
    return () => window.removeEventListener("mouseup", end);
  }, []);

  function walk(e: KeyboardEvent) {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    const here = (e.target as Element).closest<HTMLElement>("[data-pick]");
    if (!step || !here || e.ctrlKey || e.metaKey || e.altKey) return;
    e.preventDefault();
    const side = lineAt(here)!.side;
    // Side by side, down the same column.
    const column = here.closest("[data-split]") ? numbers(box.current).filter((n) => lineAt(n)!.side === side) : numbers(box.current);
    column[column.indexOf(here) + step]?.focus();
  }

  const handlers = {
    onMouseDown(e: MouseEvent) {
      anchor.current = last.current;
      const from = e.button === 0 && !e.shiftKey && !picking ? lineAt(e.target, true) : null;
      if (from) drag.current = { from, spot: null };
    },
    onMouseOver(e: MouseEvent) {
      if (!drag.current) return;
      const to = lineAt(e.target);
      const { from } = drag.current;
      const spot = to && between(from, to);
      if (!to || !spot) return; // Between hunks, or on a line of the other side: the range stays as it was.
      drag.current.spot = to.line === from.line ? null : spot;
      setDragged({ hunk: from.hunk, first: Math.min(from.line, to.line), last: Math.max(from.line, to.line) });
    },
    onClick(e: MouseEvent) {
      const to = lineAt(e.target, true);
      if (!to) return;
      last.current = to;
      if (picking || e.shiftKey) {
        const from = open ? { hunk: open.hunk, line: open.first, side: open.side } : anchor.current;
        const spot = from && between(from, to);
        if (spot) return pick.current(spot, open !== null);
        if (picking) return; // No range ends there; another line may be meant.
      }
      pick.current(between(to, to)!, false);
    },
    onFocus(e: { target: Element }) {
      const now = lineAt(e.target, true);
      if (!now) return;
      for (const n of numbers(box.current)) if (n.tabIndex === 0) n.tabIndex = -1;
      e.target.closest<HTMLElement>("[data-pick]")!.tabIndex = 0;
      last.current = now;
    },
    onKeyDown: walk,
  };
  return { dragged, handlers };
}
