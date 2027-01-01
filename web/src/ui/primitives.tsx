import type { ButtonHTMLAttributes, ComponentPropsWithRef, ReactNode, SelectHTMLAttributes } from "react";
import { cn } from "../lib/utils";

type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
/** The three heights of the design scale in px (theme.css). */
type ButtonSize = "24" | "32" | "36";

export function Button({
  variant = "secondary",
  size = "32",
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: ButtonVariant;
  size?: ButtonSize;
}) {
  const hasHidden = typeof className === "string" && /(?:^|\s)hidden(?:\s|$)/.test(className);
  return (
    <button
      type={props.type ?? "button"}
      {...props}
      className={cn(
        !hasHidden && "inline-flex",
        "items-center justify-center gap-1.5 rounded-md font-medium whitespace-nowrap select-none transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed",
        size === "24" && "h-24px px-2 text-12",
        size === "32" && "h-32px px-3 text-13",
        size === "36" && "h-36px px-4 text-14",
        variant === "primary" && "bg-accent text-accent-fg hover:opacity-90 border border-transparent",
        variant === "secondary" && "bg-panel2 text-text hover:bg-panel3 border border-border",
        variant === "ghost" && "bg-transparent text-dim hover:text-text hover:bg-panel2 border border-transparent",
        variant === "danger" && "bg-danger/15 text-danger hover:bg-danger/25 border border-danger/35",
        className,
      )}
    />
  );
}

/** "24" inside a line, "32" on its own, "bar" in a bar of tools: 24px with a mouse, 32px on a phone or a touch screen. */
type IconButtonSize = "24" | "32" | "bar";

/** A control that is only an icon. Between two of them a phone needs a gap of 12px (20px at "24"), or their touch areas overlap. */
export function IconButton({
  active,
  size = "32",
  danger,
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  active?: boolean;
  size?: IconButtonSize;
  /** It deletes something: red under the pointer. */
  danger?: boolean;
}) {
  const hasHidden = typeof className === "string" && /(?:^|\s)hidden(?:\s|$)/.test(className);
  return (
    <button
      type={props.type ?? "button"}
      {...props}
      className={cn(
        !hasHidden && "inline-flex",
        "touch-hit items-center justify-center rounded-md transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed shrink-0",
        size === "24" && "size-24px",
        size === "32" && "size-32px",
        size === "bar" && "size-24px max-md:size-32px pointer-coarse:size-32px",
        active ? "bg-panel2 text-text border border-border" : "text-dim hover:bg-panel2",
        !active && (danger ? "hover:text-danger" : "hover:text-text"),
        className,
      )}
    />
  );
}

/** As high as a Button is when nothing is said. */
export function Input({ className, ...props }: Omit<ComponentPropsWithRef<"input">, "size">) {
  return (
    <input
      {...props}
      className={cn(
        "h-32px w-full px-2.5 rounded-md bg-bg border border-border text-13 text-text placeholder:text-faint focus:border-accent outline-none transition-colors",
        className,
      )}
    />
  );
}

/** "bar": in a bar of tools, as the IconButton of that size. */
export function Select({ size = "32", className, ...props }: Omit<SelectHTMLAttributes<HTMLSelectElement>, "size"> & { size?: "32" | "bar" }) {
  return (
    <select
      {...props}
      className={cn(
        "rounded-md bg-bg border border-border text-text focus:border-accent outline-none cursor-pointer",
        size === "32" && "h-32px px-2 text-13",
        size === "bar" && "h-24px px-1.5 text-12 max-md:h-32px max-md:text-13 pointer-coarse:h-32px pointer-coarse:text-13",
        className,
      )}
    />
  );
}

export function Badge({
  children,
  className,
  title,
}: {
  children: ReactNode;
  className?: string;
  title?: string;
}) {
  return (
    <span
      title={title}
      className={cn(
        "inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-12 font-medium border border-border bg-panel2 text-dim leading-none whitespace-nowrap shrink-0",
        className,
      )}
    >
      {children}
    </span>
  );
}

const COUNT_TONES = {
  input: "bg-status-input/20 text-status-input",
  running: "bg-status-running/20 text-status-running",
  neutral: "bg-panel3 text-dim",
} as const;

/** One pill style for every request/running count in the shell. */
export function CountBadge({
  count,
  tone = "neutral",
  title,
  className,
}: {
  count: number;
  tone?: keyof typeof COUNT_TONES;
  title?: string;
  className?: string;
}) {
  if (count <= 0) return null;
  return (
    <span
      title={title}
      className={cn(
        "inline-flex items-center justify-center min-w-[18px] h-[17px] px-1.5 rounded-full text-12 font-mono font-medium tabular-nums leading-none shrink-0",
        COUNT_TONES[tone],
        className,
      )}
    >
      {count}
    </span>
  );
}

/** What is switched on and off at once. Where the name stands beside it, a Switch carries both. */
export function SwitchButton({ checked, className, ...props }: Omit<ButtonHTMLAttributes<HTMLButtonElement>, "role" | "aria-checked" | "children"> & { checked: boolean }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      {...props}
      className={cn(
        "inline-flex h-[18px] w-[32px] shrink-0 items-center rounded-full border transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-60",
        checked ? "bg-accent border-accent" : "bg-panel3 border-border2",
        className,
      )}
    >
      <span className={cn("inline-block size-[12px] rounded-full bg-white transition-transform", checked ? "translate-x-[16px]" : "translate-x-[2px]")} />
    </button>
  );
}

export function Switch({
  checked,
  onChange,
  label,
  description,
  disabled,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label: string;
  description?: string;
  disabled?: boolean;
}) {
  return (
    <label className={cn("flex items-start justify-between gap-3 select-none", !disabled && "cursor-pointer")}>
      <span className="flex flex-col">
        <span className="text-13 font-medium text-text">{label}</span>
        {description && <span className="text-12 text-dim mt-0.5 break-keep [overflow-wrap:anywhere]">{description}</span>}
      </span>
      <SwitchButton checked={checked} aria-label={label} disabled={disabled} onClick={() => onChange(!checked)} className="mt-0.5" />
    </label>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex items-center px-1.5 py-0.5 rounded border border-border bg-panel2 text-12 font-mono text-dim">
      {children}
    </kbd>
  );
}

export function EmptyState({
  icon,
  title,
  description,
  action,
}: {
  icon: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center text-center px-6 py-12 gap-2.5 text-dim">
      <div className="w-10 h-10 rounded-lg bg-panel2 border border-border flex items-center justify-center text-faint">
        {icon}
      </div>
      <div className="text-14 font-semibold text-text">{title}</div>
      {description && <p className="text-13 text-dim max-w-sm">{description}</p>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  );
}
