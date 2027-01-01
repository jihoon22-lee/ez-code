import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, CornerDownRight, GitFork, Search, Trash2, WifiOff } from "lucide-react";
import { useMemo, useState, type MouseEvent } from "react";
import { targetFromPointer, type OpenTarget } from "../../lib/pane-layout";
import { PANE_TERMS } from "../../lib/pane-terms";
import { clickShortcutLabel } from "../../lib/shortcuts";
import { formatLatencyMs, formatTokPerSec, preferredTokPerSec } from "../../lib/performance";
import type { UsageMetrics, UsageSessionRow } from "../../lib/usage-api";
import { formatCost, formatPercent, modelLabel, shortModel, tableLines, type SortKey, type SortState, type TableLine } from "../../lib/usage-model";
import { cn, formatRelativeTime } from "../../lib/utils";
import { formatCompact, formatExact } from "../../ui/charts/chart-math";
import { Meter } from "../../ui/charts/Sparkline";
import { useElementWidth } from "../../ui/charts/use-width";

const PAGE_ROOTS = 50;
/**
 * Below this table width, 추론 moves into tooltips and the two cache columns
 * merge (1280 px with the sidebar open). At 1440 with the sidebar the full set
 * stays: the fixed columns take 884 px, leaving the session about 210 px.
 */
const COMPACT_BELOW = 1060;

interface Column {
  key: SortKey;
  label: string;
  numeric?: boolean;
  cost?: boolean;
  /** Fixed width in px; the session column takes the rest. */
  width?: number;
  /** Shown only in the wide table / only in the compact one. */
  wide?: boolean;
  compact?: boolean;
  title?: string;
}

const CONTEXT_TITLE = "세션의 마지막 턴이 쓴 토큰. 모델의 컨텍스트 한도를 알면 사용률도 표시하고, 모르면 토큰 수만 표시합니다.";

const COLUMNS: Column[] = [
  { key: "title", label: "세션" },
  { key: "project", label: "프로젝트", width: 86 },
  { key: "model", label: "모델", width: 156 },
  { key: "turns", label: "턴", numeric: true, width: 44, title: "토큰을 보고한 모델 응답 수" },
  { key: "input", label: "입력", numeric: true, width: 60 },
  { key: "output", label: "출력", numeric: true, width: 60 },
  { key: "reasoning", label: "추론", numeric: true, width: 58, wide: true },
  { key: "cacheRead", label: "캐시 읽기", numeric: true, width: 68, wide: true },
  { key: "cacheWrite", label: "캐시 쓰기", numeric: true, width: 68, wide: true },
  { key: "cache", label: "캐시", numeric: true, width: 62, compact: true, title: "캐시 읽기 + 캐시 쓰기 (칸에 마우스를 올리면 나눠 표시)" },
  { key: "total", label: "합계", numeric: true, width: 66, title: "입력 + 출력 + 추론 + 캐시 읽기 + 캐시 쓰기" },
  { key: "cost", label: "비용", numeric: true, cost: true, width: 62, title: "Provider가 보고한 값" },
  { key: "tokPerSec", label: "속도", numeric: true, width: 76, wide: true, title: "생성 속도 (실측: TTFT·도구 제외 / ~: 과거 기록 추정)" },
  { key: "context", label: "컨텍스트", width: 88, title: CONTEXT_TITLE },
  { key: "last", label: "최근 활동", width: 68 },
];

const MOBILE_SORTS: { key: SortKey; label: string }[] = [
  { key: "total", label: "합계" },
  { key: "last", label: "최근 활동" },
  { key: "input", label: "입력" },
  { key: "output", label: "출력" },
  { key: "cache", label: "캐시" },
  { key: "turns", label: "턴" },
  { key: "tokPerSec", label: "속도 (tok/s)" },
  { key: "ttft", label: "TTFT" },
  { key: "cost", label: "비용" },
  { key: "context", label: "컨텍스트" },
  { key: "title", label: "이름" },
];

/** What a row shows: a root's roll-up (it plus its sub-agents), else its own usage. */
function shownMetrics(line: TableLine): UsageMetrics {
  return line.depth === 0 && line.row.rollup ? line.row.rollup : line.row;
}

