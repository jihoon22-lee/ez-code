import { useCallback, useEffect, useState } from "react";
import { Activity, Cpu, RefreshCw, Server } from "lucide-react";
import { api } from "../../lib/api";
import { targetFromPointer } from "../../lib/pane-layout";
import type { ProjectUsageResponse } from "../../lib/types";
import { cn, formatKiB, formatTokens, statusMeta } from "../../lib/utils";
import { useUI } from "../../store/ui-store";
import { Badge, Button } from "../../ui/primitives";

export function UsageLoadPanel({ projectId }: { projectId: string }) {
  const openSession = useUI((s) => s.openSession);
  const [data, setData] = useState<ProjectUsageResponse | null>(null);
  const [loading, setLoading] = useState(false);

  const load = useCallback(async () => {
    if (!projectId) return;
    setLoading(true);
    try {
      const res = await api<ProjectUsageResponse>(`/api/projects/${encodeURIComponent(projectId)}/usage`);
      setData(res);
    } catch {
      setData(null);
    } finally {
      setLoading(false);
    }
  }, [projectId]);

  useEffect(() => {
    void load();
  }, [load]);

  if (!projectId) {
    return <div className="p-4 text-[12.5px] text-faint">프로젝트나 세션을 선택하면 사용량과 부하를 볼 수 있습니다.</div>;
  }

  return (
    <div className="h-full overflow-y-auto p-3 space-y-4">
      <div className="flex items-center justify-between">
        <span className="text-[12px] font-semibold text-text">프로젝트 토큰 사용량</span>
        <Button size="xs" variant="ghost" onClick={() => void load()} disabled={loading}>
          <RefreshCw size={12} className={loading ? "animate-spin" : ""} /> 새로고침
        </Button>
      </div>

      {data && (
        <>
          {/* Totals Summary Cards */}
          <div className="grid grid-cols-2 gap-2">
            <MetricBox label="총 토큰" value={formatTokens(data.totals.totalTokens)} sub={`입력 ${formatTokens(data.totals.inputTokens)} · 출력 ${formatTokens(data.totals.outputTokens)}`} />
            <MetricBox label="캐시 읽기" value={formatTokens(data.totals.cacheReadTokens)} sub={data.totals.reasoningTokens > 0 ? `추론 ${formatTokens(data.totals.reasoningTokens)}` : `비용 $${data.totals.cost.toFixed(4)}`} />
          </div>

          {/* Per-Session Token Breakdown */}
          <div className="space-y-1.5">
            <div className="text-[11px] font-semibold uppercase tracking-wider text-faint">
              세션별 사용량 ({data.sessions.length})
            </div>
            {data.sessions.length === 0 ? (
              <div className="text-[12px] text-faint py-2">기록된 세션이 없습니다.</div>
            ) : (
              <div className="space-y-1.5">
                {data.sessions.map((s) => {
                  const meta = statusMeta(s.status);
                  return (
                    <button
                      key={s.key}
                      type="button"
                      onClick={(e) => openSession(s.key, targetFromPointer(e))}
                      onAuxClick={(e) => { if (e.button === 1) openSession(s.key, "other"); }}
                      className="w-full text-left rounded-lg bg-panel2/60 border border-border hover:border-border2 p-2.5 space-y-1 cursor-pointer transition-colors"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="flex items-center gap-1.5 min-w-0">
                          <span className={cn("h-1.5 w-1.5 rounded-full shrink-0", meta.dotClass)} />
                          <span className="text-[12px] font-medium text-text truncate">{s.title || "세션"}</span>
                        </span>
                        <span className="text-[11.5px] font-mono text-accent shrink-0">
                          {formatTokens(s.totalTokens)}
                        </span>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[10.5px] font-mono text-faint">
                        <span>{s.providerName || s.provider}</span>
                        {s.model && <span className="truncate max-w-[140px]">· {s.model}</span>}
                        {s.contextItems > 0 && <span>· 컨텍스트 {s.contextItems}</span>}
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          {/* Daemon & Provider Load */}
          <div className="space-y-2 pt-2 border-t border-border">
            <div className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-faint">
              <Cpu size={12} /> Daemon · Provider 부하
            </div>
            <div className="grid grid-cols-2 gap-2">
              <MetricBox label="Daemon 메모리" value={formatKiB(data.load.daemonRSSKiB)} sub={`Heap ${formatKiB(data.load.heapAllocKiB)}`} />
              <MetricBox label="활성 스트림" value={String(data.load.liveStreams)} sub={`고루틴 ${data.load.goroutines}`} />
            </div>
            <div className="space-y-1.5">
              {data.load.providers.map((p) => (
                <div key={p.id} className="flex items-center justify-between gap-2 px-2.5 py-2 rounded-lg bg-panel2/50 border border-border text-[11.5px]">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 font-medium text-text">
                      <Server size={12} className="text-dim shrink-0" />
                      <span className="truncate">{p.name}</span>
                    </div>
                    <div className="text-[10.5px] font-mono text-faint mt-0.5">
                      세션 {p.totalSessions} · 실행 {p.activeSessions}
                      {p.rssKiB ? ` · ${formatKiB(p.rssKiB)}` : ""}
                    </div>
                  </div>
                  <Badge className={p.lifecycle === "running" ? "text-success border-success/35 bg-success/10" : ""}>
                    <Activity size={10} /> {p.lifecycle === "running" ? "실행" : p.lifecycle}
                  </Badge>
                </div>
              ))}
            </div>
          </div>
        </>
      )}
    </div>
  );
}

function MetricBox({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-lg bg-panel2/60 border border-border p-2.5">
      <div className="text-[11px] text-faint">{label}</div>
      <div className="text-[15px] font-bold font-mono text-text mt-0.5">{value}</div>
      {sub && <div className="text-[10.5px] text-dim mt-0.5 truncate">{sub}</div>}
    </div>
  );
}
