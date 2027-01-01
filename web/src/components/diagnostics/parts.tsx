import type { ReactNode } from "react";
import { absoluteTime, timeAgo, timeUntil } from "../../lib/diagnostics";
import { cn } from "../../lib/utils";

/** A card with a heading; its accessible name is the region the live spec looks in. */
export function Section({
  title,
  label,
  badge,
  sub,
  actions,
  children,
  className,
}: {
  title: string;
  /** Accessible name when it differs from the title. */
  label?: string;
  badge?: ReactNode;
  sub?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section aria-label={label ?? title} className={cn("min-w-0 rounded-xl border border-border bg-panel p-3 sm:p-4", className)}>
      <div className={cn("flex flex-wrap items-start justify-between gap-x-4 gap-y-2", Boolean(children) && "mb-3")}>
        <div className="min-w-0">
          <h2 className="flex items-center gap-1.5 text-[14px] font-semibold text-text">
            {title}
            {badge}
          </h2>
          {sub && <p className="mt-0.5 text-[12px] text-faint break-keep">{sub}</p>}
        </div>
        {actions}
      </div>
      {children}
    </section>
  );
}

function Moment({ at, text, className }: { at: number; text: string; className?: string }) {
  if (!Number.isFinite(at) || at <= 0) return <span className={className}>—</span>;
  return (
    <time dateTime={new Date(at).toISOString()} title={absoluteTime(at)} className={cn("tabular-nums", className)}>
      {text}
    </time>
  );
}

/** A past time as "3분 전", the full time on hover. `now` is the Daemon's clock (see daemonNow). */
export function When({ at, now, className }: { at: number; now: number; className?: string }) {
  return <Moment at={at} text={timeAgo(at, now)} className={className} />;
}

/** A coming time as "4초 후", the full time on hover. */
export function Until({ at, now, className }: { at: number; now: number; className?: string }) {
  return <Moment at={at} text={timeUntil(at, now)} className={className} />;
}

/** One labelled value of a status list (`<dl>`). */
export function Field({ label, title, children, className }: { label: string; title?: string; children: ReactNode; className?: string }) {
  return (
    <div className={cn("flex min-w-0 items-baseline justify-between gap-3 py-1", className)}>
      <dt className="shrink-0 text-faint" title={title}>
        {label}
      </dt>
      <dd className="min-w-0 text-right text-text break-words">{children}</dd>
    </div>
  );
}

const LEVEL_TONE: Record<string, string> = {
  error: "text-danger bg-danger/12 border-danger/35",
  warn: "text-warning bg-warning/12 border-warning/35",
};

export function toneOfLevel(level: string): string {
  return LEVEL_TONE[level] ?? "text-dim bg-panel2 border-border";
}

export function toneOfLifecycle(lifecycle?: string): string {
  switch (lifecycle) {
    case "running":
      return "text-success bg-success/12 border-success/35";
    case "failed":
      return "text-danger bg-danger/12 border-danger/35";
    case "starting":
    case "restarting":
      return "text-status-running bg-status-running/12 border-status-running/35";
    default:
      return "text-dim bg-panel2 border-border";
  }
}
