import { AlertTriangle, BarChart3, Download, MessageSquare, RefreshCw, X } from "lucide-react";
import { useEffect, useMemo, useState, type ReactNode } from "react";
import { api } from "../../lib/api";
import type { ProviderQuotaReport } from "../../lib/types";
import type { UsageDimension, UsagePair, UsageQuery, UsageSessionRow, UsageSummary } from "../../lib/usage-api";
import {
  autoBucket,
  browserZone,
  bucketLabel,
  cacheHitRate,
  change,
  costPartial,
  currentBucket,
  daysBetween,
  formatCost,
  formatPercent,
  hasCost,
  METRIC_LABEL,
  metricValue,
  modelLabel,
  perTurn,
  presetRange,
  previousComparable,
  RANGE_PRESETS,
  seriesPlan,
  shortModel,
  stableOrderFor,
  tableLines,
  toCSV,
  type RangePreset,
  type SortState,
  type UsageMetric,
} from "../../lib/usage-model";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { formatCompact, formatExact, isoDate, parseIsoDate } from "../../ui/charts/chart-math";
import { RankedBars } from "../../ui/charts/RankedBars";
import { ChartLegend, StackedBarChart } from "../../ui/charts/StackedBarChart";
import { Sparkline } from "../../ui/charts/Sparkline";
import { Button, EmptyState, IconButton } from "../../ui/primitives";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { useSessionTitle } from "../SessionRow";
import { useKeptScroll } from "../use-kept-scroll";
import { ProjectPicker, Segmented } from "./controls";
import { BudgetPricingSection } from "./BudgetPricingSection";
import { PerformanceSection } from "./PerformanceSection";
import { UsageExport } from "./UsageExport";
import { UsageSessionTable } from "./UsageSessionTable";
import { useUsageData } from "./use-usage-data";

const GROUPS: { id: Exclude<UsageDimension, "workspace">; label: string }[] = [
  { id: "project", label: "프로젝트" },
  { id: "model", label: "모델" },
  { id: "provider", label: "Provider" },
  { id: "provider_model", label: "조합" },
];

const BUCKET_NAME = { day: "일별", week: "주별", month: "월별" } as const;

/** The Daemon answers up to two years (731 days) per query. */
const MAX_DAYS = 731;

function shiftDate(iso: string, days: number): string {
  const d = parseIsoDate(iso);
  d.setDate(d.getDate() + days);
  return isoDate(d);
}

/** Keeps a custom range within MAX_DAYS by moving the other end. */
function clampRange(r: { from: string; to: string }, changed: "from" | "to"): { from: string; to: string } {
  if (r.from > r.to) return changed === "from" ? { from: r.from, to: r.from } : { from: r.to, to: r.to };
  if (daysBetween(r.from, r.to) <= MAX_DAYS) return r;
  return changed === "from" ? { from: r.from, to: shiftDate(r.from, MAX_DAYS - 1) } : { from: shiftDate(r.to, -(MAX_DAYS - 1)), to: r.to };
}

function formatMetric(metric: UsageMetric, v: number): string {
  return metric === "cost" ? formatCost(v) : formatCompact(v);
}

function formatMetricExact(metric: UsageMetric, v: number): string {
  return metric === "cost" ? formatCost(v) : `${formatExact(v)} 토큰`;
}

function rangeText(from: string, to: string): string {
  const f = new Date(`${from}T00:00:00`);
  const t = new Date(`${to}T00:00:00`);
  const sameYear = f.getFullYear() === t.getFullYear() && f.getFullYear() === new Date().getFullYear();
  const opts: Intl.DateTimeFormatOptions = sameYear ? { month: "long", day: "numeric" } : { year: "numeric", month: "long", day: "numeric" };
  if (from === to) return f.toLocaleDateString("ko-KR", { ...opts, weekday: "short" });
  return `${f.toLocaleDateString("ko-KR", opts)} – ${t.toLocaleDateString("ko-KR", opts)}`;
}

