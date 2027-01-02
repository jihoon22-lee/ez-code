// A text field as high as its text. A copy of the text lies in the same grid
// cell and gives the height, so nothing is measured while the user types.
import type { KeyboardEvent, Ref, TextareaHTMLAttributes } from "react";
import { isImeEnter } from "../../lib/shortcuts";
import { cn } from "../../lib/utils";

/** Enter with Ctrl or ⌘ sends a text of several lines. */
export const sends = (e: KeyboardEvent) => e.key === "Enter" && (e.ctrlKey || e.metaKey) && !isImeEnter(e);

/** `className` has the colour of its edge and its ground, and everything that says how high the text is. */
export function GrowingText({ className, value, ref, ...props }: Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, "value"> & { value: string; ref?: Ref<HTMLTextAreaElement> }) {
  return (
    <div className="grid flex-1 min-w-0">
      <div aria-hidden className={cn("invisible min-w-0 border whitespace-pre-wrap break-words [grid-area:1/1]", className)}>
        {`${value || (props.placeholder ?? "")}\u200b`}
      </div>
      <textarea
        rows={1}
        {...props}
        ref={ref}
        value={value}
        className={cn("block w-full min-w-0 resize-none overflow-hidden rounded-md border text-text placeholder:text-faint outline-none transition-colors [grid-area:1/1] break-words", className)}
      />
    </div>
  );
}
