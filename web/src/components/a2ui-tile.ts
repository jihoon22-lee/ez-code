// A part of a card an agent draws. The card has an edge; its parts are told
// apart by a tint, and by an edge where a tint is too little (theme.css).
export const TILE_SHAPE = "ez-tile rounded-md p-3";
export const TILE = `${TILE_SHAPE} bg-panel2`;
/** What a part is called. */
export const TILE_TITLE = "text-13 font-semibold text-text break-keep [overflow-wrap:anywhere]";
/** A choice within a part, or within a form. */
export const OPTION = "min-h-[32px] pointer-coarse:min-h-[44px] rounded-md border px-3 text-13 cursor-pointer transition-colors";
export const OPTION_ON = "border-accent bg-accent/15 text-text";
export const OPTION_OFF = "border-border bg-bg text-dim hover:text-text";
