import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode, SelectHTMLAttributes } from "react";
import { cn } from "../lib/utils";

type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
/** The three heights of the design scale in px (theme.css). The other names are of before it. */
type ButtonSize = "24" | "32" | "36" | "xs" | "sm" | "md";

export function Button({
  variant = "secondary",
  size = "sm",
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
        size === "xs" && "h-6 px-2 text-[12px]",
        size === "sm" && "h-8 px-2.5 text-[12.5px]",
        size === "md" && "h-9 px-3.5 text-[13px]",
        variant === "primary" && "bg-accent text-accent-fg hover:opacity-90 border border-transparent",
        variant === "secondary" && "bg-panel2 text-text hover:bg-panel3 border border-border",
        variant === "ghost" && "bg-transparent text-dim hover:text-text hover:bg-panel2 border border-transparent",
        variant === "danger" && "bg-danger/15 text-danger hover:bg-danger/25 border border-danger/35",
        className,
      )}
    />
  );
}

export function IconButton({
  active,
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { active?: boolean }) {
  const hasHidden = typeof className === "string" && /(?:^|\s)hidden(?:\s|$)/.test(className);
  return (
    <button
      type={props.type ?? "button"}
      {...props}
      className={cn(
        !hasHidden && "inline-flex",
        "touch-hit items-center justify-center rounded-md h-8 w-8 text-dim hover:text-text hover:bg-panel2 transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed shrink-0",
        active && "bg-panel2 text-text border border-border",
        className,
      )}
    />
  );
}

/** `size` "32" is the height of the design scale, as a Button has it; the other one is of before it. */
export function Input({ size, className, ...props }: Omit<InputHTMLAttributes<HTMLInputElement>, "size"> & { size?: "32" }) {
  return (
    <input
      {...props}
      className={cn(
        "w-full px-2.5 rounded-md bg-bg border border-border text-text placeholder:text-faint focus:border-accent outline-none transition-colors",
        size ? "h-32px text-13" : "h-8 text-[13px]",
        className,
      )}
    />
  );
}

export function Select({ size, className, ...props }: Omit<SelectHTMLAttributes<HTMLSelectElement>, "size"> & { size?: "32" }) {
  return (
    <select
      {...props}
      className={cn(
        "px-2 rounded-md bg-bg border border-border text-text focus:border-accent outline-none cursor-pointer",
        size ? "h-32px text-13" : "h-8 text-[12.5px]",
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
        "inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[12px] font-medium border border-border bg-panel2 text-dim leading-none whitespace-nowrap shrink-0",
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
        "inline-flex items-center justify-center min-w-[18px] h-[17px] px-1.5 rounded-full text-[12px] font-mono font-medium tabular-nums leading-none shrink-0",
        COUNT_TONES[tone],
        className,
      )}
    >
      {count}
    </span>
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
        <span className="text-[13px] font-medium text-text">{label}</span>
        {description && <span className="text-[12px] text-dim mt-0.5 break-keep [overflow-wrap:anywhere]">{description}</span>}
      </span>
      <button
        type="button"
        role="switch"
        aria-label={label}
        aria-checked={checked}
        disabled={disabled}
        onClick={() => onChange(!checked)}
        className={cn(
          "relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-60 mt-0.5",
          checked ? "bg-accent border-accent" : "bg-panel3 border-border2",
        )}
      >
        <span
          className={cn(
            "inline-block h-3.5 w-3.5 rounded-full bg-white transition-transform",
            checked ? "translate-x-4" : "translate-x-0.5",
          )}
        />
      </button>
    </label>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex items-center px-1.5 py-0.5 rounded border border-border bg-panel2 text-[12px] font-mono text-dim">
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
      <div className="text-[14px] font-semibold text-text">{title}</div>
      {description && <p className="text-[12.5px] text-dim max-w-sm">{description}</p>}
      {action && <div className="mt-2">{action}</div>}
    </div>
  );
}