function breakdownTitle(m: UsageMetrics): string {
  return `입력 ${formatExact(m.input)} · 출력 ${formatExact(m.output)} · 추론 ${formatExact(m.reasoning)} · 캐시 읽기 ${formatExact(m.cacheRead)} · 캐시 쓰기 ${formatExact(m.cacheWrite)} = ${formatExact(m.total)} 토큰`;
}

function costText(m: UsageMetrics): string {
  return (m.pricedTurns ?? 0) > 0 ? formatCost(m.cost) : "—";
}

function Tag({ icon, children, title }: { icon?: React.ReactNode; children: React.ReactNode; title?: string }) {
  return (
    <span title={title} className="inline-flex shrink-0 items-center gap-1 rounded px-1 text-[12px] text-faint ring-1 ring-border">
      {icon}
      {children}
    </span>
  );
}

function StateTag({ row }: { row: UsageSessionRow }) {
  if (row.state === "deleted") return <Tag icon={<Trash2 size={10} />}>삭제된 세션</Tag>;
  if (row.state === "unavailable") return <Tag icon={<WifiOff size={10} />}>오프라인</Tag>;
  if (row.archived) return <Tag>보관됨</Tag>;
  return null;
}

function ForkTag({ row }: { row: UsageSessionRow }) {
  if (!row.fork) return null;
  return (
    <Tag icon={<GitFork size={10} />} title="분기한 세션: 분기 전 대화의 사용량은 원본 세션에만 집계됩니다">
      분기
    </Tag>
  );
}

function ModelName({ models }: { models: string[] }) {
  if (models.length === 0) return <span className="text-faint">—</span>;
  const full = models.map(modelLabel).join(", ");
  return (
    <span title={full} aria-label={full} className="flex min-w-0 items-baseline">
      <span className="min-w-0 truncate">{shortModel(models[0])}</span>
      {models.length > 1 && <span className="ml-1 shrink-0 text-faint">+{models.length - 1}</span>}
    </span>
  );
}

/** Context use of the session's newest turn: a meter when the limit is known, else the token count. */
function ContextCell({ row, compact }: { row: UsageSessionRow; compact?: boolean }) {
  const ctx = row.context;
  if (!ctx) return <span className="text-faint">—</span>;
  if (!ctx.limit || ctx.ratio === undefined) {
    return (
      <span className="tabular-nums text-faint" title={`마지막 턴 ${formatExact(ctx.used)} 토큰 · 모델 한도를 알 수 없음`}>
        {formatCompact(ctx.used)}
      </span>
    );
  }
  return (
    <span className="flex items-center gap-2" title={`마지막 턴 ${formatExact(ctx.used)} / ${formatExact(ctx.limit)} 토큰`}>
      <span className={compact ? "w-10" : "w-8"}>
        <Meter ratio={ctx.ratio} label={`컨텍스트 사용률 ${formatPercent(ctx.ratio)}`} />
      </span>
      <span className="w-9 text-right tabular-nums text-dim">{formatPercent(ctx.ratio)}</span>
    </span>
  );
}

/**
 * Sessions of the range with sortable columns, a text filter, sub-agents
 * nested under their root (expandable, roots show the roll-up), and paging
 * by root. Below COMPACT_BELOW px the low-value columns fold into tooltips so
 * the session and model stay readable; on phones rows become cards.
 */
