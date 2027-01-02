/**
 * A button that reads as a link, on a line of its own or at the end of one.
 * For a finger that line is 32px high, and the link takes a touch in 44px
 * (.touch-hit). One in the middle of a sentence is not this: it stays as high
 * as the text.
 */
export const LINK = "touch-hit inline-flex h-24px touch:h-32px shrink-0 items-center gap-1 text-12 text-accent hover:underline cursor-pointer";
