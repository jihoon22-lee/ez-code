import { useEffect, useId, useMemo, useState } from "react";
import { X } from "lucide-react";
import { bandLayout, dateTicks, linearScale, niceTicks, stackBuckets } from "./chart-math";
import { seriesColor, type ChartSeries } from "./series";
import { useElementWidth } from "./use-width";

export interface ChartBucket {
  key: string;
  /** Short axis label (e.g. 3. 14.). */
  label: string;
  /** Tooltip / table label (e.g. 2026년 3월 14일 (토)). */
  longLabel: string;
  current?: boolean;
}

interface Props {
  buckets: ChartBucket[];
  /** Bottom-to-top stacking order. */
  series: ChartSeries[];
  values: Record<string, number>[];
  hidden?: Set<string>;
  plotHeight?: number;
  format: (v: number) => string;
  /** Per-series values in the tooltip (defaults to `format`). */
  formatPart?: (v: number) => string;
  formatAxis: (v: number) => string;
  totalLabel: string;
  ariaLabel: string;
  /** Whole units only (token counts): no tick step below 1. */
  integer?: boolean;
  /** Dim while a query change is loading (keeps the previous frame). */
  stale?: boolean;
}

const GAP = 2;
const RADIUS = 4;
const TOP = 10;
const X_AXIS = 26;

function roundedTop(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.max(0, Math.min(r, w / 2, h));
  return `M${x},${y + h}V${y + rr}Q${x},${y} ${x + rr},${y}H${x + w - rr}Q${x + w},${y} ${x + w},${y + rr}V${y + h}Z`;
}

/**
 * How a bucket became active. A mouse hover is transient; a tap or click
 * pins the bucket until another tap, a tap outside, the close button or
 * Esc; keyboard focus keeps it until focus leaves.
 */
type Source = "hover" | "pin" | "keyboard";

/** An axis label centred on its bar, kept inside the plot at either edge. */
function edgeLabel(center: number, text: string, plotWidth: number): { x: number; textAnchor: "start" | "middle" | "end" } {
  const half = text.length * 3.3;
  if (center + half > plotWidth + 2) return { x: plotWidth + 2, textAnchor: "end" };
  if (center - half < -2) return { x: -2, textAnchor: "start" };
  return { x: center, textAnchor: "middle" };
}

/** Wide bars for short ranges, so seven days do not look like a sparse comb. */
export function maxBarFor(count: number): number {
  return count <= 15 ? 56 : 24;
}

/**
 * Stacked columns per time bucket. Each column's full-height slot is the hover,
 * tap and focus target; arrow keys move between buckets. A visually hidden
 * table carries every value for screen readers.
 */
