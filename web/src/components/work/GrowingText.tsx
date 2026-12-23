// A text field as high as its text. A copy of the text lies in the same grid
// cell and gives the height, so nothing is measured while the user types.
import type { Ref, TextareaHTMLAttributes } from "react";
import { cn } from "../../lib/utils";

/** An input method takes this key to finish a syllable: it is not meant for the page. */
export const composing = (e: { nativeEvent: { isComposing?: boolean }; keyCode?: number }) => Boolean(e.nativeEvent.isComposing) || e.keyCode === 229;

/** Ctrl or ⌘ with Enter. */
export const sends = (e: { key: string; ctrlKey: boolean; metaKey: boolean; keyCode?: number; nativeEvent: { isComposing?: boolean } }) =>
  e.key === "Enter" && (e.ctrlKey || e.metaKey) && !composing(e);

export function GrowingText({ className, value, ref, ...props }: Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, "value"> & { value: string; ref?: Ref<HTMLTextAreaElement> }) {
  return (
    <div className="grid flex-1 min-w-0">
      <div aria-hidden className={cn("invisible min-w-0 border border-transparent whitespace-pre-wrap break-words [grid-area:1/1]", className)}>
        {`${value || (props.placeholder ?? "")}\u200b`}
      </div>
      <textarea
        rows={1}
        {...props}
        ref={ref}
        value={value}
        className={cn("block w-full min-w-0 resize-none overflow-hidden rounded-md border bg-transparent text-text placeholder:text-faint outline-none transition-colors [grid-area:1/1] break-words", className)}
      />
    </div>
  );
}
