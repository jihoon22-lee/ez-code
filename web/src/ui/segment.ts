import { cn } from "../lib/utils";

/**
 * Choices that stand beside each other and of which one holds: the parts of a
 * screen, the kinds of a list, what a chart shows. They look the same
 * everywhere; whether one is a tab, a radio or a pressed button is up to who
 * draws it.
 */

/** The box around them. In a bar that has an edge of its own they stand without it. */
export const SEGMENTS = "inline-flex items-center rounded-lg border border-border bg-bg p-[3px]";

const CHOICE =
  "touch-hit inline-flex h-24px touch:h-32px touch:min-w-[44px] items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-2.5 text-12 font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed";

export function segment(chosen: boolean): string {
  return cn(CHOICE, chosen ? "bg-panel2 text-text shadow-xs ring-1 ring-border2" : "text-dim hover:text-text");
}
