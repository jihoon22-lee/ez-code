/** The buttons below the text field have no ground and no edge: only what sends the message stands out. */
export const BARE_BUTTON =
  "touch-hit h-32px inline-flex items-center rounded-md text-13 text-dim hover:text-text hover:bg-panel2 data-[state=open]:text-text data-[state=open]:bg-panel2 cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed";

/** A native list in the same look, as wide as what is chosen in it where the browser can do that. */
export const BARE_SELECT =
  "h-32px pointer-coarse:h-36px min-w-0 max-w-full field-sizing-content truncate rounded-md bg-transparent px-2 text-13 text-dim hover:text-text hover:bg-panel2 cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed";

/** One that is only as wide as its icon, and wide enough for a finger on a phone. */
export const BARE_ICON = `${BARE_BUTTON} w-32px max-md:w-[44px] pointer-coarse:w-[44px] shrink-0 justify-center`;
