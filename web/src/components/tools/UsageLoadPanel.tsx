import { useMemo, useState } from "react";
import { Activity, ArrowRight, Cpu, RefreshCw, Server } from "lucide-react";
import { api } from "../../lib/api";
import { targetFromPointer } from "../../lib/pane-layout";
import { useRead } from "../../lib/use-read";
import type { ProjectUsageResponse } from "../../lib/types";
import { fetchTopUsageSessions, fetchUsageSession, type UsageMetrics } from "../../lib/usage-api";
import { browserZone, cacheHitRate, formatPercent, presetRange } from "../../lib/usage-model";
import { cn, formatKiB } from "../../lib/utils";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { formatCompact, formatExact, isoDate } from "../../ui/charts/chart-math";
import { Meter, Sparkline } from "../../ui/charts/Sparkline";
import { Badge, Button } from "../../ui/primitives";
import { useUsageData, useUsageStores } from "../usage/use-usage-data";
import { ContextUsageSection } from "./ContextUsageSection";

function Section({ title, children, action }: { title: string; children: React.ReactNode; action?: React.ReactNode }) {
  return (
    <section className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-[12px] font-semibold text-text">{title}</h3>
        {action}
      </div>
      {children}
    </section>
  );
}

function SessionLoadError({ label, at, retry }: { label: string; at?: number; retry: () => void }) {
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-warning">
      <span>{label} 사용량을 불러오지 못했습니다. {at && `이전 조회 결과 · ${new Date(at).toLocaleString()}`}</span>
      <Button size="xs" onClick={retry}>{label} 다시 확인</Button>
    </div>
  );
}

function Breakdown({ m }: { m: UsageMetrics }) {
  const parts: [string, number][] = [
    ["입력", m.input],
    ["출력", m.output],
    ["추론", m.reasoning],
    ["캐시 읽기", m.cacheRead],
    ["캐시 쓰기", m.cacheWrite],
  ];
  return (
    <dl className="grid grid-cols-3 gap-x-3 gap-y-1.5 text-[12px]">
      {parts.map(([label, v]) => (
        <div key={label} className="min-w-0">
          <dt className="text-faint">{label}</dt>
          <dd className="tabular-nums text-text" title={formatExact(v)}>
            {formatCompact(v)}
          </dd>
        </div>
      ))}
      <div>
        <dt className="text-faint">캐시 적중</dt>
        <dd className="tabular-nums text-text">{formatPercent(cacheHitRate(m))}</dd>
      </div>
    </dl>
  );
}

/**
 * Compact usage summary for the focused project/session: today and 7 days
 * with a sparkline, this session's breakdown and context window, the top
 * sessions, and the Daemon/Provider load. The full view has the rest.
 */
export function UsageLoadPanel({ projectId, active = true }: { projectId: string; active?: boolean }) {
  const stores = useUsageStores();
  return <ProjectUsagePanel key={JSON.stringify([projectId, stores])} projectId={projectId} active={active} />;
}

