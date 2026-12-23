// The small parts the sections of an open task and its texts are made of.
import { useId, type ReactNode } from "react";
import { cn } from "../../lib/utils";
import { Button } from "../../ui/primitives";

export function Section({ title, extra, children }: { title: string; extra?: ReactNode; children: ReactNode }) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="space-y-2">
      <div className="flex items-center gap-2 min-h-6">
        <h3 id={id} className="text-[12.5px] font-semibold text-dim">
          {title}
        </h3>
        {extra}
      </div>
      {children}
    </section>
  );
}

/** Why something was not saved, and what can be done. Pressing a button leaves the focus in the field it is about. */
export function Trouble({
  text,
  action,
  onAction,
  other,
  onOther,
  quiet = false,
}: {
  text: string;
  action?: string;
  onAction?: () => void;
  other?: string;
  onOther?: () => void;
  /** Nothing went wrong: it only waits for the user. */
  quiet?: boolean;
}) {
  const button = (label: string | undefined, run: (() => void) | undefined) =>
    label && (
      <Button size="xs" className="touch-hit" onMouseDown={(e) => e.preventDefault()} onClick={run}>
        {label}
      </Button>
    );
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5 text-[12.5px]">
      <span role={quiet ? undefined : "alert"} className={cn("min-w-0 break-words", quiet ? "text-dim" : "text-danger")}>
        {text}
      </span>
      {button(action, onAction)}
      {button(other, onOther)}
    </div>
  );
}
