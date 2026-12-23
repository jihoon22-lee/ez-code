import { Gauge } from "lucide-react";
import { useMemo, useState } from "react";
import {
  formatDurationShort,
  formatLatencyMs,
  formatTokPerSec,
  preferredTokPerSec,
  type PerformanceMetrics,
} from "../../lib/performance";
import type { UsageSummary } from "../../lib/usage-api";
import { bucketLabel, change, daysBetween, modelLabel, previousComparable, shortModel } from "../../lib/usage-model";
import { cn } from "../../lib/utils";

type CompareBy = "model" | "provider" | "provider_model";
type TrendMetric = "tokPerSec" | "ttft";

function ToggleGroup<T extends string>({
  label,
  value,
  onChange,
  options,
}: {
  label: string;
  value: T;
  onChange: (next: T) => void;
  options: { id: T; label: string }[];
}) {
  return (
    <div role="group" aria-label={label} className="inline-flex shrink-0 items-center rounded-lg border border-border bg-bg p-0.5">
      {options.map((opt) => {
        const active = opt.id === value;
        return (
          <button
            key={opt.id}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(opt.id)}
            className={cn(
              "h-7 whitespace-nowrap rounded-md px-2.5 text-[12px] font-medium transition-colors cursor-pointer",
              active ? "bg-panel2 text-text shadow-xs ring-1 ring-border2" : "text-dim hover:text-text",
            )}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}

function PerfDelta({ value, label, invert }: { value: number | null; label: string; invert?: boolean }) {
  if (value === null) return null;
  const flat = Math.abs(value) < 0.005;
  const up = value > 0;
  const good = invert ? !up : up;
  return (
    <span
      className={cn("inline-flex items-center gap-0.5 text-[12px] tabular-nums", flat ? "text-faint" : good ? "text-success" : "text-dim")}
      title={`${label} 대비`}
    >
      <span aria-hidden>{flat ? "■" : up ? "▲" : "▼"}</span>
      <span>{flat ? "변화 없음" : `${Math.abs(value * 100) >= 100 ? Math.round(Math.abs(value * 100)) : Math.abs(value * 100).toFixed(1)}%`}</span>
    </span>
  );
}

function PerfTile({
  label,
  value,
  title,
  sub,
  delta,
  deltaLabel,
  invertDelta,
  bar,
}: {
  label: string;
  value: string;
  title?: string;
  sub?: string;
  delta?: number | null;
  deltaLabel: string;
  invertDelta?: boolean;
  bar?: { modelPct: number; toolPct: number };
}) {
  return (
    <div data-perf-kpi={label} className="min-w-0 rounded-xl border border-border bg-panel px-3 py-2.5 sm:px-4 sm:py-3.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[12px] text-dim">{label}</span>
        <PerfDelta value={delta ?? null} label={deltaLabel} invert={invertDelta} />
      </div>
      <div className="mt-1 truncate text-[19px] font-semibold leading-tight tracking-tight text-text tabular-nums sm:text-[22px]" title={title}>
        {value}
      </div>
      {bar && (
        <div className="mt-1.5 flex h-1.5 w-full overflow-hidden rounded-full bg-panel3" aria-hidden>
          <div className="bg-accent" style={{ width: `${bar.modelPct}%` }} />
          <div className="bg-cyan" style={{ width: `${bar.toolPct}%` }} />
        </div>
      )}
      {sub && <div className="mt-1 truncate text-[12px] text-faint">{sub}</div>}
    </div>
  );
}

function TrendBars({
  points,
  metric,
  ariaLabel,
}: {
  points: { key: string; label: string; longLabel: string; value: number | null; estimated?: boolean; turns: number }[];
  metric: TrendMetric;
  ariaLabel: string;
}) {
  const [hovered, setHovered] = useState<number | null>(null);
  const valid = points.filter((p) => p.value !== null && p.value > 0);
  if (valid.length === 0) {
    return (
      <div className="flex h-[170px] items-center justify-center text-[12.5px] text-faint">
        {metric === "ttft"
          ? "이 기간에 실시간으로 측정된 TTFT 기록이 없습니다."
          : "이 기간에 속도를 계산할 수 있는 응답 기록이 없습니다."}
      </div>
    );
  }
  const maxVal = Math.max(...valid.map((p) => p.value as number));
  const active = hovered !== null ? points[hovered] : valid[valid.length - 1];
  const formatVal = (v: number | null, estimated?: boolean) =>
    metric === "ttft" ? formatLatencyMs(v) : formatTokPerSec(v, Boolean(estimated));

  return (
    <div className="space-y-2" aria-label={ariaLabel}>
      <div className="flex items-center justify-between gap-2 text-[12px] text-dim tabular-nums">
        <span className="truncate">{active ? active.longLabel : ""}</span>
        <span className="font-mono text-text shrink-0">
          {active ? formatVal(active.value, active.estimated) : "—"}
          {active && active.turns > 0 ? <span className="text-faint"> · {active.turns}턴</span> : null}
        </span>
      </div>
      <div className="flex h-[132px] items-end gap-1 rounded-lg bg-panel2/40 border border-border/60 px-2 pt-3 pb-1.5">
        {points.map((pt, idx) => {
          const pct = pt.value !== null && maxVal > 0 ? Math.max(6, Math.round((pt.value / maxVal) * 100)) : 0;
          const isSelected = hovered === idx;
          return (
            <button
              key={pt.key}
              type="button"
              onMouseEnter={() => setHovered(idx)}
              onFocus={() => setHovered(idx)}
              onMouseLeave={() => setHovered(null)}
              onBlur={() => setHovered(null)}
              aria-label={`${pt.longLabel}: ${formatVal(pt.value, pt.estimated)}`}
              title={`${pt.longLabel}: ${formatVal(pt.value, pt.estimated)} (${pt.turns}턴)`}
              className="group relative flex h-full flex-1 items-end justify-center cursor-pointer outline-none"
            >
              {pct > 0 ? (
                <span
                  className={cn(
                    "w-full max-w-[26px] rounded-t transition-opacity",
                    metric === "ttft" ? "bg-warning/80" : pt.estimated ? "bg-accent/55" : "bg-accent",
                    isSelected ? "opacity-100 ring-1 ring-text/40" : "opacity-85 group-hover:opacity-100",
                  )}
                  style={{ height: `${pct}%` }}
                />
              ) : (
                <span className="h-[2px] w-full max-w-[26px] rounded bg-border/60" />
              )}
            </button>
          );
        })}
      </div>
      <div className="flex items-center justify-between text-[12px] text-faint tabular-nums">
        <span>{points[0]?.label ?? ""}</span>
        {points.length > 2 && <span>{points[Math.floor(points.length / 2)]?.label ?? ""}</span>}
        <span>{points[points.length - 1]?.label ?? ""}</span>
      </div>
    </div>
  );
}

export function PerformanceSection({ summary }: { summary: UsageSummary }) {
  const [selected, setCompareBy] = useState<CompareBy>(summary.breakdowns.provider_model ? "provider_model" : "model");
  const compareBy = selected === "provider_model" && !summary.breakdowns.provider_model ? "model" : selected;
  const [trendMetric, setTrendMetric] = useState<TrendMetric>("tokPerSec");

  const perf: PerformanceMetrics | undefined = summary.totals.performance;
  const prevPerf: PerformanceMetrics | undefined = summary.previous.performance;
  const comparable = previousComparable(summary);
  const days = daysBetween(summary.range.from, summary.range.to);
  const deltaLabel = `이전 ${days}일`;

  const tps = preferredTokPerSec(perf);
  const prevTps = preferredTokPerSec(prevPerf);
  const totalDur = perf?.totalDurationMs ?? 0;
  const modelDur = perf?.modelDurationMs ?? 0;
  const toolDur = perf?.toolDurationMs ?? 0;
  const modelPct = totalDur > 0 ? Math.round((modelDur / totalDur) * 100) : 0;
  const toolPct = totalDur > 0 ? Math.max(0, 100 - modelPct) : 0;

  const comparedRows = useMemo(() => {
    const raw = summary.breakdowns[compareBy] ?? [];
    return raw
      .map((g) => {
        const speed = preferredTokPerSec(g.performance);
        return {
          key: g.key,
          label: compareBy === "model" ? shortModel(g.key, 30) : g.label,
          title: compareBy === "model" && g.key ? modelLabel(g.key) : g.label,
          speed,
          ttftMs: g.performance?.p50TtftMs ?? g.performance?.avgTtftMs,
          avgTtftMs: g.performance?.avgTtftMs,
          ttfaMs: g.performance?.avgTtfaMs,
          liveTurns: g.performance?.liveTurns ?? 0,
          timedTurns: g.performance?.timedTurns ?? 0,
          turns: g.turns,
        };
      })
      .filter((r) => r.speed !== null || r.ttftMs !== undefined)
      .sort((a, b) => (b.speed?.value ?? -1) - (a.speed?.value ?? -1) || a.key.localeCompare(b.key));
  }, [summary, compareBy]);

  const maxSpeed = useMemo(
    () => comparedRows.reduce((m, r) => Math.max(m, r.speed?.value ?? 0), 0),
    [comparedRows],
  );

  const trendPoints = useMemo(() => {
    const unit = summary.range.bucket;
    return summary.buckets.map((b) => {
      const bp = b.performance;
      const speed = preferredTokPerSec(bp);
      const val =
        trendMetric === "ttft"
          ? (bp?.p50TtftMs ?? bp?.avgTtftMs ?? null)
          : (speed?.value ?? null);
      return {
        key: b.key,
        label: bucketLabel(b.key, unit),
        longLabel: bucketLabel(b.key, unit, true),
        value: val,
        estimated: trendMetric === "tokPerSec" ? speed?.estimated : false,
        turns: trendMetric === "ttft" ? (bp?.liveTurns ?? 0) : (bp?.timedTurns ?? 0),
      };
    });
  }, [summary, trendMetric]);

  if (!perf || ((perf.timedTurns ?? 0) === 0 && (perf.liveTurns ?? 0) === 0)) {
    return null;
  }

  return (
    <section data-usage-performance className="space-y-4" aria-label="성능 지표">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Gauge size={15} className="text-accent shrink-0" />
          <h2 className="text-[15px] font-semibold text-text">성능 지표</h2>
          <span className="text-[12px] text-faint">
            {(perf.liveTurns ?? 0) > 0
              ? `실측 ${perf.liveTurns}턴 · 전체 측정 ${perf.timedTurns ?? 0}턴`
              : `과거 기록 추정 ${perf.timedTurns ?? 0}턴 (TTFT는 실시간 스트림부터 측정)`}
          </span>
        </div>
      </div>

      <div className="grid grid-cols-2 gap-2 sm:gap-3 lg:grid-cols-4">
        <PerfTile
          label="TTFT (첫 토큰)"
          value={perf.p50TtftMs !== undefined ? formatLatencyMs(perf.p50TtftMs) : "N/A"}
          title={perf.avgTtftMs !== undefined ? `중앙값 ${formatLatencyMs(perf.p50TtftMs)} · 평균 ${formatLatencyMs(perf.avgTtftMs)}` : "실시간 스트림에서 관찰된 응답이 없습니다"}
          sub={
            perf.avgTtftMs !== undefined
              ? `중앙값 · 평균 ${formatLatencyMs(perf.avgTtftMs)}`
              : "실시간 응답부터 측정"
          }
          delta={change(perf.p50TtftMs ?? null, prevPerf?.p50TtftMs ?? null, comparable)}
          deltaLabel={deltaLabel}
          invertDelta
        />
        <PerfTile
          label="TTFA (첫 답변)"
          value={perf.avgTtfaMs !== undefined ? formatLatencyMs(perf.avgTtfaMs) : "N/A"}
          title="추론 모델에서 실제 답변 텍스트가 처음 도착하기까지의 평균 시간"
          sub={perf.avgTtfaMs !== undefined ? "추론 포함 첫 본문 평균" : "실시간 본문 응답부터 측정"}
          delta={change(perf.avgTtfaMs ?? null, prevPerf?.avgTtfaMs ?? null, comparable)}
          deltaLabel={deltaLabel}
          invertDelta
        />
        <PerfTile
          label={tps?.estimated ? "생성 속도 (추정)" : "순수 생성 속도"}
          value={tps ? formatTokPerSec(tps.value, tps.estimated) : "—"}
          title={
            tps?.estimated
              ? "과거 기록 기반: (출력+추론) ÷ (완료-생성-도구시간)"
              : "실측 기반: (출력+추론) ÷ (완료-첫토큰-도구시간)"
          }
          sub={
            !tps?.estimated && perf.estTokPerSec !== undefined
              ? `TTFT·도구 제외 · 전체 추정 ${formatTokPerSec(perf.estTokPerSec, true)}`
              : tps?.estimated
                ? "모델 시간 기준 (도구 제외)"
                : "TTFT·도구 시간 제외"
          }
          delta={change(tps?.value ?? null, prevTps?.value ?? null, comparable)}
          deltaLabel={deltaLabel}
        />
        <PerfTile
          label="시간 분해 (모델 / 도구)"
          value={totalDur > 0 ? `${modelPct}% / ${toolPct}%` : "—"}
          title={totalDur > 0 ? `총 ${formatDurationShort(totalDur)} = 모델 ${formatDurationShort(modelDur)} + 도구 ${formatDurationShort(toolDur)}` : undefined}
          sub={totalDur > 0 ? `모델 ${formatDurationShort(modelDur)} · 도구 ${formatDurationShort(toolDur)}` : "소요 시간 기록 없음"}
          deltaLabel={deltaLabel}
          bar={totalDur > 0 ? { modelPct, toolPct } : undefined}
        />
      </div>

      <div className="grid gap-4 md:grid-cols-2">
        <div className="rounded-xl border border-border bg-panel p-3 sm:p-4">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-[14px] font-semibold text-text">속도 비교</h3>
              <p className="mt-0.5 text-[12px] text-faint">생성 속도(tok/s) 및 TTFT</p>
            </div>
            <ToggleGroup
              label="성능 비교 기준"
              value={compareBy}
              onChange={setCompareBy}
              options={[
                { id: "model" as const, label: "모델" },
                { id: "provider" as const, label: "Provider" },
                ...(summary.breakdowns.provider_model ? [{ id: "provider_model" as const, label: "조합" }] : []),
              ]}
            />
          </div>
          {comparedRows.length === 0 ? (
            <p className="py-8 text-center text-[12.5px] text-faint">비교할 속도 데이터가 없습니다.</p>
          ) : (
            <ul className="space-y-2.5">
              {comparedRows.slice(0, 8).map((row) => {
                const barPct = row.speed && maxSpeed > 0 ? Math.max(4, Math.round((row.speed.value / maxSpeed) * 100)) : 0;
                return (
                  <li key={row.key} className="space-y-1">
                    <div className="flex items-baseline justify-between gap-2 text-[12.5px]">
                      <div className="flex min-w-0 items-center gap-1.5">
                        <span className="truncate font-medium text-text" title={row.title}>
                          {row.label}
                        </span>
                        {row.speed && (
                          <span
                            className={cn(
                              "shrink-0 rounded px-1 py-0.25 text-[12px]",
                              row.speed.estimated ? "bg-panel3 text-faint" : "bg-success/15 text-success",
                            )}
                          >
                            {row.speed.estimated ? "추정" : "실측"}
                          </span>
                        )}
                      </div>
                      <span className="shrink-0 font-mono text-[12px] tabular-nums text-text">
                        {row.speed ? formatTokPerSec(row.speed.value, row.speed.estimated) : "—"}
                      </span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-panel3" aria-hidden>
                      <div
                        className={cn("h-full rounded-full", row.speed?.estimated ? "bg-accent/60" : "bg-accent")}
                        style={{ width: `${barPct}%` }}
                      />
                    </div>
                    <div className="flex items-center justify-between gap-2 text-[12px] text-faint tabular-nums">
                      <span>
                        TTFT {row.ttftMs !== undefined ? formatLatencyMs(row.ttftMs) : "N/A"}
                        {row.ttfaMs !== undefined ? ` · TTFA ${formatLatencyMs(row.ttfaMs)}` : ""}
                      </span>
                      <span>
                        {row.liveTurns > 0 ? `실측 ${row.liveTurns} / ` : ""}전체 {row.turns}턴
                      </span>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>

        <div className="rounded-xl border border-border bg-panel p-3 sm:p-4">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-[14px] font-semibold text-text">성능 추이</h3>
              <p className="mt-0.5 text-[12px] text-faint">기간별 평균 생성 속도 및 TTFT 중앙값</p>
            </div>
            <ToggleGroup
              label="성능 추이 지표"
              value={trendMetric}
              onChange={setTrendMetric}
              options={[
                { id: "tokPerSec" as const, label: "tok/s" },
                { id: "ttft" as const, label: "TTFT" },
              ]}
            />
          </div>
          <TrendBars points={trendPoints} metric={trendMetric} ariaLabel="기간별 성능 추이 차트" />
        </div>
      </div>
    </section>
  );
}
