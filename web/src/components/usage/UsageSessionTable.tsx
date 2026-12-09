import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight, CornerDownRight, Search, Trash2, WifiOff } from "lucide-react";
import { useMemo, useState, type MouseEvent } from "react";
import { targetFromPointer, type OpenTarget } from "../../lib/pane-layout";
import type { UsageMetrics, UsageSessionRow } from "../../lib/usage-api";
import { formatCost, formatPercent, tableLines, type SortKey, type SortState, type TableLine } from "../../lib/usage-model";
import { cn, formatRelativeTime } from "../../lib/utils";
import { formatCompact, formatExact } from "../../ui/charts/chart-math";
import { Meter } from "../../ui/charts/Sparkline";

const PAGE_ROOTS = 50;

interface Column {
  key: SortKey;
  label: string;
  numeric?: boolean;
  cost?: boolean;
  /** Fixed width in px; the session column takes the rest. */
  width?: number;
}

const COLUMNS: Column[] = [
  { key: "title", label: "세션" },
  { key: "project", label: "프로젝트", width: 92 },
  { key: "model", label: "모델", width: 108 },
  { key: "turns", label: "턴", numeric: true, width: 40 },
  { key: "input", label: "입력", numeric: true, width: 56 },
  { key: "output", label: "출력", numeric: true, width: 56 },
  { key: "reasoning", label: "추론", numeric: true, width: 56 },
  { key: "cacheRead", label: "캐시 읽기", numeric: true, width: 64 },
  { key: "cacheWrite", label: "캐시 쓰기", numeric: true, width: 64 },
  { key: "total", label: "합계", numeric: true, width: 62 },
  { key: "cost", label: "비용", numeric: true, cost: true, width: 56 },
  { key: "context", label: "컨텍스트", width: 74 },
  { key: "last", label: "최근 활동", width: 66 },
];

/** What a row shows: a root's roll-up (it plus its sub-agents), else its own usage. */
function shownMetrics(line: TableLine): UsageMetrics {
  return line.depth === 0 && line.row.rollup ? line.row.rollup : line.row;
}

function modelName(id: string): string {
  return id.includes("/") ? id.slice(id.indexOf("/") + 1) : id;
}

function StateTag({ row }: { row: UsageSessionRow }) {
  if (row.state === "deleted") {
    return (
      <span className="inline-flex items-center gap-1 rounded px-1 text-[10.5px] text-faint ring-1 ring-border">
        <Trash2 size={10} /> 삭제된 세션
      </span>
    );
  }
  if (row.state === "unavailable") {
    return (
      <span className="inline-flex items-center gap-1 rounded px-1 text-[10.5px] text-faint ring-1 ring-border">
        <WifiOff size={10} /> 오프라인
      </span>
    );
  }
  if (row.archived) return <span className="rounded px-1 text-[10.5px] text-faint ring-1 ring-border">보관됨</span>;
  return null;
}

function ContextCell({ row }: { row: UsageSessionRow }) {
  const ctx = row.context;
  if (!ctx || ctx.ratio === undefined || !ctx.limit) {
    return (
      <span className="text-faint" title={ctx ? `마지막 턴 ${formatExact(ctx.used)} 토큰 · 모델 한도를 알 수 없음` : undefined}>
        —
      </span>
    );
  }
  return (
    <span className="flex items-center gap-2" title={`마지막 턴 ${formatExact(ctx.used)} / ${formatExact(ctx.limit)} 토큰`}>
      <span className="w-8">
        <Meter ratio={ctx.ratio} label={`컨텍스트 사용률 ${formatPercent(ctx.ratio)}`} />
      </span>
      <span className="w-8 text-right tabular-nums text-dim">{formatPercent(ctx.ratio)}</span>
    </span>
  );
}

/**
 * Sessions of the range with sortable columns, a text filter, sub-agents
 * nested under their root (expandable, roots show the roll-up), and paging
 * by root. On narrow screens rows become cards.
 */
