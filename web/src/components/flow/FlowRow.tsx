// One part of a flow: how it stands, a line of words and what can be done.
import type { ReactNode } from "react";
import { Circle, CircleAlert, CircleCheck, CircleX, LoaderCircle, type LucideIcon } from "lucide-react";
import { cn } from "../../lib/utils";
import { Button } from "../../ui/primitives";
import type { Mark } from "./flow-words";

const LOOK: Record<Mark, { icon: LucideIcon; tone: string }> = {
  none: { icon: Circle, tone: "text-faint" },
  run: { icon: LoaderCircle, tone: "text-status-running animate-spin motion-reduce:animate-none" },
  ok: { icon: CircleCheck, tone: "text-success" },
  bad: { icon: CircleX, tone: "text-danger" },
  look: { icon: CircleAlert, tone: "text-status-input" },
};

/** The words beside it say the same. */
export function MarkIcon({ mark, size = 14, className }: { mark: Mark; size?: number; className?: string }) {
  const { icon: Icon, tone } = LOOK[mark];
  return <Icon size={size} aria-hidden data-mark={mark} className={cn("shrink-0", tone, className)} />;
}

/** `list` has the whole width below the words and the actions. */
export function FlowRow({ name, mark, actions, list, children }: { name: string; mark: Mark; actions?: ReactNode; list?: ReactNode; children: ReactNode }) {
  return (
    <li data-flow-row={name} tabIndex={-1} className="flex gap-2.5 border-t border-border px-3 py-2.5 text-[12.5px] first:border-t-0 data-found:rounded-lg data-found:ring-2 data-found:ring-accent">
      <MarkIcon mark={mark} className="mt-[3px]" />
      <div className="flex min-w-0 flex-1 flex-wrap items-start justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-1 basis-56 gap-2.5">
          <span className="w-7 shrink-0 font-medium text-text">{name}</span>
          <div className="min-w-0 flex-1 space-y-1 break-words break-keep text-dim">{children}</div>
        </div>
        {actions && <div className="-my-0.5 ml-auto flex flex-wrap items-center justify-end gap-1.5">{actions}</div>}
        {list && <div className="basis-full pl-9.5 text-dim">{list}</div>}
      </div>
    </li>
  );
}

/** The next step of a part. `primary` for the one that takes the whole flow on. */
export function StepButton({ primary, size = "xs", ...props }: React.ComponentProps<typeof Button> & { primary?: boolean }) {
  return (
    <Button
      size={size}
      variant={primary ? "primary" : "secondary"}
      className="touch-hit"
      // The focus comes here by itself after the step before, maybe with Enter still held down.
      onKeyDown={(e) => e.repeat && e.preventDefault()}
      {...props}
    />
  );
}
