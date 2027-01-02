import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import { useCallback, useState, type ReactElement, type ReactNode } from "react";
import { cn } from "../lib/utils";
import { keepsMovedFocus } from "./action-menu";
import { useCover } from "./covers";
import { focusPlace } from "./focus-place";

/**
 * A report that stays until closed is drawn above an open dialog. Pressing
 * it is not a press outside the dialog: the dialog and what was typed in it
 * stay.
 */
export function keepOpenForToast(e: Event) {
  const target = e.target;
  if (target instanceof Element && target.closest("[data-toast-host]")) e.preventDefault();
}

/** What had the focus before a dialog, and the part of the screen that stood in. */
interface Before {
  focus: HTMLElement | null;
  part: HTMLElement | null;
  /** Where that part is a dialog: the same for it. One may have led to the next. */
  first?: Before;
}

/** By the content of the dialog. */
const befores = new WeakMap<Element, Before>();
/** Of the dialog that has gone and is about to give the focus back: one that comes up at that moment finds it nowhere. */
let closing: Before | undefined;

function before(): Before {
  const nothing = { focus: null, part: null, first: closing };
  // Drawn as text, without a page.
  if (typeof document === "undefined") return nothing;
  let at = document.activeElement;
  // The entry of a menu is gone when the dialog closes: it is the button that opened the menu.
  for (let menu = at?.closest("[role='menu']"); menu; menu = at?.closest("[role='menu']")) {
    at = document.querySelector(`[aria-controls="${CSS.escape(menu.id)}"]`);
  }
  if (!(at instanceof HTMLElement) || at === document.body) return nothing;
  const part = at.closest<HTMLElement>("[role=dialog], [role=complementary], [role=main]");
  return { focus: at, part, first: part ? befores.get(part) : undefined };
}

/** Still there, and not in the closed sheet of a phone. */
const there = (el: HTMLElement | null) => Boolean(el?.isConnected && !el.closest("[inert]"));

/**
 * For the content of every dialog: gives the focus back when it closes, which
 * Radix does for a trigger only, and most dialogs have none. `returnFocus` says
 * where else it goes; `was` is what had it, if that is still there.
 */
export function useFocusBack(open: boolean, returnFocus = (was: HTMLElement | null) => was) {
  // Read while rendering: a field with autoFocus takes the focus before any effect runs.
  const [was, setWas] = useState<Before & { open: boolean }>({ open: false, focus: null, part: null });
  if (was.open !== open) setWas({ ...(open ? before() : was), open });
  return {
    ref: useCallback((content: HTMLElement | null) => {
      if (content) befores.set(content, was);
      else closing = was;
    }, [was]),
    onCloseAutoFocus: (e: Event) => {
      closing = undefined;
      if (keepsMovedFocus(document.activeElement, document.body, null)) return e.preventDefault();
      let at: Before | undefined = was;
      while (at && !there(at.focus) && !there(at.part)) at = at.first;
      const to = returnFocus(at && there(at.focus) ? at.focus : null);
      const place = at?.part ?? document.querySelector<HTMLElement>('[role="main"]');
      // Not into view: a conversation may have gone on behind the dialog.
      if (to) to.focus({ preventScroll: true });
      else if (place && (was.focus || was.first)) focusPlace(place);
      else return;
      e.preventDefault();
    },
  };
}

/** Radix's own root of a dialog, which going back closes as well (ui/covers.ts). Every dialog has this one. */
export function DialogRoot({ open, onOpenChange, children }: { open: boolean; onOpenChange: (open: boolean) => void; children: ReactNode }) {
  useCover(open, () => onOpenChange(false));
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      {children}
    </DialogPrimitive.Root>
  );
}

export function Modal({
  open,
  onOpenChange,
  title,
  trigger,
  description,
  children,
  className,
  returnFocus,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  trigger?: ReactElement;
  description?: string;
  children: ReactNode;
  className?: string;
  returnFocus?: Parameters<typeof useFocusBack>[1];
}) {
  const focus = useFocusBack(open, returnFocus);
  return (
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      {trigger && <DialogPrimitive.Trigger asChild>{trigger}</DialogPrimitive.Trigger>}
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          {...focus}
          onInteractOutside={keepOpenForToast}
          className={cn(
            // An even height puts a full-height dialog on whole pixels. Between them, a line of the text that
            // scrolls behind DialogActions shows at the lower edge.
            "supports-[height:round(down,1px,1px)]:max-h-[round(down,86dvh,2px)]",
            "ez-modal-content fixed left-1/2 top-1/2 z-50 -translate-x-1/2 -translate-y-1/2 w-[calc(100vw-24px)] max-h-[86dvh] flex flex-col rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden outline-none",
            // cn only joins: of two widths the one that comes later in the CSS would win.
            !/(^|\s)max-w-/.test(className ?? "") && "max-w-lg",
            className,
          )}
        >
          <div className="flex items-start justify-between gap-3 px-4 py-3 border-b border-border shrink-0">
            <div className="min-w-0">
              <DialogPrimitive.Title className="text-14 font-semibold text-text">
                {title}
              </DialogPrimitive.Title>
              {description && (
                <DialogPrimitive.Description className="text-12 text-dim mt-0.5">
                  {description}
                </DialogPrimitive.Description>
              )}
            </div>
            <DialogPrimitive.Close
              aria-label="닫기"
              className="touch-hit inline-flex items-center justify-center size-24px rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
            >
              <X size={15} />
            </DialogPrimitive.Close>
          </div>
          <div className="overflow-y-auto px-4 py-3.5 flex-1">{children}</div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogRoot>
  );
}

/** What a short dialog says. It is read out with the title when the dialog opens, as a description in its head is. */
export function DialogText({ children }: { children: ReactNode }) {
  return <DialogPrimitive.Description className="text-13 text-dim leading-relaxed whitespace-pre-wrap">{children}</DialogPrimitive.Description>;
}

/** The buttons at the end of a dialog, the last thing in it. They stay in view where it is longer than the screen. */
export function DialogActions({ children }: { children: ReactNode }) {
  return (
    <div className="sticky -bottom-3.5 z-10 -mx-4 -mb-3.5 flex flex-wrap items-center justify-end gap-2 touch:gap-y-[12px] border-t border-border bg-panel px-4 pt-3 pb-3.5">
      {children}
    </div>
  );
}
