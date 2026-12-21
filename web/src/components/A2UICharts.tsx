import { useState } from "react";
import { niceTicks } from "../ui/charts/chart-math";

const PALETTE = [
  "var(--color-accent)",
  "var(--color-success)",
  "var(--color-violet)",
  "var(--color-warning)",
  "var(--color-cyan)",
  "var(--color-danger)",
];

function fmtVal(n: number): string {
  if (Math.abs(n) >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (Math.abs(n) >= 10_000) return `${(n / 1_000).toFixed(1)}k`;
  return Number.isInteger(n) ? String(n) : n.toFixed(1);
}

export function BarChartBlock({ label, points }: { label: string; points: { label: string; value: number }[] }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const maxVal = Math.max(1, ...points.map((p) => p.value));
  const ticks = niceTicks(maxVal, 3, 0);
  const domain = Math.max(1, ticks[ticks.length - 1] ?? maxVal);
  const w = 480;
  const h = 176;
  const left = 42;
  const right = 12;
  const top = 14;
  const bottom = 32;
  const plotW = w - left - right;
  const plotH = h - top - bottom;
  const slot = plotW / Math.max(1, points.length);
  const barW = Math.min(44, Math.max(10, slot * 0.62));

  return (
    <div data-a2ui-chart="bar" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="font-semibold text-text">{label}</span>
        {hovered !== null && points[hovered] && (
          <span className="font-mono text-accent tabular-nums">
            {points[hovered].label}: {fmtVal(points[hovered].value)}
          </span>
        )}
      </div>
      <div className="w-full overflow-x-auto">
        <svg viewBox={`0 0 ${w} ${h}`} className="w-full max-w-full h-auto block" role="img" aria-label={label}>
          {ticks.map((t, i) => {
            const y = top + plotH - (t / domain) * plotH;
            return (
              <g key={t}>
                <line x1={left} x2={w - right} y1={y} y2={y} stroke={i === 0 ? "var(--color-border2)" : "var(--color-border)"} strokeWidth={1} />
                <text x={left - 6} y={y + 4} textAnchor="end" className="fill-faint text-[12px] font-mono">
                  {fmtVal(t)}
                </text>
              </g>
            );
          })}
          {points.map((pt, idx) => {
            const barH = Math.max(2, (pt.value / domain) * plotH);
            const x = left + idx * slot + (slot - barW) / 2;
            const y = top + plotH - barH;
            const active = hovered === idx;
            const short = pt.label.length > 10 ? `${pt.label.slice(0, 9)}…` : pt.label;
            return (
              <g
                key={`${pt.label}:${idx}`}
                onMouseEnter={() => setHovered(idx)}
                onMouseLeave={() => setHovered(null)}
                className="cursor-pointer"
              >
                <rect
                  x={x}
                  y={y}
                  width={barW}
                  height={barH}
                  rx={3}
                  fill={PALETTE[idx % PALETTE.length]}
                  opacity={hovered === null || active ? 1 : 0.45}
                />
                <text x={x + barW / 2} y={h - 10} textAnchor="middle" className="fill-dim text-[12px]">
                  {short}
                </text>
              </g>
            );
          })}
        </svg>
      </div>
    </div>
  );
}

export function LineChartBlock({ label, points }: { label: string; points: { label: string; value: number }[] }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const maxVal = Math.max(1, ...points.map((p) => p.value));
  const ticks = niceTicks(maxVal, 3, 0);
  const domain = Math.max(1, ticks[ticks.length - 1] ?? maxVal);
  const w = 480;
  const h = 176;
  const left = 42;
  const right = 18;
  const top = 16;
  const bottom = 32;
  const plotW = w - left - right;
  const plotH = h - top - bottom;

  const coords = points.map((pt, i) => ({
    x: left + (points.length === 1 ? plotW / 2 : (i * plotW) / (points.length - 1)),
    y: top + plotH - (pt.value / domain) * plotH,
    pt,
  }));
  const linePath = coords.map((c, i) => `${i === 0 ? "M" : "L"}${c.x.toFixed(1)},${c.y.toFixed(1)}`).join(" ");
  const areaPath = coords.length > 0
    ? `${linePath} L${coords[coords.length - 1].x.toFixed(1)},${(top + plotH).toFixed(1)} L${coords[0].x.toFixed(1)},${(top + plotH).toFixed(1)} Z`
    : "";
  const stride = Math.max(1, Math.ceil(points.length / 6));

  return (
    <div data-a2ui-chart="line" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
      <div className="flex items-center justify-between gap-2 text-[12px]">
        <span className="font-semibold text-text">{label}</span>
        {hovered !== null && points[hovered] && (
          <span className="font-mono text-accent tabular-nums">
            {points[hovered].label}: {fmtVal(points[hovered].value)}
          </span>
        )}
      </div>
      <div className="w-full overflow-x-auto">
        <svg viewBox={`0 0 ${w} ${h}`} className="w-full max-w-full h-auto block" role="img" aria-label={label}>
          {ticks.map((t, i) => {
            const y = top + plotH - (t / domain) * plotH;
            return (
              <g key={t}>
                <line x1={left} x2={w - right} y1={y} y2={y} stroke={i === 0 ? "var(--color-border2)" : "var(--color-border)"} strokeWidth={1} />
                <text x={left - 6} y={y + 4} textAnchor="end" className="fill-faint text-[12px] font-mono">
                  {fmtVal(t)}
                </text>
              </g>
            );
          })}
          {areaPath && <path d={areaPath} fill="var(--color-accent)" opacity={0.14} />}
          {linePath && <path d={linePath} fill="none" stroke="var(--color-accent)" strokeWidth={2.2} strokeLinejoin="round" strokeLinecap="round" />}
          {coords.map((c, idx) => {
            const showLabel = idx % stride === 0 || idx === coords.length - 1;
            const short = c.pt.label.length > 9 ? `${c.pt.label.slice(0, 8)}…` : c.pt.label;
            return (
              <g
                key={`${c.pt.label}:${idx}`}
                onMouseEnter={() => setHovered(idx)}
                onMouseLeave={() => setHovered(null)}
                className="cursor-pointer"
              >
                <circle
                  cx={c.x}
                  cy={c.y}
                  r={hovered === idx ? 5.5 : 3.5}
                  fill="var(--color-accent)"
                  stroke="var(--color-panel)"
                  strokeWidth={2}
                />
                {showLabel && (
                  <text x={c.x} y={h - 10} textAnchor="middle" className="fill-dim text-[12px]">
                    {short}
                  </text>
                )}
              </g>
            );
          })}
        </svg>
      </div>
    </div>
  );
}

export function PieChartBlock({ label, points }: { label: string; points: { label: string; value: number }[] }) {
  const [hovered, setHovered] = useState<number | null>(null);
  const total = points.reduce((sum, p) => sum + p.value, 0);
  const cx = 74;
  const cy = 74;
  const r = 56;
  const innerR = 32;

  let angle = -Math.PI / 2;
  const slices = points.map((pt, idx) => {
    const share = total > 0 ? pt.value / total : 0;
    const sweep = share * Math.PI * 2;
    const start = angle;
    const end = angle + sweep;
    angle = end;
    const largeArc = sweep > Math.PI ? 1 : 0;
    const x1 = cx + r * Math.cos(start);
    const y1 = cy + r * Math.sin(start);
    const x2 = cx + r * Math.cos(end);
    const y2 = cy + r * Math.sin(end);
    const ix1 = cx + innerR * Math.cos(end);
    const iy1 = cy + innerR * Math.sin(end);
    const ix2 = cx + innerR * Math.cos(start);
    const iy2 = cy + innerR * Math.sin(start);
    const fullCircle = share >= 0.9999;
    const d = fullCircle
      ? ""
      : `M${x1.toFixed(2)},${y1.toFixed(2)} A${r},${r} 0 ${largeArc} 1 ${x2.toFixed(2)},${y2.toFixed(2)} L${ix1.toFixed(2)},${iy1.toFixed(2)} A${innerR},${innerR} 0 ${largeArc} 0 ${ix2.toFixed(2)},${iy2.toFixed(2)} Z`;
    return { pt, share, d, fullCircle, color: PALETTE[idx % PALETTE.length] };
  });

  const active = hovered !== null ? slices[hovered] : null;

  return (
    <div data-a2ui-chart="pie" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
      <div className="text-[12px] font-semibold text-text">{label}</div>
      <div className="flex flex-col sm:flex-row items-center gap-4">
        <svg viewBox="0 0 148 148" className="w-[148px] h-[148px] shrink-0" role="img" aria-label={label}>
          {slices.map((s, idx) =>
            s.fullCircle ? (
              <circle
                key={`${s.pt.label}:${idx}`}
                cx={cx}
                cy={cy}
                r={(r + innerR) / 2}
                fill="none"
                stroke={s.color}
                strokeWidth={r - innerR}
              />
            ) : (
              <path
                key={`${s.pt.label}:${idx}`}
                d={s.d}
                fill={s.color}
                opacity={hovered === null || hovered === idx ? 1 : 0.45}
                className="cursor-pointer transition-opacity"
                onMouseEnter={() => setHovered(idx)}
                onMouseLeave={() => setHovered(null)}
              />
            ),
          )}
          <text x={cx} y={cy - 2} textAnchor="middle" className="fill-text text-[12px] font-bold font-mono">
            {active ? `${(active.share * 100).toFixed(0)}%` : fmtVal(total)}
          </text>
          <text x={cx} y={cy + 14} textAnchor="middle" className="fill-faint text-[12px]">
            {active ? (active.pt.label.length > 7 ? `${active.pt.label.slice(0, 6)}…` : active.pt.label) : "합계"}
          </text>
        </svg>
        <div className="flex-1 w-full space-y-1.5 text-[12px]">
          {slices.map((s, idx) => (
            <div
              key={`${s.pt.label}:${idx}`}
              onMouseEnter={() => setHovered(idx)}
              onMouseLeave={() => setHovered(null)}
              className="flex items-center justify-between gap-2 rounded px-1.5 py-0.5 hover:bg-panel2 cursor-default"
            >
              <span className="inline-flex items-center gap-1.5 min-w-0">
                <span className="h-2.5 w-2.5 rounded-full shrink-0" style={{ backgroundColor: s.color }} />
                <span className="text-text truncate">{s.pt.label}</span>
              </span>
              <span className="font-mono text-dim tabular-nums shrink-0">
                {fmtVal(s.pt.value)} ({(s.share * 100).toFixed(1)}%)
              </span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

export function SeriesChartBlock({
  label,
  labels,
  series,
  unit,
}: {
  label: string;
  labels: string[];
  series: { label: string; values: number[] }[];
  unit?: string;
}) {
  const [hoveredCol, setHoveredCol] = useState<number | null>(null);
  const allVals = series.flatMap((s) => s.values);
  const maxVal = Math.max(1, ...allVals);
  const ticks = niceTicks(maxVal, 3, 0);
  const domain = Math.max(1, ticks[ticks.length - 1] ?? maxVal);
  const w = 480;
  const h = 184;
  const left = 44;
  const right = 18;
  const top = 16;
  const bottom = 32;
  const plotW = w - left - right;
  const plotH = h - top - bottom;
  const stride = Math.max(1, Math.ceil(labels.length / 6));

  const xAt = (i: number) => left + (labels.length === 1 ? plotW / 2 : (i * plotW) / (labels.length - 1));
  const yAt = (v: number) => top + plotH - (v / domain) * plotH;

  return (
    <div data-a2ui-chart="series" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
        <span className="font-semibold text-text">{label}</span>
        <div className="flex flex-wrap items-center gap-2 text-dim">
          {series.map((s, si) => (
            <span key={s.label} className="inline-flex items-center gap-1">
              <span className="h-2 w-2 rounded-full" style={{ backgroundColor: PALETTE[si % PALETTE.length] }} />
              <span>{s.label}</span>
              {hoveredCol !== null && (
                <span className="font-mono text-text tabular-nums">
                  {fmtVal(s.values[hoveredCol] ?? 0)}
                  {unit ? ` ${unit}` : ""}
                </span>
              )}
            </span>
          ))}
          {hoveredCol === null && unit && <span className="font-mono text-faint">{unit}</span>}
        </div>
      </div>
      <div className="w-full overflow-x-auto">
        <svg viewBox={`0 0 ${w} ${h}`} className="w-full max-w-full h-auto block" role="img" aria-label={label}>
          {ticks.map((t, i) => {
            const y = yAt(t);
            return (
              <g key={t}>
                <line x1={left} x2={w - right} y1={y} y2={y} stroke={i === 0 ? "var(--color-border2)" : "var(--color-border)"} strokeWidth={1} />
                <text x={left - 6} y={y + 4} textAnchor="end" className="fill-faint text-[12px] font-mono">
                  {fmtVal(t)}
                </text>
              </g>
            );
          })}
          {hoveredCol !== null && (
            <line x1={xAt(hoveredCol)} x2={xAt(hoveredCol)} y1={top} y2={top + plotH} stroke="var(--color-accent)" strokeDasharray="3 3" strokeWidth={1} />
          )}
          {series.map((s, si) => {
            const color = PALETTE[si % PALETTE.length];
            const path = s.values.map((v, i) => `${i === 0 ? "M" : "L"}${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`).join(" ");
            return (
              <g key={s.label}>
                <path d={path} fill="none" stroke={color} strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
                {s.values.map((v, i) => (
                  <circle
                    key={i}
                    cx={xAt(i)}
                    cy={yAt(v)}
                    r={hoveredCol === i ? 4.5 : 2.8}
                    fill={color}
                    stroke="var(--color-panel)"
                    strokeWidth={1.5}
                  />
                ))}
              </g>
            );
          })}
          {labels.map((lbl, idx) => {
            const x = xAt(idx);
            const show = idx % stride === 0 || idx === labels.length - 1;
            const short = lbl.length > 9 ? `${lbl.slice(0, 8)}…` : lbl;
            const slotW = plotW / Math.max(1, labels.length);
            return (
              <g key={`${lbl}:${idx}`}>
                {show && (
                  <text x={x} y={h - 10} textAnchor="middle" className="fill-dim text-[12px]">
                    {short}
                  </text>
                )}
                <rect
                  x={x - slotW / 2}
                  y={top}
                  width={slotW}
                  height={plotH}
                  fill="transparent"
                  className="cursor-pointer"
                  onMouseEnter={() => setHoveredCol(idx)}
                  onMouseLeave={() => setHoveredCol(null)}
                />
              </g>
            );
          })}
        </svg>
      </div>
    </div>
  );
}

export function ComparisonBlock({ label, points }: { label: string; points: { label: string; value: number }[] }) {
  const maxVal = Math.max(1, ...points.map((p) => p.value));
  const total = points.reduce((s, p) => s + p.value, 0);
  return (
    <div data-a2ui-chart="comparison" className="rounded-md bg-panel2/40 border border-border p-2.5 space-y-2">
      <div className="text-[12px] font-semibold text-text">{label}</div>
      <div className="space-y-2">
        {points.map((pt, i) => {
          const pct = Math.min(100, Math.max(2, (pt.value / maxVal) * 100));
          const share = total > 0 ? ((pt.value / total) * 100).toFixed(1) : "0";
          return (
            <div key={`${pt.label}:${i}`} className="space-y-1">
              <div className="flex justify-between gap-2 text-[12px]">
                <span className="text-text truncate">{pt.label}</span>
                <span className="font-mono text-dim tabular-nums shrink-0">
                  {fmtVal(pt.value)} <span className="text-faint">({share}%)</span>
                </span>
              </div>
              <div className="h-2 rounded-full bg-panel3 overflow-hidden">
                <div className="h-full rounded-full" style={{ width: `${pct}%`, backgroundColor: PALETTE[i % PALETTE.length] }} />
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