/** Change vs the previous period: relative (%) or, for rates, points (%p). */
function Delta({ value, label, points }: { value: number | null; label: string; points?: boolean }) {
  if (value === null) return null;
  const flat = Math.abs(value) < 0.005;
  const up = value > 0;
  return (
    <span className="inline-flex items-center gap-0.5 text-[12px] tabular-nums text-dim" title={`${label} 대비`}>
      <span aria-hidden className={cn("text-[12px]", flat ? "text-faint" : "text-dim")}>
        {flat ? "■" : up ? "▲" : "▼"}
      </span>
      <span>
        {flat ? "변화 없음" : `${Math.abs(value * 100) >= 100 ? Math.round(Math.abs(value * 100)) : Math.abs(value * 100).toFixed(1)}${points ? "%p" : "%"}`}
      </span>
      <span className="sr-only">{up ? "증가" : "감소"}</span>
    </span>
  );
}

function Tile({ label, value, title, sub, delta, deltaLabel, points, className, children }: {
  label: string;
  value: string;
  title?: string;
  sub?: ReactNode;
  delta?: number | null;
  deltaLabel: string;
  points?: boolean;
  className?: string;
  children?: ReactNode;
}) {
  return (
    <div data-kpi={label} className={cn("min-w-0 rounded-xl border border-border bg-panel px-3 py-2.5 sm:px-4 sm:py-3.5", className)}>
      <div className="flex items-center justify-between gap-2">
        <span className="text-[12px] text-dim">{label}</span>
        <Delta value={delta ?? null} label={deltaLabel} points={points} />
      </div>
      <div className="mt-1 flex items-end justify-between gap-3">
        <div className="min-w-0">
          <div data-kpi-value className="truncate text-[19px] font-semibold leading-tight tracking-tight text-text sm:text-[22px]" title={title}>
            {value}
          </div>
          {sub && <div className="mt-1 truncate text-[12px] text-faint">{sub}</div>}
        </div>
        {children}
      </div>
    </div>
  );
}

