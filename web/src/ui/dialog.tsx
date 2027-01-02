import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import { createContext, useContext, useState, type ReactElement, type ReactNode } from "react";
import { cn } from "../lib/utils";
import { keepsMovedFocus } from "./action-menu";
import { useCover } from "./covers";

/**
 * A report that stays until closed is drawn above an open dialog. Pressing
 * it is not a press outside the dialog: the dialog and what was typed in it
 * stay.
 */
export function keepOpenForToast(e: Event) {
  const target = e.target;
  if (target instanceof Element && target.closest("[data-toast-host]")) e.preventDefault();
}

/**
 * What has the focus, to give it back when a dialog closes. The entry of a
 * menu is gone by then: for one, it is the button that opened the menu.
 */
export function focused(): HTMLElement | null {
  if (typeof document === "undefined") return null;
  let at = document.activeElement;
  for (let menu = at?.closest("[role='menu']"); menu; menu = at?.closest("[role='menu']")) {
    at = document.querySelector(`[aria-controls="${CSS.escape(menu.id)}"]`);
  }
  return at instanceof HTMLElement && at !== document.body ? at : null;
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

/** What had the focus before the first of several dialogs, each of which opens the next one in its place. */
export const BeforeDialogs = createContext<HTMLElement | null>(null);

export function Modal({
  open,
  onOpenChange,
  title,
  trigger,
  description,
  children,
  className,
  returnFocus = (was) => was,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  trigger?: ReactElement;
  description?: string;
  children: ReactNode;
  className?: string;
  /** Where the focus goes when the dialog closes. `was`: what had it before, if that is still there. */
  returnFocus?: (was: HTMLElement | null) => HTMLElement | null;
}) {
  // Radix gives the focus back to a trigger only, and most dialogs have none.
  // This is read while rendering: a field with autoFocus takes the focus before
  // any effect runs.
  const [was, setWas] = useState<{ open: boolean; focus: HTMLElement | null }>({ open: false, focus: null });
  if (was.open !== open) setWas({ open, focus: open ? focused() : was.focus });
  const first = useContext(BeforeDialogs);
  return (
    <DialogRoot open={open} onOpenChange={onOpenChange}>
      {trigger && <DialogPrimitive.Trigger asChild>{trigger}</DialogPrimitive.Trigger>}
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          onInteractOutside={keepOpenForToast}
          onCloseAutoFocus={(e) => {
            if (keepsMovedFocus(document.activeElement, document.body, null)) return e.preventDefault();
            const to = returnFocus([was.focus, first].find((el) => el?.isConnected) ?? null);
            if (!to) return;
            e.preventDefault();
            // Not into view: a conversation may have gone on behind the dialog.
            to.focus({ preventScroll: true });
          }}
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