export function StackedBarChart({ buckets, series, values, hidden, plotHeight = 220, format, formatPart = format, formatAxis, totalLabel, ariaLabel, integer, stale }: Props) {
  const [ref, width] = useElementWidth<HTMLDivElement>();
  const [active, setActive] = useState<number | null>(null);
  const [source, setSource] = useState<Source>("hover");
  const summaryId = useId();
  const shown = useMemo(() => series.filter((s) => !hidden?.has(s.key)), [series, hidden]);
  const { segments, max } = useMemo(() => stackBuckets(values, shown.map((s) => s.key)), [values, shown]);
  const ticks = niceTicks(max, plotHeight < 160 ? 3 : 4, integer ? 1 : 0);
  const domain = ticks[ticks.length - 1];
  const tickLabels = ticks.map(formatAxis);
  const left = Math.max(28, Math.max(...tickLabels.map((t) => t.length)) * 6.8 + 12);
  const plotWidth = Math.max(0, width - left - 4);
  const { step, bands } = bandLayout(buckets.length, plotWidth, maxBarFor(buckets.length));
  const y = linearScale(domain, TOP + plotHeight, TOP);
  const dates = dateTicks(buckets.length, plotWidth, buckets.findIndex((b) => b.current));
  const height = TOP + plotHeight + X_AXIS;
  const byKey = new Map(series.map((s) => [s.key, s]));
  const totals = useMemo(() => values.map((v) => shown.reduce((sum, s) => sum + (v?.[s.key] ?? 0), 0)), [values, shown]);

  // A pinned bucket stays until a tap lands outside the chart.
  useEffect(() => {
    if (active === null || source !== "pin") return;
    const away = (e: PointerEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setActive(null);
    };
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [active, source, ref]);

  // The data changed under a pinned bucket (new range): drop it.
  useEffect(() => {
    setActive((a) => (a !== null && a >= buckets.length ? null : a));
  }, [buckets.length]);

  const move = (e: React.KeyboardEvent) => {
    if (buckets.length === 0) return;
    const last = buckets.length - 1;
    const cur = active ?? last;
    const next = e.key === "ArrowLeft" ? Math.max(0, cur - 1) : e.key === "ArrowRight" ? Math.min(last, cur + 1) : e.key === "Home" ? 0 : e.key === "End" ? last : null;
    if (next === null) {
      if (e.key === "Escape") setActive(null);
      return;
    }
    e.preventDefault();
    setSource("keyboard");
    setActive(next);
  };

  const hover = (i: number, e: React.PointerEvent) => {
    // Touch has no hover: a tap is handled by the click.
    if (e.pointerType === "touch" || source !== "hover" && active !== null) return;
    setSource("hover");
    setActive(i);
  };
  const pin = (i: number) => {
    if (source === "pin" && active === i) {
      setActive(null);
      setSource("hover");
      return;
    }
    setSource("pin");
    setActive(i);
  };

  const activeTotal = active !== null ? (totals[active] ?? 0) : 0;
  const tipLeft = active !== null && bands[active] ? left + bands[active].slot + step / 2 : 0;
  const peak = totals.reduce((best, v, i) => (v > (totals[best] ?? -1) ? i : best), 0);
  const summary =
    buckets.length > 0
      ? `${buckets.length}개 구간, 합계 ${format(totals.reduce((a, b) => a + b, 0))}, 가장 많은 구간 ${buckets[peak]?.longLabel ?? ""} ${format(totals[peak] ?? 0)}. 화살표 키로 구간별 값을 들을 수 있습니다.`
      : "";

  return (
    <div
      ref={ref}
      className={`relative w-full select-none transition-opacity ${stale ? "opacity-55" : ""}`}
    >
      {width > 0 && (
        <svg
          width={width}
          height={height}
          role="group"
          aria-label={ariaLabel}
          aria-describedby={summaryId}
          tabIndex={0}
          onKeyDown={move}
          onFocus={(e) => {
            // Focus from a pointer click is not keyboard focus.
            if (e.target.matches(":focus-visible")) {
              setSource("keyboard");
              setActive((a) => a ?? buckets.length - 1);
            }
          }}
          onBlur={() => {
            if (source === "keyboard") setActive(null);
          }}
          onPointerLeave={(e) => {
            if (e.pointerType !== "touch" && source === "hover") setActive(null);
          }}
          className="block touch-manipulation focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-solid focus-visible:outline-accent rounded-md"
        >
          {ticks.map((t, i) => (
            <g key={t}>
              <line x1={left} x2={left + plotWidth} y1={y(t)} y2={y(t)} stroke={i === 0 ? "var(--chart-axis)" : "var(--chart-grid)"} strokeWidth={1} shapeRendering="crispEdges" />
              <text x={left - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-faint text-12 tabular-nums">
                {tickLabels[i]}
              </text>
            </g>
          ))}
          {bands.map((band, i) => {
            const stack = segments[i] ?? [];
            const empty = stack.length === 0;
            return (
              <g key={buckets[i].key} transform={`translate(${left},0)`}>
                {active === i && <rect x={band.slot + 1} y={TOP} width={Math.max(0, step - 2)} height={plotHeight} rx={4} className="fill-panel3" opacity={source === "pin" ? 1 : 0.75} />}
                {empty ? (
                  <rect x={band.x + band.width / 2 - 1.5} y={TOP + plotHeight - 3} width={3} height={2} rx={1} fill="var(--chart-axis)" />
                ) : (
                  stack.map((seg, j) => {
                    const top = y(seg.y1);
                    const bottom = y(seg.y0) - (j > 0 ? GAP : 0);
                    const h = bottom - top;
                    if (h < 0.75) return null;
                    const fill = seriesColor(byKey.get(seg.key)?.slot ?? -1);
                    return j === stack.length - 1 ? (
                      <path key={seg.key} d={roundedTop(band.x, top, band.width, h, RADIUS)} fill={fill} />
                    ) : (
                      <rect key={seg.key} x={band.x} y={top} width={band.width} height={h} fill={fill} />
                    );
                  })
                )}
                {dates.has(i) ? (
                  <text
                    data-date-tick={buckets[i].key}
                    {...edgeLabel(band.slot + step / 2, buckets[i].label, plotWidth)}
                    y={TOP + plotHeight + 17}
                    className={`text-12 tabular-nums ${buckets[i].current ? "fill-text font-semibold" : "fill-faint"}`}
                  >
                    {buckets[i].label}
                  </text>
                ) : null}
                <rect
                  data-bucket={buckets[i].key}
                  x={band.slot}
                  y={0}
                  width={step}
                  height={height}
                  fill="transparent"
                  className="cursor-pointer"
                  onPointerEnter={(e) => hover(i, e)}
                  onPointerMove={(e) => hover(i, e)}
                  onClick={() => pin(i)}
                />
              </g>
            );
          })}
        </svg>
      )}
      {active !== null && buckets[active] && (
        <div
          role={source === "pin" ? "dialog" : "presentation"}
          aria-label={source === "pin" ? buckets[active].longLabel : undefined}
          data-chart-tooltip={source}
          className={`absolute top-0 z-10 min-w-[180px] max-w-[260px] rounded-lg border border-border2 bg-panel px-3 py-2 shadow-lg ${source === "pin" ? "pointer-events-auto" : "pointer-events-none"}`}
          style={{
            left: Math.min(Math.max(0, tipLeft + 14 + 240 > width ? tipLeft - 14 - 240 : tipLeft + 14), Math.max(0, width - 240)),
          }}
        >
          <div className="flex items-start justify-between gap-2">
            <div className="text-12 text-dim">{buckets[active].longLabel}</div>
            {source === "pin" && (
              <button
                type="button"
                aria-label="닫기"
                onClick={() => {
                  setActive(null);
                  setSource("hover");
                }}
                className="touch-hit -mr-1.5 -mt-0.5 inline-flex size-24px shrink-0 items-center justify-center rounded text-faint hover:bg-panel2 hover:text-text cursor-pointer"
              >
                <X size={12} />
              </button>
            )}
          </div>
          <div className="mt-0.5 flex items-baseline justify-between gap-3">
            <span className="text-16 font-semibold text-text">{format(activeTotal)}</span>
            <span className="text-12 text-faint">{totalLabel}</span>
          </div>
          {shown.length > 1 && activeTotal > 0 && (
            <ul className="mt-1.5 space-y-0.5 border-t border-border pt-1.5">
              {[...shown].reverse().map((s) => {
                const v = values[active]?.[s.key] ?? 0;
                if (!(v > 0)) return null;
                return (
                  <li key={s.key} className="flex items-center gap-2 text-12">
                    <span aria-hidden className="h-[3px] w-2.5 shrink-0 rounded-full" style={{ background: seriesColor(s.slot) }} />
                    <span className="min-w-0 flex-1 truncate text-dim">{s.label}</span>
                    <span className="font-medium tabular-nums text-text">{formatPart(v)}</span>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
      <span id={summaryId} className="sr-only">
        {summary}
      </span>
      {/* Announce only keyboard moves; mouse movement would flood the region. */}
      <span className="sr-only" aria-live="polite">
        {source === "keyboard" && active !== null && buckets[active] ? `${buckets[active].longLabel} ${totalLabel} ${format(activeTotal)}` : ""}
      </span>
      <table className="sr-only">
        <caption>{ariaLabel}</caption>
        <thead>
          <tr>
            <th scope="col">기간</th>
            {shown.map((s) => (
              <th key={s.key} scope="col">
                {s.label}
              </th>
            ))}
            <th scope="col">{totalLabel}</th>
          </tr>
        </thead>
        <tbody>
          {buckets.map((b, i) => (
            <tr key={b.key}>
              <th scope="row">{b.longLabel}</th>
              {shown.map((s) => (
                <td key={s.key}>{format(values[i]?.[s.key] ?? 0)}</td>
              ))}
              <td>{format(totals[i] ?? 0)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Legend that toggles series; identity is the swatch beside text-coloured labels. */
export function ChartLegend({
  series,
  hidden,
  onToggle,
  totals,
  format,
}: {
  series: ChartSeries[];
  hidden: Set<string>;
  onToggle: (key: string) => void;
  totals?: Map<string, number>;
  format?: (v: number) => string;
}) {
  return (
    <ul className="flex flex-wrap items-center gap-x-1 gap-y-1 touch:gap-y-[12px]" aria-label="범례 (눌러서 계열 숨기기·보이기)">
      {series.map((s) => {
        const off = hidden.has(s.key);
        return (
          <li key={s.key}>
            <button
              type="button"
              aria-pressed={!off}
              onClick={() => onToggle(s.key)}
              title={off ? `${s.label} 보이기` : `${s.label} 숨기기`}
              className={`touch-hit inline-flex h-24px touch:h-32px max-w-[240px] items-center gap-1.5 rounded-md px-2 text-12 transition-colors cursor-pointer hover:bg-panel2 ${off ? "text-faint" : "text-dim hover:text-text"}`}
            >
              <span
                aria-hidden
                className="h-2.5 w-2.5 shrink-0 rounded-[3px]"
                style={off ? { boxShadow: `inset 0 0 0 1.5px ${seriesColor(s.slot)}` } : { background: seriesColor(s.slot) }}
              />
              <span className={`truncate ${off ? "line-through decoration-faint/60" : ""}`}>{s.label}</span>
              {totals && format && <span className="tabular-nums text-faint">{format(totals.get(s.key) ?? 0)}</span>}
            </button>
          </li>
        );
      })}
    </ul>
  );
}
