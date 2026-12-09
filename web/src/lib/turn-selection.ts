import { isExportableTurn } from "./conversation-format";
import type { GroupedTurn } from "./turn-grouping";

// Selection of transcript turns for copying. Turns are identified by their
// render key (kept when an optimistic prompt becomes the canonical message),
// never by DOM position, so it works with the virtualized list and survives
// older pages being prepended.

export interface TurnSelection {
  keys: ReadonlySet<string>;
  /** Last turn toggled without Shift; the start of a Shift range. */
  anchor: string;
}

export const EMPTY_SELECTION: TurnSelection = { keys: new Set(), anchor: "" };

/** Keys of the turns that can be selected, in transcript order. */
export function selectableKeys(turns: GroupedTurn[]): string[] {
  return turns.filter(isExportableTurn).map((t) => t.key);
}

/**
 * Click on a turn's checkbox. With `range`, every selectable turn between the
 * anchor and this one takes the clicked turn's new state.
 */
export function toggleTurn(selection: TurnSelection, ordered: string[], key: string, range = false): TurnSelection {
  const index = ordered.indexOf(key);
  if (index < 0) return selection;
  const keys = new Set(selection.keys);
  const select = !keys.has(key);
  const from = range && selection.anchor ? ordered.indexOf(selection.anchor) : -1;
  if (from < 0) {
    if (select) keys.add(key);
    else keys.delete(key);
    return { keys, anchor: key };
  }
  const [lo, hi] = from < index ? [from, index] : [index, from];
  for (const k of ordered.slice(lo, hi + 1)) {
    if (select) keys.add(k);
    else keys.delete(k);
  }
  return { keys, anchor: selection.anchor };
}

export function selectAll(ordered: string[]): TurnSelection {
  return { keys: new Set(ordered), anchor: ordered[ordered.length - 1] ?? "" };
}

/** Drops keys of turns that are gone or no longer selectable. */
export function pruneSelection(selection: TurnSelection, ordered: string[]): TurnSelection {
  const present = new Set(ordered);
  let changed = false;
  const keys = new Set<string>();
  for (const key of selection.keys) {
    if (present.has(key)) keys.add(key);
    else changed = true;
  }
  const anchor = present.has(selection.anchor) ? selection.anchor : "";
  return changed || anchor !== selection.anchor ? { keys, anchor } : selection;
}

/** The selected turns in transcript order. */
export function selectedTurns(turns: GroupedTurn[], selection: TurnSelection): GroupedTurn[] {
  return turns.filter((t) => selection.keys.has(t.key) && isExportableTurn(t));
}

/** "여기부터 끝까지": this turn and every later exportable turn. */
export function turnsFrom(turns: GroupedTurn[], key: string): GroupedTurn[] {
  const index = turns.findIndex((t) => t.key === key);
  return index < 0 ? [] : turns.slice(index).filter(isExportableTurn);
}
