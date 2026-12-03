// Adapted from shadcn/ui's new-york dialog. MIT notice in README.md.
import type { ComponentProps, ReactNode } from "react";
import * as Primitive from "@radix-ui/react-dialog";
import { X } from "lucide-react";
export const Dialog = Primitive.Root;
export function DialogContent({
  title,
  children,
  titleAction,
  ...props
}: ComponentProps<typeof Primitive.Content> & { title: string; titleAction?: ReactNode }) {
  return (
    <Primitive.Portal>
      <Primitive.Overlay data-slot="dialog-overlay" className="overlay" />
      <Primitive.Content
        data-slot="dialog-content"
        aria-describedby={undefined}
        className="modal"
        {...props}
      >
        <div className="line">
          <Primitive.Title>{title}</Primitive.Title>
          {titleAction}
          <Primitive.Close
            data-slot="dialog-close"
            className="icon"
            aria-label="닫기"
          >
            <X size={18} />
          </Primitive.Close>
        </div>
        {children}
      </Primitive.Content>
    </Primitive.Portal>
  );
}
