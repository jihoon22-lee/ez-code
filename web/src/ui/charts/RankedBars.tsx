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
  const total = items.reduce((s, i) => s + i.value, 0);
  const shown = items.slice(0, limit);
  const rest = items.slice(limit);
  const max = Math.max(1, ...shown.map((i) => i.value));
  if (items.length === 0 || total <= 0) {
    return <p className="py-6 text-center text-[12px] text-faint">{emptyText}</p>;
  }
  const rows = rest.length > 0 ? [...shown, { key: "__rest__", label: `기타 ${rest.length}개`, value: rest.reduce((s, i) => s + i.value, 0), exact: "", slot: -1 }] : shown;
  return (
    <ol className="space-y-2.5" aria-label={ariaLabel}>
      {rows.map((item) => {
        const share = item.value / total;
        const exact = item.exact || format(item.value);
        return (
          <li key={item.key} title={`${item.label}: ${exact} (${(share * 100).toFixed(1)}%)`} className="group">
            <div className="flex items-baseline justify-between gap-3 text-[12px]">
              <span className="min-w-0 truncate text-text">
                {item.label}
                {"detail" in item && item.detail && <span className="ml-1.5 text-[11px] text-faint">{item.detail}</span>}
              </span>
              <span className="shrink-0 tabular-nums">
                <span className="font-medium text-text">{format(item.value)}</span>
                <span className="ml-1.5 inline-block w-[42px] text-right text-faint">{(share * 100).toFixed(share < 0.1 ? 1 : 0)}%</span>
              </span>
            </div>
            <div className="mt-1 h-1.5 rounded-full bg-panel2" aria-hidden>
              <div
                className="h-full rounded-full"
                style={{
                  width: `${Math.max(item.value > 0 ? 1.5 : 0, (item.value / max) * 100)}%`,
                  background: item.slot !== undefined ? seriesColor(item.slot) : "var(--series-1)",
                }}
              />
            </div>
          </li>
        );
      })}
    </ol>
  );
}
