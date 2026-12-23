import * as DialogPrimitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import type { ReactElement, ReactNode } from "react";
import { cn } from "../lib/utils";

/**
 * A report that stays until closed is drawn above an open dialog. Pressing
 * it is not a press outside the dialog: the dialog and what was typed in it
 * stay.
 */
export function keepOpenForToast(e: Event) {
  const target = e.target;
  if (target instanceof Element && target.closest("[data-toast-host]")) e.preventDefault();
}

export function Modal({
  open,
  onOpenChange,
  title,
  trigger,
  description,
  children,
  className,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  trigger?: ReactElement;
  description?: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      {trigger && <DialogPrimitive.Trigger asChild>{trigger}</DialogPrimitive.Trigger>}
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={description ? undefined : undefined}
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
              <DialogPrimitive.Title className="text-[14.5px] font-semibold text-text">
                {title}
              </DialogPrimitive.Title>
              {description && (
                <DialogPrimitive.Description className="text-[12px] text-dim mt-0.5">
                  {description}
                </DialogPrimitive.Description>
              )}
            </div>
            <DialogPrimitive.Close
              aria-label="닫기"
              className="touch-hit inline-flex items-center justify-center h-7 w-7 rounded-md text-dim hover:text-text hover:bg-panel2 cursor-pointer shrink-0"
            >
              <X size={15} />
            </DialogPrimitive.Close>
          </div>
          <div className="overflow-y-auto px-4 py-3.5 flex-1">{children}</div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

/** The buttons at the end of a dialog's form. They stay in view where the form is longer than the screen. */
export function DialogActions({ children }: { children: ReactNode }) {
  return (
    <div className="sticky -bottom-4 z-10 -mx-4 -mb-4 flex flex-wrap items-center justify-end gap-2 border-t border-border bg-panel px-4 pt-3 pb-3.5">
      {children}
    </div>
  );
}