function Kpis({ summary, showCost }: { summary: UsageSummary; showCost: boolean }) {
  const t = summary.totals;
  const p = summary.previous;
  const comparable = previousComparable(summary);
  const days = daysBetween(summary.range.from, summary.range.to);
  const deltaLabel = `이전 ${days}일`;
  const hit = cacheHitRate(t);
  const prevHit = cacheHitRate(p);
  const avg = perTurn(t);
  // Columns follow the container, not the viewport: the sidebars change the
  // room. Narrow: 2 columns; medium: 4 (two filled rows); wide: one row.
  return (
    <div className="@container">
      <div className={cn("grid grid-cols-2 gap-2 sm:gap-3 @min-[640px]:grid-cols-4", showCost ? "@min-[1080px]:grid-cols-7" : "@min-[1080px]:grid-cols-6")}>
      <Tile
        label="총 토큰"
        value={formatCompact(t.total)}
        title={`${formatExact(t.total)} 토큰`}
        sub={`입력·출력·추론·캐시 합계`}
        delta={change(t.total, p.total, comparable)}
        deltaLabel={deltaLabel}
        className="col-span-2"
      >
        {summary.buckets.length > 1 && t.total > 0 && (
          <div className="shrink-0">
            <Sparkline values={summary.buckets.map((b) => b.total)} width={120} height={34} label={`${BUCKET_NAME[summary.range.bucket]} 총 토큰 추이`} />
          </div>
        )}
      </Tile>
      <Tile
        label="입력 / 출력"
        value={`${formatCompact(t.input)} / ${formatCompact(t.output)}`}
        title={`입력 ${formatExact(t.input)} · 출력 ${formatExact(t.output)}`}
        sub={`추론 ${formatCompact(t.reasoning)}`}
        delta={change(t.input + t.output, p.input + p.output, comparable)}
        deltaLabel={deltaLabel}
      />
      <Tile
        label="캐시 적중률"
        value={formatPercent(hit)}
        title="캐시 읽기 ÷ (입력 + 캐시 읽기)"
        sub={`읽기 ${formatCompact(t.cacheRead)} · 쓰기 ${formatCompact(t.cacheWrite)}`}
        delta={hit !== null && prevHit !== null && comparable ? hit - prevHit : null}
        deltaLabel={deltaLabel}
        points
      />
      <Tile
        label="세션 · 턴"
        className={showCost ? undefined : "@min-[640px]:col-span-2 @min-[1080px]:col-span-1"}
        value={`${t.sessions.toLocaleString("ko-KR")} · ${t.turns.toLocaleString("ko-KR")}`}
        title="턴: 토큰이나 비용을 보고한 모델 응답 수 (토큰이 없는 중단된 응답은 제외)"
        sub="서브에이전트 세션 포함"
        delta={change(t.turns, p.turns, comparable)}
        deltaLabel={deltaLabel}
      />
      <Tile
        label="턴당 평균"
        className={showCost ? undefined : "@min-[640px]:col-span-2 @min-[1080px]:col-span-1"}
        value={avg === null ? "—" : formatCompact(avg)}
        title={avg === null ? undefined : `${formatExact(avg)} 토큰`}
        sub="응답 1회의 토큰"
        delta={change(avg, perTurn(p), comparable)}
        deltaLabel={deltaLabel}
      />
      {showCost && (
        <Tile
          label="비용"
          value={formatCost(t.cost)}
          title={costPartial(t) ? `가격을 보고한 응답 ${t.pricedTurns}개 / 전체 ${t.turns}개의 합` : undefined}
          sub={costPartial(t) ? `응답 ${t.turns}개 중 ${t.pricedTurns}개만 가격 보고` : "Provider가 보고한 값"}
          delta={change(t.cost, p.cost, comparable)}
          deltaLabel={deltaLabel}
          className="col-span-2 @min-[1080px]:col-span-1"
        />
      )}
      </div>
    </div>
  );
}

function Coverage({ summary }: { summary: UsageSummary }) {
  const c = summary.coverage;
  const ratio = c.sessionsTotal > 0 ? c.sessionsIngested / c.sessionsTotal : 1;
  return (
    <div className="flex items-center gap-2 text-[12px] text-dim" role="status">
      <span className="relative h-1 w-16 overflow-hidden rounded-full bg-panel3" aria-hidden>
        <span className="absolute inset-y-0 left-0 rounded-full bg-accent" style={{ width: `${Math.round(ratio * 100)}%` }} />
      </span>
      <span className="tabular-nums">
        세션 {c.sessionsTotal.toLocaleString("ko-KR")}개 중 {c.sessionsIngested.toLocaleString("ko-KR")}개 집계됨
        {c.inProgress && <span className="text-faint"> · 집계 중…</span>}
        {(c.sessionsOffline ?? 0) > 0 && <span className="text-faint"> · 오프라인 {c.sessionsOffline}개 제외</span>}
        {(c.sessionsUnreadable ?? 0) > 0 && (
          <span className="text-faint" title="Native가 기록을 돌려주지 못한 세션입니다. 잠시 뒤 다시 읽습니다.">
            {" "}
            · 읽지 못한 세션 {c.sessionsUnreadable}개 제외
          </span>
        )}
      </span>
    </div>
  );
}

function Card({ title, sub, actions, footer, children, className }: { title: string; sub?: string; actions?: ReactNode; footer?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={cn("rounded-xl border border-border bg-panel p-3 sm:p-4", className)} aria-label={title}>
      <div className="mb-3 flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <div>
          <h2 className="text-[14px] font-semibold text-text">{title}</h2>
          {sub && <p className="mt-0.5 text-[12px] text-faint">{sub}</p>}
        </div>
        {actions}
      </div>
      {children}
      {footer && <div className="mt-3 border-t border-border pt-2">{footer}</div>}
    </section>
  );
}

