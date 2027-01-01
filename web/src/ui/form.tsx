import type { ReactNode } from "react";
import { cn } from "../lib/utils";

/** A control with its name above it. */
export function Field({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  return (
    <label className={cn("block min-w-0 space-y-1", className)}>
      <span className="text-12 font-medium text-dim">{label}</span>
      {children}
    </label>
  );
}

/** One of a few answers, in a `role="radiogroup"`. */
export function Choice({ checked, onClick, disabled, children }: { checked: boolean; onClick: () => void; disabled?: boolean; children: ReactNode }) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={checked}
      disabled={disabled}
      onClick={onClick}
      className={cn(
        "h-24px cursor-pointer rounded-md border px-2.5 text-12 font-medium transition-colors max-md:h-32px pointer-coarse:h-32px",
        checked ? "border-accent/60 bg-accent/15 text-text" : "border-border bg-panel2 text-dim hover:text-text",
      )}
    >
      {children}
    </button>
  );
}

/** A text of several lines. */
export function TextArea({ className, ...props }: React.TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return (
    <textarea
      {...props}
      className={cn(
        "w-full resize-y rounded-md border border-border bg-bg px-2.5 py-2 text-13 leading-relaxed text-text outline-none placeholder:text-faint focus:border-accent",
        className,
      )}
    />
  );
}

const intoView = (node: HTMLElement | null) => node?.scrollIntoView({ block: "nearest" });

/** Why something cannot be done, in the form it was asked for. It comes into view: the end of a long form is behind its buttons (DialogActions). */
export function FormError({ children }: { children: ReactNode }) {
  if (!children) return null;
  return (
    <p ref={intoView} role="alert" className="scroll-mb-20 rounded-md border border-danger/35 bg-danger/10 px-2.5 py-2 text-12 text-danger break-words">
      {children}
    </p>
  );
}