export function UsageSessionTable({
  rows,
  showCost,
  desktop,
  onOpen,
  query,
  onQuery,
}: {
  rows: UsageSessionRow[];
  showCost: boolean;
  desktop: boolean;
  onOpen: (key: string, target?: OpenTarget) => void;
  query: string;
  onQuery: (q: string) => void;
}) {
  const [sort, setSort] = useState<SortState>({ key: "total", desc: true });
  const [expanded, setExpanded] = useState<Set<string>>(() => new Set());
  const [page, setPage] = useState(0);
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
  const columns = COLUMNS.filter((c) => showCost || !c.cost);

  const setSortKey = (key: SortKey) => {
    setPage(0);
    setSort((s) => (s.key === key ? { key, desc: !s.desc } : { key, desc: key !== "title" && key !== "project" && key !== "model" }));
  };
  const toggle = (key: string) =>
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  const open = (row: UsageSessionRow, e: MouseEvent) => {
    if (row.state !== "live") return;
    onOpen(row.key, targetFromPointer(e));
  };

  const toolbar = (
    <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-4 pb-3">
      <div>
        <h2 className="text-[14px] font-semibold text-text">세션별 사용량</h2>
        <p className="mt-0.5 text-[11.5px] text-faint">
          세션 {rootCount}개{rows.length > rootCount ? ` · 서브에이전트 ${rows.length - rootCount}개 포함` : ""} · 상위 세션 수치는 서브에이전트를 합한 값
        </p>
      </div>
      <label className="relative w-full sm:w-64">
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
        aria-label={line.expanded ? "서브에이전트 접기" : `서브에이전트 ${line.childCount}개 펼치기`}
        onClick={(e) => {
          e.stopPropagation();
          toggle(line.row.key);
        }}
        className="inline-flex h-5 shrink-0 items-center gap-0.5 rounded px-1 text-[10.5px] font-medium text-dim ring-1 ring-border hover:bg-panel3 hover:text-text cursor-pointer"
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
              return (
                <li key={r.key} style={{ marginLeft: line.depth * 14 }}>
                  <div
                    role={r.state === "live" ? "button" : undefined}
                    tabIndex={r.state === "live" ? 0 : undefined}
                    onClick={(e) => open(r, e)}
                    onKeyDown={(e) => {
                      if (r.state === "live" && (e.key === "Enter" || e.key === " ")) {
                        e.preventDefault();
                        onOpen(r.key);
                      }
                    }}
                    className={cn("rounded-lg border border-border bg-panel2/50 px-3 py-2.5", r.state === "live" && "cursor-pointer active:bg-panel2")}
                  >
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          {line.depth > 0 && <CornerDownRight size={12} className="shrink-0 text-faint" />}
                          <span className="truncate text-[13px] font-medium text-text">{r.title || "제목 없는 세션"}</span>
                        </div>
                        <div className="mt-0.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-[11px] text-faint">
                          <span className="max-w-full truncate">{r.projectName}</span>
                          {r.models[0] && <span className="max-w-full truncate">· {modelName(r.models[0])}</span>}
                          <StateTag row={r} />
                        </div>
                      </div>
                      <div className="shrink-0 text-right">
                        <div className="text-[15px] font-semibold text-text" title={formatExact(m.total)}>
                          {formatCompact(m.total)}
                        </div>
                        <div className="text-[11px] text-faint tabular-nums">턴 {m.turns}</div>
                      </div>
                    </div>
                    <dl className="mt-2 grid grid-cols-4 gap-1 text-[11px] tabular-nums">
                      {(
                        [
                          ["입력", m.input],
                          ["출력", m.output],
                          ["캐시", m.cacheRead + m.cacheWrite],
                          ["추론", m.reasoning],
                        ] as const
                      ).map(([k, v]) => (
                        <div key={k}>
                          <dt className="text-faint">{k}</dt>
                          <dd className="text-dim">{formatCompact(v)}</dd>
                        </div>
                      ))}
                    </dl>
                    {(line.childCount > 0 || (r.context?.ratio !== undefined && r.context.limit)) && (
                      <div className="mt-2 flex items-center justify-between gap-3 text-[11px]">
                        {expander(line) ?? <span />}
                        {r.context?.ratio !== undefined && r.context.limit ? (
                          <span className="flex w-32 items-center gap-2 text-faint">
                            <Meter ratio={r.context.ratio} label={`컨텍스트 사용률 ${formatPercent(r.context.ratio)}`} />
                            <span className="tabular-nums">{formatPercent(r.context.ratio)}</span>
                          </span>
                        ) : null}
                      </div>
                    )}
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
    <section className="rounded-xl border border-border bg-panel" aria-label="세션별 사용량">
      {toolbar}
      {visible.length === 0 ? (
        empty
      ) : (
        <div className="max-h-[640px] overflow-auto border-t border-border">
          <table className="w-full min-w-[960px] table-fixed border-separate border-spacing-0 text-[12px]">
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
                const num = (v: number) => (
                  <td className={cn(cell, "text-right tabular-nums", v ? "text-dim" : "text-faint/70")} title={formatExact(v)}>
                    {formatCompact(v)}
                  </td>
                );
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
                    <td className={cn(cell, "sticky left-0 z-[1] bg-panel pl-4 group-hover:bg-panel2", line.depth > 0 && "bg-[color-mix(in_srgb,var(--panel2)_25%,var(--panel))]")}>
                      <div className="flex min-w-0 items-center gap-1.5" style={{ paddingLeft: line.depth * 16 }}>
                        {line.depth > 0 && <CornerDownRight size={12} className="shrink-0 text-faint" />}
                        {live ? (
                          <button
                            type="button"
                            onClick={(e) => {
                              e.stopPropagation();
                              open(r, e);
                            }}
                            title="세션 열기 (Ctrl/⌘ 클릭: 다른 창)"
                            className="min-w-0 truncate text-left font-medium text-text hover:underline underline-offset-2 cursor-pointer"
                          >
                            {r.title || "제목 없는 세션"}
                          </button>
                        ) : (
                          <span className="min-w-0 truncate font-medium text-dim">{r.title || "제목 없는 세션"}</span>
                        )}
                        {expander(line)}
                        <StateTag row={r} />
                      </div>
                    </td>
                    <td className={cn(cell, "truncate text-dim")}>{r.projectName}</td>
                    <td className={cn(cell, "truncate text-dim")} title={r.models.join(", ")}>
                      {r.models.length ? modelName(r.models[0]) : "—"}
                      {r.models.length > 1 && <span className="ml-1 text-faint">+{r.models.length - 1}</span>}
                    </td>
                    <td className={cn(cell, "text-right tabular-nums text-dim")}>{m.turns.toLocaleString("ko-KR")}</td>
                    {num(m.input)}
                    {num(m.output)}
                    {num(m.reasoning)}
                    {num(m.cacheRead)}
                    {num(m.cacheWrite)}
                    <td className={cn(cell, "text-right font-semibold tabular-nums text-text")} title={formatExact(m.total)}>
                      {formatCompact(m.total)}
                    </td>
                    {showCost && <td className={cn(cell, "text-right tabular-nums text-dim")}>{formatCost(m.cost)}</td>}
                    <td className={cell}>
                      <ContextCell row={r} />
                    </td>
                    <td className={cn(cell, "text-dim tabular-nums")} title={r.last ? new Date(r.last).toLocaleString("ko-KR") : undefined}>
                      {formatRelativeTime(r.last)}
                    </td>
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
