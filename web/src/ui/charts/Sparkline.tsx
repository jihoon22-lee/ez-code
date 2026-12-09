import { useId } from "react";
import { linearScale } from "./chart-math";

/**
 * A small trend line (2px) with a 10% area wash and an end dot. Purely a
 * supplement: the caller always prints the numbers it summarises.
 */
export function Sparkline({ values, width = 120, height = 32, label }: { values: number[]; width?: number; height?: number; label: string }) {
  const id = useId();
  if (values.length === 0) return null;
  const max = Math.max(...values);
  const pad = 4;
  const x = (i: number) => pad + (values.length === 1 ? (width - 2 * pad) / 2 : (i * (width - 2 * pad)) / (values.length - 1));
  const y = linearScale(max, height - pad, pad);
  const points = values.map((v, i) => `${x(i).toFixed(1)},${y(v).toFixed(1)}`);
  const line = `M${points.join("L")}`;
  const area = `${line}L${x(values.length - 1).toFixed(1)},${height - pad}L${x(0).toFixed(1)},${height - pad}Z`;
  const last = values.length - 1;
  return (
    <svg width={width} height={height} role="img" aria-label={label} className="block overflow-visible">
      <title id={id}>{label}</title>
      <line x1={pad} x2={width - pad} y1={height - pad} y2={height - pad} stroke="var(--chart-axis)" strokeWidth={1} shapeRendering="crispEdges" />
      <path d={area} fill="var(--series-1)" opacity={0.12} />
      <path d={line} fill="none" stroke="var(--series-1)" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" />
      <circle cx={x(last)} cy={y(values[last])} r={3.5} fill="var(--series-1)" stroke="var(--panel)" strokeWidth={2} />
    </svg>
  );
}

/** A ratio against a limit; the fill turns warning/danger near the limit. */
export function Meter({ ratio, label }: { ratio: number; label: string }) {
  const clamped = Math.max(0, Math.min(1, ratio));
  const tone = ratio >= 0.9 ? "var(--red)" : ratio >= 0.7 ? "var(--yellow)" : "var(--series-1)";
  return (
    <div role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(clamped * 100)} className="h-1.5 w-full rounded-full" style={{ background: "color-mix(in srgb, var(--series-1) 16%, transparent)" }}>
      <div className="h-full rounded-full" style={{ width: `${Math.max(clamped > 0 ? 2 : 0, clamped * 100)}%`, background: tone }} />
    </div>
  );
}
