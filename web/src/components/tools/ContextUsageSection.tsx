import { useEffect, useRef, useState } from "react";
import { api, ApiError } from "../../lib/api";
import {
  CONTEXT_USAGE_TERMS as T,
  contextBar,
  contextUsageVisible,
  percentLabel,
  runEnded,
  shouldAskContextUsage,
  topBuckets,
  type ContextUsage,
} from "../../lib/context-usage";
import { isRunningStatus } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { formatCompact, formatExact } from "../../ui/charts/chart-math";

// Provider processes that refused (409): not asked again until they restart.
const refused = new Set<string>();

type Load = { key: string; usage?: ContextUsage; error?: string };

/**
 * The focused session's context window: measured against the limit, where
 * the automatic compaction starts, and the largest parts. Read when the
 * session is opened, after each run and on the panel's refresh; shown only
 * where the session's Provider serves it.
 */
export function ContextUsageSection({
  sessionKey,
  refresh,
  active = true,
  onMeasured,
}: {
  sessionKey: string;
  refresh: number;
  active?: boolean;
  /** Told whether this section shows the Provider's own measurement. */
  onMeasured?: (shown: boolean) => void;
}) {
  const session = useAppStore((s) => s.sessionsByKey[sessionKey]);
  const provider = useAppStore((s) => (session ? s.providers.find((p) => p.id === session.provider) : undefined));
  const features = useAppStore((s) => s.features);
  const [load, setLoad] = useState<Load | null>(null);
  const [runs, setRuns] = useState(0);

  // A run's end is the signal to read again; no timer.
  const status = session?.status;
  const previous = useRef(status);
  useEffect(() => {
    if (runEnded(previous.current, status, isRunningStatus)) setRuns((n) => n + 1);
    previous.current = status;
  }, [status]);

  const ask = shouldAskContextUsage(features, provider, refused);
  const providerKey = provider ? `${provider.id}:${provider.epoch}` : "";
  const key = JSON.stringify([sessionKey, providerKey]);
  useEffect(() => {
    if (!ask || !active) return;
    const controller = new AbortController();
    api<ContextUsage>(`/api/sessions/${encodeURIComponent(sessionKey)}/context-usage`, { signal: controller.signal })
      .then((usage) => {
        if (!controller.signal.aborted) setLoad({ key, usage });
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        if (err instanceof ApiError && err.status === 409) {
          refused.add(providerKey);
          setLoad(null);
          return;
        }
        setLoad({ key, error: err instanceof ApiError ? err.message : undefined });
      });
    return () => controller.abort();
  }, [ask, active, sessionKey, providerKey, key, runs, refresh]);

  const current = load?.key === key ? load : null;
  const capability = provider?.capabilities?.contextUsage;
  const visible = ask && contextUsageVisible(capability, Boolean(current?.usage));
  const measured = visible && Boolean(current?.usage);
  useEffect(() => {
    onMeasured?.(measured);
    return () => onMeasured?.(false);
  }, [measured, onMeasured]);
  if (!visible) return null;

  return (
    <section aria-label={T.title} data-context-usage className="space-y-2">
      <h3 className="text-[12px] font-semibold text-text">{T.title}</h3>
      <div className="space-y-2.5 rounded-lg border border-border p-3">
        {current?.usage ? (
          <UsageBody usage={current.usage} />
        ) : current ? (
          <p className="text-[12px] text-faint">
            {T.unavailable}
            {current.error ? ` · ${current.error}` : ""}
          </p>
        ) : (
          <p className="text-[12px] text-faint">{T.loading}</p>
        )}
      </div>
    </section>
  );
}

function UsageBody({ usage }: { usage: ContextUsage }) {
  const { measured, limit, compactionTrigger } = usage.window;
  const bar = contextBar(usage);
  const parts = topBuckets(usage);
  const tone = bar.over || (bar.ratio ?? 0) >= 0.9 ? "var(--red)" : (bar.ratio ?? 0) >= 0.7 ? "var(--yellow)" : "var(--series-1)";
  const fill = bar.ratio === undefined ? 0 : Math.min(1, bar.ratio);
  return (
    <>
      <div className="flex items-baseline justify-between gap-2 text-[12px]">
        <span className="text-faint">측정값 / 한도</span>
        <span className="tabular-nums text-text" title={`${formatExact(measured)} / ${limit > 0 ? formatExact(limit) : "?"} 토큰`}>
          {limit > 0 ? `${formatCompact(measured)} / ${formatCompact(limit)} · ${percentLabel(bar.ratio ?? 0)}` : `${formatCompact(measured)} · ${T.noLimit}`}
        </span>
      </div>
      {bar.ratio !== undefined && (
        <div
          role="meter"
          aria-label={`${T.title} ${percentLabel(bar.ratio)}`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(fill * 100)}
          className="relative h-1.5 w-full rounded-full"
          style={{ background: "color-mix(in srgb, var(--series-1) 16%, transparent)" }}
        >
          <div className="h-full rounded-full" style={{ width: `${Math.max(fill > 0 ? 2 : 0, fill * 100)}%`, background: tone }} />
          {bar.trigger !== undefined && (
            <span aria-hidden className="absolute -top-0.5 h-2.5 w-0.5 rounded-full bg-dim" style={{ left: `calc(${bar.trigger * 100}% - 1px)` }} />
          )}
        </div>
      )}
      {(bar.trigger !== undefined || usage.compactionCount > 0) && (
        <p className="flex flex-wrap gap-x-3 gap-y-0.5 text-[12px] text-dim tabular-nums">
          {bar.trigger !== undefined && compactionTrigger !== undefined && (
            <span title={`${formatExact(compactionTrigger)} 토큰`}>
              <span aria-hidden className="mr-1 inline-block h-2 w-0.5 rounded-full bg-dim align-middle" />
              {T.trigger} {formatCompact(compactionTrigger)}
            </span>
          )}
          {usage.compactionCount > 0 && (
            <span>
              {T.compactions} {usage.compactionCount.toLocaleString("ko-KR")}회
            </span>
          )}
        </p>
      )}
      {parts.length > 0 && (
        <div className="space-y-1 border-t border-border pt-2 text-[12px]">
          <div className="flex items-center justify-between gap-2 text-[12px] text-faint">
            <span>{T.parts}</span>
            <span className="tabular-nums" title={`${formatExact(usage.estimatedTotal)} 토큰`}>
              {T.estimated} {formatCompact(usage.estimatedTotal)}
            </span>
          </div>
          <ul aria-label={T.parts} className="space-y-1">
            {parts.map((b) => (
              <li key={b.id} className="flex items-center justify-between gap-2">
                <span className="min-w-0 truncate text-dim">{b.label}</span>
                <span className="shrink-0 tabular-nums text-text" title={`${formatExact(b.tokens)} 토큰 · ${b.count.toLocaleString("ko-KR")}개`}>
                  {formatCompact(b.tokens)} <span className="text-faint">· {percentLabel(b.share)}</span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </>
  );
}
