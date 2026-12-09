import { seriesColor } from "./series";

export interface RankedItem {
  key: string;
  label: string;
  value: number;
  /** Secondary detail shown under the label (e.g. "세션 4 · 턴 21"). */
  detail?: string;
  /** Exact value for the tooltip/accessible name. */
  exact: string;
  /** Colour slot when the bar names the same entity as the stacked chart. */
  slot?: number;
  /** Full name when `label` is shortened. */
  title?: string;
}

/** Share label: one decimal under 10 %, "<0.1%" for a non-zero sliver. */
export function shareText(share: number): string {
  if (share > 0 && share < 0.001) return "<0.1%";
  return `${(share * 100).toFixed(share < 0.1 ? 1 : 0)}%`;
}

/** Bar length in % of the track: clamped to [0, 100], a visible sliver when > 0. */
export function barPercent(value: number, max: number): number {
  if (!(value > 0) || !(max > 0)) return 0;
  return Math.min(100, Math.max(1.5, (value / max) * 100));
}

/**
 * The rows to draw (the first `limit` items, then the rest folded into
 * "기타") and the scale. The scale is the largest drawn row: the folded row
 * can exceed every single item.
 */
export function rankedLayout(items: RankedItem[], limit: number): { rows: RankedItem[]; total: number; max: number } {
  const total = items.reduce((s, i) => s + i.value, 0);
  const shown = items.slice(0, limit);
  const rest = items.slice(limit);
  const rows: RankedItem[] =
    rest.length > 0 ? [...shown, { key: "__rest__", label: `기타 ${rest.length}개`, value: rest.reduce((s, i) => s + i.value, 0), exact: "", slot: -1 }] : shown;
  return { rows, total, max: Math.max(0, ...rows.map((i) => i.value)) };
}

/**
 * Ranked horizontal bars, largest first, one baseline: compares parts more
 * exactly than a pie. The value and share sit at the bar's end.
 */
export function RankedBars({
  items,
  format,
  emptyText,
  limit = 6,
  ariaLabel,
}: {
  items: RankedItem[];
  format: (v: number) => string;
  emptyText: string;
  limit?: number;
  ariaLabel: string;
}) {
  const { rows, total, max } = rankedLayout(items, limit);
  if (items.length === 0 || total <= 0) {
    return <p className="py-6 text-center text-[12px] text-faint">{emptyText}</p>;
  }
  return (
    <ol className="space-y-2.5" aria-label={ariaLabel}>
      {rows.map((item) => {
        const share = item.value / total;
        const exact = item.exact || format(item.value);
        return (
          <li key={item.key} title={`${item.title ?? item.label}: ${exact} (${shareText(share)})`} className="group">
            <div className="flex items-baseline justify-between gap-3 text-[12px]">
              <span className="min-w-0 truncate text-text">
                {item.label}
                {"detail" in item && item.detail && <span className="ml-1.5 text-[11px] text-faint">{item.detail}</span>}
              </span>
              <span className="shrink-0 tabular-nums">
                <span className="font-medium text-text">{format(item.value)}</span>
                <span className="ml-1.5 inline-block w-[42px] text-right text-faint">{shareText(share)}</span>
              </span>
            </div>
            <div className="mt-1 h-1.5 rounded-full bg-panel2" aria-hidden>
              <div
                className="h-full rounded-full"
                style={{
                  width: `${barPercent(item.value, max)}%`,
                  background: item.slot !== undefined ? seriesColor(item.slot) : "var(--chart-neutral)",
                }}
              />
            </div>
          </li>
        );
      })}
    </ol>
  );
}