export function UsageSessionTable({
  rows,
  unfolded,
  showCost,
  desktop,
  onOpen,
  query,
  onQuery,
  sort,
  onSort,
}: {
  rows: UsageSessionRow[];
  /** Sub-agents show until their row is folded; otherwise the other way round. */
  unfolded?: boolean;
  showCost: boolean;
  desktop: boolean;
  onOpen: (key: string, target?: OpenTarget) => void;
  query: string;
  onQuery: (q: string) => void;
  sort: SortState;
  onSort: (sort: SortState) => void;
}) {
  const [toggled, setToggled] = useState<Set<string>>(() => new Set());
  const expanded = useMemo(() => (unfolded ? new Set(rows.map((r) => r.key).filter((key) => !toggled.has(key))) : toggled), [unfolded, rows, toggled]);
  const [page, setPage] = useState(0);
  const [ref, width] = useElementWidth<HTMLElement>();
  const lines = useMemo(() => tableLines(rows, sort, query, expanded), [rows, sort, query, expanded]);
  const pages = useMemo(() => {
    const out: TableLine[][] = [];
    for (const line of lines) {
      if (line.depth === 0 && (out.length === 0 || out[out.length - 1].filter((l) => l.depth === 0).length >= PAGE_ROOTS)) out.push([]);
      out[out.length - 1].push(line);
    }
    return out;
  }, [lines]);
  const current = Math.min(page, Math.max(0, pages.length - 1));
  const visible = pages[current] ?? [];
  const rootCount = lines.filter((l) => l.depth === 0).length;
  const compact = width > 0 && width < COMPACT_BELOW;
  const columns = COLUMNS.filter((c) => (showCost || !c.cost) && (compact ? !c.wide : !c.compact));

  const setSortKey = (key: SortKey) => {
    setPage(0);
    onSort(sort.key === key ? { key, desc: !sort.desc } : { key, desc: key !== "title" && key !== "project" && key !== "model" });
  };
  const toggle = (key: string) =>
    setToggled((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  const open = (row: UsageSessionRow, e: MouseEvent) => {
    if (row.state !== "live") return;
    onOpen(row.key, targetFromPointer(e));
  };

  const mobileSort = (
    <div className="flex items-center gap-1.5">
      <label className="sr-only" htmlFor="usage-mobile-sort">
        정렬 기준
      </label>
      <select
        id="usage-mobile-sort"
        value={sort.key}
        onChange={(e) => setSortKey(e.target.value as SortKey)}
        className="h-8 rounded-lg border border-border bg-bg px-2 text-[12.5px] text-text outline-none focus:border-accent"
      >
        {MOBILE_SORTS.filter((o) => showCost || o.key !== "cost").map((o) => (
          <option key={o.key} value={o.key}>
            {o.label}
          </option>
        ))}
      </select>
      <button
        type="button"
        onClick={() => onSort({ ...sort, desc: !sort.desc })}
        aria-label={sort.desc ? "내림차순 (눌러서 오름차순)" : "오름차순 (눌러서 내림차순)"}
        className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-border bg-bg text-dim hover:text-text cursor-pointer"
      >
        {sort.desc ? <ArrowDown size={14} /> : <ArrowUp size={14} />}
      </button>
    </div>
  );

  const toolbar = (
    <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-4 pb-3">
      <div>
        <h2 className="text-[14px] font-semibold text-text">세션별 사용량</h2>
        <p className="mt-0.5 text-[12px] text-faint">
          세션 {rootCount}개{rows.length > rootCount ? ` · 서브에이전트 ${rows.length - rootCount}개 포함` : ""} · 상위 세션 수치는 서브에이전트를 합한 값
        </p>
      </div>
      <div className="flex w-full items-center gap-2 sm:w-auto">
        <label className="relative min-w-0 flex-1 sm:w-64 sm:flex-none">
          <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" />
          <input
            value={query}
            onChange={(e) => {
              setPage(0);
              onQuery(e.target.value);
            }}
            placeholder="세션, 프로젝트, 모델 검색"
            aria-label="세션 검색"
            className="h-8 w-full rounded-lg border border-border bg-bg pl-8 pr-2.5 text-[12.5px] text-text outline-none placeholder:text-faint focus:border-accent"
          />
        </label>
        {!desktop && mobileSort}
      </div>
    </div>
  );

  const pager =
    pages.length > 1 ? (
      <div className="flex items-center justify-end gap-2 border-t border-border px-4 py-2 text-[12px] text-dim tabular-nums">
        <span>
          {current * PAGE_ROOTS + 1}–{Math.min(rootCount, (current + 1) * PAGE_ROOTS)} / {rootCount}
        </span>
        <button type="button" aria-label="이전 페이지" disabled={current === 0} onClick={() => setPage(current - 1)} className="inline-flex h-7 w-7 items-center justify-center rounded-md hover:bg-panel2 disabled:opacity-40 cursor-pointer">
          <ChevronLeft size={14} />
        </button>
        <button type="button" aria-label="다음 페이지" disabled={current >= pages.length - 1} onClick={() => setPage(current + 1)} className="inline-flex h-7 w-7 items-center justify-center rounded-md hover:bg-panel2 disabled:opacity-40 cursor-pointer">
          <ChevronRight size={14} />
        </button>
      </div>
    ) : null;

  const empty = (
    <p className="px-4 py-10 text-center text-[12.5px] text-faint">{query ? "검색과 일치하는 세션이 없습니다." : "이 기간에 사용량이 기록된 세션이 없습니다."}</p>
  );

  const expander = (line: TableLine) =>
    line.childCount > 0 ? (
      <button
        type="button"
        aria-expanded={line.expanded}
        aria-label={`${line.row.title || "제목 없는 세션"}의 서브에이전트 ${line.childCount}개 ${line.expanded ? "접기" : "펼치기"}`}
        onClick={(e) => {
          e.stopPropagation();
          toggle(line.row.key);
        }}
        onKeyDown={(e) => e.stopPropagation()}
        className="inline-flex h-5 shrink-0 items-center gap-0.5 rounded px-1 text-[12px] font-medium text-dim ring-1 ring-border hover:bg-panel3 hover:text-text cursor-pointer"
      >
        <ChevronRight size={11} className={cn("transition-transform", line.expanded && "rotate-90")} />
        {desktop ? line.childCount : `서브에이전트 ${line.childCount}`}
      </button>
    ) : null;

  if (!desktop) {
    return (
      <section className="rounded-xl border border-border bg-panel" aria-label="세션별 사용량">
        {toolbar}
        {visible.length === 0 ? (
          empty
        ) : (
          <ul className="space-y-2 px-3 pb-3">
            {visible.map((line) => {
              const m = shownMetrics(line);
              const r = line.row;
              const live = r.state === "live";
              return (
                <li key={r.key} data-session={r.key} style={{ marginLeft: line.depth * 14 }}>
                  <div
                    role={live ? "button" : undefined}
                    tabIndex={live ? 0 : undefined}
                    aria-label={live ? `${line.depth > 0 ? "서브에이전트 " : ""}${r.title || "제목 없는 세션"} 열기` : undefined}
                    onClick={(e) => open(r, e)}
                    onKeyDown={(e) => {
                      // Keys on the expander (or any inner control) are its own.
                      if (e.target !== e.currentTarget) return;
                      if (live && (e.key === "Enter" || e.key === " ")) {
                        e.preventDefault();
                        onOpen(r.key);
                      }
                    }}
                    className={cn("rounded-lg border border-border bg-panel2/50 px-3 py-2.5", live && "cursor-pointer active:bg-panel2")}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          {line.depth > 0 && <CornerDownRight size={12} className="shrink-0 text-faint" />}
                          <span className="truncate text-[13px] font-medium text-text">{r.title || "제목 없는 세션"}</span>
                        </div>
                        <div className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-[12px] text-faint">
                          <span className="max-w-full truncate">{r.projectName}</span>
                          {r.models[0] && (
                            <span className="max-w-full truncate" title={r.models.map(modelLabel).join(", ")}>
                              · {shortModel(r.models[0], 24)}
                              {r.models.length > 1 ? ` +${r.models.length - 1}` : ""}
                            </span>
                          )}
                          <StateTag row={r} />
                          <ForkTag row={r} />
                        </div>
                      </div>
                      <div className="shrink-0 text-right">
                        <div className="text-[15px] font-semibold text-text" title={breakdownTitle(m)}>
                          {formatCompact(m.total)}
                        </div>
                        <div className="text-[12px] text-faint tabular-nums">턴 {m.turns}</div>
                      </div>
                    </div>
                    <dl className="mt-2 grid grid-cols-5 gap-1 text-[12px] tabular-nums">
                      {(
                        [
                          ["입력", m.input],
                          ["출력", m.output],
                          ["추론", m.reasoning],
                          ["캐시 읽기", m.cacheRead],
                          ["캐시 쓰기", m.cacheWrite],
                        ] as const
                      ).map(([k, v]) => (
                        <div key={k} className="min-w-0">
                          <dt className="truncate text-faint">{k}</dt>
                          <dd className="text-dim" title={formatExact(v)}>
                            {formatCompact(v)}
                          </dd>
                        </div>
                      ))}
                    </dl>
                    <div className="mt-2 flex flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-t border-border pt-2 text-[12px] text-faint">
                      <span className="flex items-center gap-2">
                        {expander(line)}
                        <span className="tabular-nums" title={r.last ? new Date(r.last).toLocaleString("ko-KR") : undefined}>
                          {r.last ? `최근 ${formatRelativeTime(r.last)}` : ""}
                        </span>
                        {(() => {
                          const speed = preferredTokPerSec(m.performance);
                          if (!speed && m.performance?.avgTtftMs === undefined) return null;
                          return (
                            <span className="font-mono tabular-nums">
                              · {speed ? formatTokPerSec(speed.value, speed.estimated) : ""}
                              {m.performance?.avgTtftMs !== undefined ? `${speed ? " · " : ""}TTFT ${formatLatencyMs(m.performance.avgTtftMs)}` : ""}
                            </span>
                          );
                        })()}
                        {showCost && <span className="tabular-nums">· 비용 {costText(m)}</span>}
                      </span>
                      {r.context && (
                        <span className="flex min-w-[7.5rem] items-center gap-2">
                          <span className="shrink-0">컨텍스트</span>
                          <ContextCell row={r} compact />
                        </span>
                      )}
                    </div>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
        {pager}
      </section>
    );
  }

  return (
    <section ref={ref} className="rounded-xl border border-border bg-panel" aria-label="세션별 사용량">
      {toolbar}
      {visible.length === 0 ? (
        empty
      ) : (
        <div className="max-h-[640px] overflow-auto border-t border-border">
          <table className={cn("w-full table-fixed border-separate border-spacing-0 text-[12px]", compact ? "min-w-[880px]" : "min-w-[1040px]")}>
            <colgroup>
              {columns.map((c) => (
                <col key={c.key} style={c.width ? { width: c.width } : undefined} />
              ))}
            </colgroup>
            <thead>
              <tr>
                {columns.map((c, i) => {
                  const active = sort.key === c.key;
                  return (
                    <th
                      key={c.key}
                      scope="col"
                      aria-sort={active ? (sort.desc ? "descending" : "ascending") : "none"}
                      title={c.title}
                      className={cn(
                        "sticky top-0 z-10 border-b border-border bg-panel px-1.5 py-0 font-medium text-faint whitespace-nowrap",
                        c.numeric ? "text-right" : "text-left",
                        i === 0 && "left-0 z-20 pl-4",
                      )}
                    >
                      <button
                        type="button"
                        onClick={() => setSortKey(c.key)}
                        className={cn("inline-flex h-9 items-center gap-1 hover:text-text cursor-pointer", c.numeric && "flex-row-reverse", active && "text-text")}
                      >
                        {c.label}
                        {active ? sort.desc ? <ArrowDown size={11} /> : <ArrowUp size={11} /> : <span className="w-[11px]" />}
                      </button>
                    </th>
                  );
                })}
              </tr>
            </thead>
            <tbody>
              {visible.map((line) => {
                const r = line.row;
                const m = shownMetrics(line);
                const live = r.state === "live";
                const cell = "border-b border-border px-1.5 py-2 whitespace-nowrap";
                const num = (key: SortKey, v: number, title?: string) => (
                  <td key={key} className={cn(cell, "text-right tabular-nums", v ? "text-dim" : "text-faint/70")} title={title ?? formatExact(v)}>
                    {formatCompact(v)}
                  </td>
                );
                const cells: Record<SortKey, React.ReactNode> = {
                  title: (
                    <td
                      key="title"
                      className={cn(cell, "sticky left-0 z-[1] bg-panel pl-4 group-hover:bg-panel2", line.depth > 0 && "bg-[color-mix(in_srgb,var(--panel2)_25%,var(--panel))]")}
                    >
                      <div className="flex min-w-0 items-center gap-1.5" style={{ paddingLeft: line.depth * 16 }}>
                        {line.depth > 0 && <CornerDownRight size={12} className="shrink-0 text-faint" aria-hidden />}
                        {line.depth > 0 && <span className="sr-only">서브에이전트:</span>}
                        {live ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              open(r, e);
                            }}
                            title={`${r.title || "제목 없는 세션"} — 세션 열기 (${clickShortcutLabel()}: ${PANE_TERMS.openBeside})`}
                            className="min-w-0 truncate text-left font-medium text-text hover:underline underline-offset-2 cursor-pointer"
                          >
                            {r.title || "제목 없는 세션"}
                          </button>
                        ) : (
                          <span className="min-w-0 truncate font-medium text-dim" title={r.title}>
                            {r.title || "제목 없는 세션"}
                          </span>
                        )}
                        {expander(line)}
                        <StateTag row={r} />
                        <ForkTag row={r} />
                      </div>
                    </td>
                  ),
                  project: (
                    <td key="project" className={cn(cell, "truncate text-dim")} title={r.projectName}>
                      {r.projectName}
                    </td>
                  ),
                  model: (
                    <td key="model" className={cn(cell, "text-dim")}>
                      <ModelName models={r.models} />
                    </td>
                  ),
                  turns: (
                    <td key="turns" className={cn(cell, "text-right tabular-nums text-dim")}>
                      {m.turns.toLocaleString("ko-KR")}
                    </td>
                  ),
                  input: num("input", m.input),
                  output: num("output", m.output, compact ? `출력 ${formatExact(m.output)} · 추론 ${formatExact(m.reasoning)} (별도)` : undefined),
                  reasoning: num("reasoning", m.reasoning),
                  cacheRead: num("cacheRead", m.cacheRead),
                  cacheWrite: num("cacheWrite", m.cacheWrite),
                  cache: num("cache", m.cacheRead + m.cacheWrite, `캐시 읽기 ${formatExact(m.cacheRead)} · 캐시 쓰기 ${formatExact(m.cacheWrite)}`),
                  total: (
                    <td key="total" className={cn(cell, "text-right font-semibold tabular-nums text-text")} title={breakdownTitle(m)}>
                      {formatCompact(m.total)}
                    </td>
                  ),
                  cost: (
                    <td key="cost" className={cn(cell, "text-right tabular-nums text-dim")} title={(m.pricedTurns ?? 0) > 0 ? undefined : "가격 정보 없음"}>
                      {costText(m)}
                    </td>
                  ),
                  ttft: (
                    <td key="ttft" className={cn(cell, "text-right font-mono tabular-nums text-dim")}>
                      {formatLatencyMs(m.performance?.avgTtftMs)}
                    </td>
                  ),
                  tokPerSec: (() => {
                    const speed = preferredTokPerSec(m.performance);
                    const ttft = m.performance?.avgTtftMs;
                    const tip = speed
                      ? `${speed.estimated ? "과거 기록 추정" : "실시간 실측"} ${formatTokPerSec(speed.value, speed.estimated)}${ttft !== undefined ? ` · 평균 TTFT ${formatLatencyMs(ttft)}` : ""}`
                      : "속도 측정 없음";
                    return (
                      <td key="tokPerSec" className={cn(cell, "text-right font-mono tabular-nums", speed ? "text-dim" : "text-faint/70")} title={tip}>
                        {speed ? formatTokPerSec(speed.value, speed.estimated) : "—"}
                      </td>
                    );
                  })(),
                  context: (
                    <td key="context" className={cell}>
                      <ContextCell row={r} />
                    </td>
                  ),
                  last: (
                    <td key="last" className={cn(cell, "text-dim tabular-nums")} title={r.last ? new Date(r.last).toLocaleString("ko-KR") : undefined}>
                      {formatRelativeTime(r.last)}
                    </td>
                  ),
                };
                return (
                  <tr
                    key={r.key}
                    data-session={r.key}
                    onClick={(e) => open(r, e)}
                    onAuxClick={(e) => {
                      if (e.button === 1 && live) onOpen(r.key, "other");
                    }}
                    className={cn("group", live ? "cursor-pointer hover:bg-panel2/70" : "", line.depth > 0 && "bg-panel2/25")}
                  >
                    {columns.map((c) => cells[c.key])}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      {pager}
    </section>
  );
}