function ProjectUsagePanel({ projectId, active }: { projectId: string; active: boolean }) {
  const openSession = useUI((s) => s.openSession);
  const openUsage = useUI((s) => s.openUsage);
  const focusedKey = useUI(getFocusedSessionKey);
  const zone = useMemo(() => browserZone(), []);
  const week = presetRange("7d", new Date());
  const query = useMemo(() => ({ from: week.from, to: week.to, tz: zone, projects: projectId ? [projectId] : [] }), [week.from, week.to, zone, projectId]);
  // Only what the panel shows: the 7-day summary, the top five roots, and the
  // focused session's row. Lists are re-read only when the ledger changed.
  const usage = useUsageData(query, "day", "model", false, active && Boolean(projectId));
  const stamp = usage.summary ? `${usage.summary.coverage.updatedAt ?? 0}:${usage.summary.totals.total}` : "";
  const [refresh, setRefresh] = useState(0);
  const reading = useRead(active ? projectId : "", refresh, (signal) =>
    api<ProjectUsageResponse>(`/api/projects/${encodeURIComponent(projectId)}/usage`, { signal }));
  const load = reading.error ? undefined : reading.data;
  // Where the Provider measures the window itself, the estimate from the
  // usage ledger's last turn is not shown beside it.
  const [measured, setMeasured] = useState(false);

  const visible = active && !!stamp && !!projectId;
  const revision = `${stamp}:${refresh}`;
  const topRead = useRead(visible ? JSON.stringify(query) : "", revision, async (signal) => ({
    rows: await fetchTopUsageSessions(query, 5, signal),
    at: Date.now(),
  }));
  const top = topRead.data?.rows;
  // A loaded session row is independent of the top-five request, and is
  // never displayed as another session's usage while the focus changes.
  const focus = useRead(visible && focusedKey ? JSON.stringify([projectId, focusedKey, week.to, zone]) : "", revision, async (signal) => {
    const since = new Date();
    since.setDate(since.getDate() - 729);
    return {
      row: await fetchUsageSession({ from: isoDate(since), to: week.to, tz: zone, projects: [projectId] }, focusedKey!, signal),
      at: Date.now(),
    };
  });
  const focused = focus.data?.row;

  if (!projectId) {
    return <div className="p-4 text-[12.5px] text-faint">프로젝트나 세션을 선택하면 사용량과 부하를 볼 수 있습니다.</div>;
  }

  const summary = usage.summary;
  const buckets = summary?.buckets ?? [];
  const today = buckets[buckets.length - 1];
  const ctx = focused?.context;

  return (
    <div className="h-full space-y-5 overflow-y-auto p-3">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[12px] font-semibold text-text">프로젝트 사용량</span>
        <div className="flex items-center gap-1">
          <Button size="xs" variant="ghost" aria-label="프로젝트 사용량 자세히 보기" onClick={() => openUsage({ projects: [projectId] })}>
            자세히 보기 <ArrowRight size={12} />
          </Button>
          <Button
            size="xs"
            variant="ghost"
            aria-label="새로고침"
            onClick={() => {
              usage.reload();
              setRefresh((n) => n + 1);
            }}
          >
            <RefreshCw size={12} className={usage.loading || reading.loading ? "animate-spin" : ""} />
          </Button>
        </div>
      </div>

      {focusedKey && <ContextUsageSection key={focusedKey} sessionKey={focusedKey} refresh={refresh} active={active} onMeasured={setMeasured} />}

      {usage.error && !summary ? (
        <p className="text-[12px] text-faint">
          {usage.unsupported ? "Daemon을 업데이트하면 사용량 기록을 볼 수 있습니다." : usage.error}
        </p>
      ) : summary ? (
        <>
          <div className="rounded-lg border border-border bg-panel2/50 p-3">
            <div className="flex items-end justify-between gap-3">
              <div>
                <div className="text-[12px] text-faint">최근 7일</div>
                <div className="text-[20px] font-semibold leading-tight text-text" title={`${formatExact(summary.totals.total)} 토큰`}>
                  {formatCompact(summary.totals.total)}
                </div>
                <div className="mt-0.5 text-[12px] text-dim tabular-nums">
                  오늘 {formatCompact(today?.total ?? 0)} · 턴 {summary.totals.turns.toLocaleString("ko-KR")}
                </div>
              </div>
              <Sparkline values={buckets.map((b) => b.total)} width={112} height={38} label="최근 7일 일별 토큰 추이" />
            </div>
            {summary.coverage.inProgress && (
              <p className="mt-2 text-[12px] text-faint tabular-nums">
                세션 {summary.coverage.sessionsTotal}개 중 {summary.coverage.sessionsIngested}개 집계됨 · 집계 중…
              </p>
            )}
          </div>

          {!!focus.error && (
            <SessionLoadError label="현재 세션" at={focus.data?.at} retry={focus.again} />
          )}
          {focused && (
            <Section
              title="이 세션"
              action={
                <Button size="xs" variant="ghost" aria-label="이 세션의 사용량 자세히 보기" onClick={() => openUsage({ session: focused.key })}>
                  자세히 보기 <ArrowRight size={12} />
                </Button>
              }
            >
              <div className="space-y-2.5 rounded-lg border border-border p-3">
                <div className="flex items-baseline justify-between gap-2">
                  <span className="min-w-0 truncate text-[12px] text-dim">{focused.title || "제목 없는 세션"}</span>
                  <span className="shrink-0 text-[13px] font-semibold tabular-nums text-text" title={`${formatExact(focused.total)} 토큰`}>
                    {formatCompact(focused.total)}
                  </span>
                </div>
                <Breakdown m={focused} />
                {ctx && !measured && (
                  <div className="space-y-1 pt-1">
                    <div className="flex justify-between text-[12px]">
                      <span className="text-faint">컨텍스트 창 (마지막 턴)</span>
                      <span className="tabular-nums text-dim">
                        {ctx.limit ? `${formatCompact(ctx.used)} / ${formatCompact(ctx.limit)} · ${formatPercent(ctx.ratio)}` : `${formatCompact(ctx.used)} · 한도 알 수 없음`}
                      </span>
                    </div>
                    {ctx.limit && ctx.ratio !== undefined ? <Meter ratio={ctx.ratio} label={`컨텍스트 사용률 ${formatPercent(ctx.ratio)}`} /> : null}
                  </div>
                )}
                {focused.rollup && (
                  <p className="text-[12px] text-faint tabular-nums">
                    서브에이전트 {focused.descendants}개 포함 {formatCompact(focused.rollup.total)}
                  </p>
                )}
              </div>
            </Section>
          )}

          <Section title="많이 쓴 세션 · 7일">
            {!!topRead.error && <SessionLoadError label="상위 세션" at={topRead.data?.at} retry={topRead.again} />}
            {topRead.loading && <p role="status" className="text-[12px] text-dim">상위 세션 확인 중…</p>}
            {top?.length === 0 && !topRead.error && !topRead.loading && (
              <p className="text-[12px] text-faint">최근 7일에 기록된 사용량이 없습니다.</p>
            )}
            {!!top?.length && (
              <ol className="space-y-1">
                {top.map((r) => {
                  const total = r.rollup?.total ?? r.total;
                  const live = r.state === "live";
                  return (
                    <li key={r.key}>
                      <button
                        type="button"
                        disabled={!live}
                        onClick={(e) => openSession(r.key, targetFromPointer(e))}
                        onAuxClick={(e) => {
                          if (e.button === 1 && live) openSession(r.key, "other");
                        }}
                        className={cn("flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-[12px] transition-colors", live ? "hover:bg-panel2 cursor-pointer" : "opacity-70")}
                      >
                        <span className="min-w-0 truncate text-text">
                          {r.title || "제목 없는 세션"}
                          {r.state === "deleted" && <span className="ml-1.5 text-[12px] text-faint">삭제됨</span>}
                        </span>
                        <span className="shrink-0 tabular-nums text-dim" title={`${formatExact(total)} 토큰`}>
                          {formatCompact(total)}
                        </span>
                      </button>
                    </li>
                  );
                })}
              </ol>
            )}
          </Section>
        </>
      ) : (
        <p className="text-[12px] text-faint">사용량을 불러오는 중…</p>
      )}

      {load && (
        <div className="space-y-2 border-t border-border pt-3">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-text">
            <Cpu size={12} className="text-faint" /> Daemon · Provider 부하
          </div>
          <div className="grid grid-cols-2 gap-2">
            <MetricBox label="Daemon 메모리" value={formatKiB(load.load.daemonRSSKiB)} sub={`Heap ${formatKiB(load.load.heapAllocKiB)}`} />
            <MetricBox label="활성 스트림" value={String(load.load.liveStreams)} sub={`고루틴 ${load.load.goroutines}`} />
          </div>
          <div className="space-y-1.5">
            {load.load.providers.map((p) => (
              <div key={p.id} className="flex items-center justify-between gap-2 rounded-lg border border-border bg-panel2/50 px-2.5 py-2 text-[12px]">
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5 font-medium text-text">
                    <Server size={12} className="shrink-0 text-dim" />
                    <span className="truncate">{p.name}</span>
                  </div>
                  <div className="mt-0.5 font-mono text-[12px] text-faint">
                    세션 {p.totalSessions} · 실행 {p.activeSessions}
                    {p.rssKiB ? ` · ${formatKiB(p.rssKiB)}` : ""}
                  </div>
                </div>
                <Badge className={p.lifecycle === "running" ? "border-success/35 bg-success/10 text-success" : ""}>
                  <Activity size={10} /> {p.lifecycle === "running" ? "실행" : p.lifecycle}
                </Badge>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

function MetricBox({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-lg border border-border bg-panel2/60 p-2.5">
      <div className="text-[12px] text-faint">{label}</div>
      <div className="mt-0.5 font-mono text-[15px] font-bold text-text">{value}</div>
      {sub && <div className="mt-0.5 truncate text-[12px] text-dim">{sub}</div>}
    </div>
  );
}