/** The session whose usage alone is shown, in place of the Projects to choose. Pressed, all is shown again. */
function SessionFilter({ session, rows, onClear }: { session: string; rows: UsageSessionRow[]; onClear: () => void }) {
  const listed = useAppStore((s) => session in s.sessionsByKey);
  const title = useSessionTitle(session);
  const name = listed ? title : rows.find((r) => r.key === session)?.title || "목록에 없는 세션";
  return (
    <Button size="32" title="모든 사용량 보기" aria-label={`${name}의 사용량만 표시 중. 모든 사용량 보기`} onClick={onClear} className="max-w-full sm:max-w-[320px]">
      <MessageSquare size={13} className="shrink-0 text-faint" />
      <span className="truncate">{name}</span>
      <X size={13} className="shrink-0 text-dim" />
    </Button>
  );
}

export function UsageView() {
  const isDesktop = useIsDesktop();
  const of = useUI((s) => s.usageOf);
  const openUsage = useUI((s) => s.openUsage);
  const { session } = of;
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);
  const openSession = useUI((s) => s.openSession);
  const [quotas, setQuotas] = useState<{ providerId: string; providerName: string; reports: ProviderQuotaReport[] }[]>([]);
  const ompProviders = useMemo(
    () => providers.filter((p) => p.protocol === "omp-acp" && p.lifecycle === "running"),
    [providers],
  );
  useEffect(() => {
    if (!features.includes("provider-ux-v101") || ompProviders.length === 0) {
      setQuotas([]);
      return;
    }
    let alive = true;
    void Promise.all(
      ompProviders.map(async (p) => {
        try {
          const res = await api<{ supported: boolean; reports: ProviderQuotaReport[] }>(
            `/api/providers/${encodeURIComponent(p.id)}/quota`,
          );
          return { providerId: p.id, providerName: p.name || p.id, reports: res.reports ?? [] };
        } catch {
          return { providerId: p.id, providerName: p.name || p.id, reports: [] };
        }
      }),
    ).then((rows) => {
      if (alive) setQuotas(rows.filter((r) => r.reports.length > 0));
    });
    return () => {
      alive = false;
    };
  }, [features, ompProviders]);

  const [preset, setPreset] = useState<RangePreset>("30d");
  const [custom, setCustom] = useState(() => presetRange("30d", new Date()));
  const [selectedGroup, setGroup] = useState<Exclude<UsageDimension, "workspace">>("project");
  const supportsPairs = features.includes("usage-provider-model-v1");
  const groups = GROUPS.filter((g) => (g.id !== "provider_model" || supportsPairs) && (g.id !== "project" || !session));
  const group = (groups.find((g) => g.id === selectedGroup) ?? groups[0]).id;
  const [selectedPair, setPair] = useState<UsagePair>();
  const pair = group === "provider_model" ? selectedPair : undefined;
  const [metric, setMetric] = useState<UsageMetric>("total");
  const [hidden, setHidden] = useState<Set<string>>(() => new Set());
  const [search, setSearch] = useState({ session, text: "" });
  const tableQuery = search.session === session ? search.text : "";
  const [tableSort, setTableSort] = useState<SortState>({ key: "total", desc: true });
  const zone = useMemo(() => browserZone(), []);

  const range = preset === "custom" ? custom : presetRange(preset, new Date());
  const validProjects = of.projects.filter((id) => projects.some((p) => p.id === id));
  const projectsKey = validProjects.join(",");
  const query: UsageQuery = useMemo(
    () => ({
      from: range.from, to: range.to, tz: zone, projects: projectsKey ? projectsKey.split(",") : [], session,
      pair: pair && { providerId: pair.providerId, modelId: pair.modelId },
    }),
    [range.from, range.to, zone, projectsKey, session, pair],
  );
  const bucket = autoBucket(range.from, range.to);
  const { summary, sessions, truncated, loading, error, unsupported, reload } = useUsageData(query, bucket, group);
  const pairs = summary?.providerModelOptions ?? summary?.breakdowns.provider_model ?? [];
  const pairTitle = pair ? `${pair.label} (${pair.providerId})` : "전체 조합";
  const named = (dimension: UsageDimension, key: string, label: string) => (dimension === "model" && key ? modelLabel(key) : label);

  const costAvailable = hasCost(summary);
  const activeMetric: UsageMetric = metric === "cost" && !costAvailable ? "total" : metric;
  const projectOrder = useMemo(() => projects.map((p) => p.id), [projects]);
  const plan = useMemo(
    () => {
      if (!summary) return null;
      const p = seriesPlan(summary, activeMetric, stableOrderFor(group, summary, projectOrder));
      return { ...p, series: p.series.map((s) => ({ ...s, label: named(group, s.key, s.label) })) };
    },
    // `named` is pure.
    [summary, activeMetric, group, projectOrder],
  );
  const chartBuckets = useMemo(() => {
    if (!summary) return [];
    const unit = summary.range.bucket;
    const today = currentBucket(unit, new Date());
    return summary.buckets.map((b) => ({
      key: b.key,
      label: bucketLabel(b.key, unit),
      longLabel: bucketLabel(b.key, unit, true),
      current: b.key === today,
    }));
  }, [summary]);

  const metricOptions = [
    { id: "total" as const, label: "전체" },
    { id: "input" as const, label: "입력" },
    { id: "output" as const, label: "출력" },
    { id: "cache" as const, label: "캐시" },
    ...(costAvailable ? [{ id: "cost" as const, label: "비용" }] : []),
  ];

  // The CSV follows the table: its filter and sort, every sub-agent expanded.
  const exportCSV = () => {
    const lines = tableLines(sessions, tableSort, tableQuery, new Set(sessions.map((s) => s.key)));
    const blob = new Blob([toCSV(lines.map((l) => l.row))], { type: "text/csv;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `ez-code-usage-${range.from}_${range.to}${truncated ? "-partial" : ""}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const toggleSeries = (key: string) =>
    setHidden((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });

  const ranked = (dimension: UsageDimension) =>
    (summary?.breakdowns[dimension] ?? [])
      .map((g) => ({
        key: g.key,
        label: dimension === "model" ? shortModel(g.key, 32) : g.label,
        title: named(dimension, g.key, g.label),
        value: metricValue(g, activeMetric),
        exact: formatMetricExact(activeMetric, metricValue(g, activeMetric)),
        detail: `세션 ${g.sessions} · 턴 ${g.turns}`,
        slot: group === dimension ? plan?.series.find((s) => s.key === g.key)?.slot : undefined,
      }))
      .filter((g) => g.value > 0)
      .sort((a, b) => b.value - a.value);

  const legendTotals = useMemo(() => new Map(plan?.series.map((s) => [s.key, s.total]) ?? []), [plan]);
  const legend =
    plan && plan.series.length > 1 ? (
      <ChartLegend series={plan.series} hidden={hidden} onToggle={toggleSeries} totals={legendTotals} format={(v) => formatMetric(activeMetric, v)} />
    ) : undefined;
  const owner = useAppStore((s) => (session ? s.sessionsByKey[session]?.project : undefined)) ?? sessions.find((r) => r.key === session)?.project;
  const project = session ? owner : validProjects.length === 1 ? validProjects[0] : undefined;
  // The key keeps what is being typed there when it changes its place.
  const budgets = features.includes("budget-v1") && (
    <BudgetPricingSection key="budget" selected={validProjects} scope={projects.some((p) => p.id === project) ? project : "global"} />
  );
  const empty = summary !== null && summary.totals.turns === 0;
  const noLedgerYet = empty && !summary.coverage.oldestIngested;

  return (
    <div ref={useKeptScroll("usage")} className="h-full overflow-y-auto">
      <div className="mx-auto max-w-[1280px] space-y-4 px-4 py-5 sm:px-6 lg:px-8 lg:py-7">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <h1 className="text-[22px] font-bold tracking-tight text-text">사용량</h1>
            <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12.5px] text-dim">
              <span className="tabular-nums">{rangeText(range.from, range.to)}</span>
              {loading && summary && (summary.range.from !== range.from || summary.range.to !== range.to) && (
                <span className="text-faint" role="status">
                  불러오는 중…
                </span>
              )}
              {summary && summary.coverage.sessionsTotal > 0 && <Coverage summary={summary} />}
            </div>
          </div>
          <div className="flex items-center gap-1.5">
            <Button size="sm" variant="secondary" onClick={exportCSV} disabled={sessions.length === 0}>
              <Download size={13} /> CSV<span className="hidden sm:inline"> 내보내기</span>
            </Button>
            <IconButton aria-label="새로고침" title="새로고침" onClick={reload}>
              <RefreshCw size={14} className={loading ? "animate-spin" : ""} />
            </IconButton>
          </div>
        </div>

        {of.budget && budgets}

        {/* Wraps into rows on narrow screens so every control stays visible. */}
        <div className="flex flex-wrap items-center gap-x-2 gap-y-2" role="toolbar" aria-label="사용량 필터">
          <Segmented
            label="기간"
            value={preset}
            onChange={(p) => {
              if (p === "custom" && preset !== "custom") setCustom(range);
              setPreset(p);
            }}
            options={[...RANGE_PRESETS.map((p) => ({ id: p.id as RangePreset, label: p.label })), { id: "custom" as RangePreset, label: "직접 지정" }]}
          />
          {preset === "custom" && (
            <span className="inline-flex shrink-0 items-center gap-1 text-[12px] text-dim">
              <input
                type="date"
                aria-label="시작일"
                value={custom.from}
                max={custom.to}
                min={shiftDate(custom.to, -(MAX_DAYS - 1))}
                onChange={(e) => e.target.value && setCustom((c) => clampRange({ ...c, from: e.target.value }, "from"))}
                className="h-8 rounded-lg border border-border bg-bg px-2 text-[12px] text-text outline-none focus:border-accent"
              />
              –
              <input
                type="date"
                aria-label="종료일"
                value={custom.to}
                min={custom.from}
                max={shiftDate(custom.from, MAX_DAYS - 1)}
                onChange={(e) => e.target.value && setCustom((c) => clampRange({ ...c, to: e.target.value }, "to"))}
                className="h-8 rounded-lg border border-border bg-bg px-2 text-[12px] text-text outline-none focus:border-accent"
              />
            </span>
          )}
          {session ? (
            <SessionFilter session={session} rows={sessions} onClear={() => openUsage({ budget: of.budget })} />
          ) : (
            <ProjectPicker projects={projects} selected={validProjects} onChange={(ids) => openUsage({ ...of, projects: ids })} />
          )}
          <span className="mx-1 hidden h-5 w-px bg-border sm:block" aria-hidden />
          <span className="inline-flex items-center gap-1.5">
            <span className="text-[12px] text-faint" aria-hidden>
              분류
            </span>
            <Segmented
              label="분류 기준"
              value={group}
              onChange={(g) => {
                if (g === group) return;
                setGroup(g);
                setPair(undefined);
                setHidden(new Set());
              }}
              options={groups}
            />
          </span>
          {group === "provider_model" && (
            <label className="flex min-w-0 max-w-full items-center gap-1.5 text-[12px] text-dim">
              <span className="shrink-0">Provider × 모델</span>
              <select
                className="h-9 min-w-0 max-w-72 truncate rounded-lg border border-border bg-bg px-2 text-text focus:border-accent"
                title={pairTitle}
                aria-description={pairTitle}
                value={pair?.key ?? ""}
                onChange={(event) => {
                  setPair(pairs.find((p) => p.key === event.target.value));
                  setHidden(new Set());
                }}
              >
                <option value="">전체 조합</option>
                {pair && !pairs.some((p) => p.key === pair.key) && <option value={pair.key}>{pair.label}</option>}
                {pairs.map((p) => <option key={p.key} value={p.key}>{p.label} ({p.providerId})</option>)}
              </select>
            </label>
          )}
          <span className="inline-flex items-center gap-1.5">
            <span className="text-[12px] text-faint" aria-hidden>
              지표
            </span>
            <Segmented label="지표" value={activeMetric} onChange={setMetric} options={metricOptions} />
          </span>
        </div>

        {error && !summary ? (
          <div className="rounded-xl border border-border bg-panel">
            <EmptyState
              icon={<AlertTriangle size={18} />}
              title={unsupported ? "사용량 기록을 지원하지 않는 Daemon입니다" : "사용량을 불러오지 못했습니다"}
              description={unsupported ? "실행 중인 세션이 끝난 뒤 Daemon을 업데이트하면 사용량 기록을 볼 수 있습니다." : error}
              action={
                <Button variant="primary" onClick={reload}>
                  <RefreshCw size={13} /> 다시 시도
                </Button>
              }
            />
          </div>
        ) : !summary ? (
          <div className="flex h-[420px] items-center justify-center rounded-xl border border-border bg-panel text-[12.5px] text-faint" role="status">
            사용량을 불러오는 중…
          </div>
        ) : (
          <div className={cn("space-y-4 transition-opacity", loading && "opacity-60")}>
            {error && (
              <div className="flex items-center justify-between gap-3 rounded-lg border border-warning/35 bg-warning/10 px-3 py-2 text-[12px] text-warning" role="alert">
                <span>새로 불러오지 못해 이전 결과를 표시합니다. {error}</span>
                <Button size="xs" variant="secondary" onClick={reload}>
                  다시 시도
                </Button>
              </div>
            )}
            {pair && <p className="wrap-anywhere text-[12px] text-dim sm:hidden">{pairTitle}</p>}
            {!empty && <Kpis summary={summary} showCost={costAvailable} />}
            {!empty && (!costAvailable || !previousComparable(summary)) && (
              <p className="-mt-1 text-[12px] text-faint">
                {!costAvailable && "이 기간의 응답에는 Provider가 보고한 가격 정보가 없습니다."}
                {!costAvailable && !previousComparable(summary) && " "}
                {!previousComparable(summary) && `이전 ${daysBetween(summary.range.from, summary.range.to)}일의 기록이 충분하지 않아 변화율은 표시하지 않습니다.`}
              </p>
            )}

            <Card
              title={`${BUCKET_NAME[summary.range.bucket]} ${METRIC_LABEL[activeMetric]}`}
              sub={`${GROUPS.find((g) => g.id === group)?.label}별 누적${summary.range.bucket === "week" ? " · 주는 월요일 시작" : ""}`}
              actions={isDesktop ? legend : undefined}
              footer={isDesktop ? undefined : legend}
            >
              {empty ? (
                <EmptyState
                  icon={<BarChart3 size={18} />}
                  title={noLedgerYet ? "아직 집계된 사용량이 없습니다" : "이 기간에는 사용량이 없습니다"}
                  description={
                    noLedgerYet
                      ? "세션 기록을 읽는 대로 여기에 표시됩니다. 응답이 끝난 세션은 몇 초 안에 반영됩니다."
                      : "기간을 넓히거나 필터를 바꿔 보세요."
                  }
                />
              ) : (
                plan && (
                  <StackedBarChart
                    buckets={chartBuckets}
                    series={plan.series}
                    values={plan.values}
                    hidden={hidden}
                    plotHeight={isDesktop ? 240 : 180}
                    format={(v) => formatMetricExact(activeMetric, v)}
                    formatPart={(v) => (activeMetric === "cost" ? formatCost(v) : formatExact(v))}
                    formatAxis={(v) => (activeMetric === "cost" ? `$${v.toLocaleString("en-US", { maximumFractionDigits: 2 })}` : formatCompact(v))}
                    integer={activeMetric !== "cost"}
                    totalLabel={METRIC_LABEL[activeMetric]}
                    ariaLabel={`${BUCKET_NAME[summary.range.bucket]} ${METRIC_LABEL[activeMetric]} 차트`}
                    stale={loading}
                  />
                )
              )}
            </Card>

            {!empty && <PerformanceSection key={summary.range.by === "provider_model" ? "pair" : "base"} summary={summary} />}

            {quotas.length > 0 && (
              <Card title="구독 사용 한도" sub="실행 중인 Provider가 보고한 실시간 사용 한도">
                <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3" data-omp-quotas>
                  {quotas.flatMap((q) =>
                    q.reports.map((rep, idx) => {
                      const pct = typeof rep.usedPercent === "number" ? Math.min(100, Math.max(0, rep.usedPercent)) : null;
                      const label = rep.label || rep.window || rep.provider || `Window ${idx + 1}`;
                      return (
                        <div key={`${q.providerId}-${idx}`} className="rounded-lg border border-border bg-panel2/40 p-3 space-y-1.5">
                          <div className="flex items-center justify-between gap-2 text-[12px]">
                            <span className="font-medium text-text truncate">{q.providerName}</span>
                            <span className="text-dim shrink-0">{label}</span>
                          </div>
                          {pct !== null && (
                            <>
                              <div className="h-1.5 w-full overflow-hidden rounded-full bg-panel3">
                                <div className={cn("h-full", pct >= 90 ? "bg-danger" : pct >= 75 ? "bg-warning" : "bg-accent")} style={{ width: `${pct}%` }} />
                              </div>
                              <div className="flex items-center justify-between text-[12px] text-dim tabular-nums">
                                <span>{pct.toFixed(0)}% 사용</span>
                                {rep.resetsAt && <span className="text-faint truncate">{rep.resetsAt}</span>}
                              </div>
                            </>
                          )}
                        </div>
                      );
                    }),
                  )}
                </div>
              </Card>
            )}

            {!empty && (
              <div className={cn("grid gap-4", !session && "md:grid-cols-2")}>
                <Card title={group === "provider_model" ? "Provider × 모델 구성" : "모델 구성"} sub={`${METRIC_LABEL[activeMetric]} 기준`}>
                  <RankedBars items={ranked(group === "provider_model" ? group : "model")} format={(v) => formatMetric(activeMetric, v)} emptyText="모델 정보가 없습니다." ariaLabel={group === "provider_model" ? "조합별 사용량 순위" : "모델별 사용량 순위"} />
                </Card>
                {!session && (
                  <Card title="프로젝트 비중" sub={`${METRIC_LABEL[activeMetric]} 기준`}>
                    <RankedBars items={ranked("project")} format={(v) => formatMetric(activeMetric, v)} emptyText="프로젝트 사용량이 없습니다." ariaLabel="프로젝트별 사용량 순위" />
                  </Card>
                )}
              </div>
            )}

            {!empty && (
              <UsageSessionTable
                rows={sessions}
                unfolded={Boolean(session)}
                showCost={costAvailable}
                desktop={isDesktop}
                onOpen={openSession}
                query={tableQuery}
                onQuery={(text) => setSearch({ session, text })}
                sort={tableSort}
                onSort={setTableSort}
              />
            )}

            <p className="max-w-3xl pb-2 text-[12px] leading-relaxed text-faint">
              집계 범위: 등록된 프로젝트의 세션 기록에서 읽은 응답별 토큰입니다. 오프라인 Provider의 세션과 아직 읽지 않은 기록은 빠지며,
              삭제된 세션의 사용량은 남습니다. 합계는 입력·출력·추론·캐시 읽기·캐시 쓰기의 합입니다.
              {truncated && " 세션이 많아 표에는 일부만 표시됩니다."}
            </p>
          </div>
        )}
        {!of.budget && budgets}
        <UsageExport />
      </div>
    </div>
  );
}
