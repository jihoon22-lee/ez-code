// How long an answer took and how fast it came: in a few words for the line
// above it, and in full below that line for who asks.
import { useEffect, useRef, useState, type ReactNode } from "react";
import { formatDurationShort, formatLatencyMs, formatTokPerSec, type LiveStreamTiming, type TurnPerformance } from "../../lib/performance";
import { cn, formatTokens } from "../../lib/utils";

/** What is known while the answer is written. */
export function LivePerformance({ liveTiming, created }: { liveTiming?: LiveStreamTiming; created?: number }) {
  const [now, setNow] = useState(() => Date.now());
  const seenAt = useRef(now);
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, []);

  const start = created || liveTiming?.startedAt || seenAt.current;
  const firstTokenAt = liveTiming?.firstTokenAt;
  const genMs = firstTokenAt ? Math.max(0, now - firstTokenAt) : 0;
  const chars = liveTiming?.chars ?? 0;
  const words: string[] = [];
  if (firstTokenAt && firstTokenAt >= start) words.push(`TTFT ${formatLatencyMs(firstTokenAt - start)}`);
  // Rough live preview throughput (~4 chars/token) until final usage tokens arrive.
  if (chars >= 16 && genMs >= 300) words.push(formatTokPerSec(chars / 4 / (genMs / 1000), true));
  if (now - start >= 1000) words.push(`${Math.floor((now - start) / 1000)}s`);
  if (words.length === 0) return null;
  return (
    <span data-live-perf title="스트리밍 중에는 글자 수로 속도를 추정합니다. 완료 후에는 확인 가능한 토큰과 시간을 사용합니다.">
      {words.join(" · ")}
    </span>
  );
}

/** "TTFT 1.2s · 45 tok/s · 12s", or nothing when no time is known. */
export function performanceWords(perf: TurnPerformance): string {
  const words: string[] = [];
  if (perf.ttftMs !== undefined) words.push(`TTFT ${perf.ttftSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttftMs)}`);
  if (perf.tokPerSec !== undefined) words.push(formatTokPerSec(perf.tokPerSec, perf.tokPerSecSource === "estimated"));
  if (perf.durationMs > 0) words.push(formatDurationShort(perf.durationMs));
  return words.join(" · ");
}

export function PerformanceButton({ perf, open, onToggle, className }: { perf: TurnPerformance; open: boolean; onToggle: () => void; className?: string }) {
  const words = performanceWords(perf);
  const estimated = perf.tokPerSecSource === "estimated";
  const about = [
    perf.ttftMs !== undefined ? `TTFT (첫 토큰) · ${perf.ttftSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttftMs)}` : "TTFT 측정 불가 (과거/가져온 기록)",
    ...(perf.ttfaMs !== undefined && perf.ttfaMs !== perf.ttftMs ? [`TTFA (첫 답변) · ${perf.ttfaSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttfaMs)}`] : []),
    ...(perf.tokPerSec !== undefined
      ? [`생성 속도 · ${formatTokPerSec(perf.tokPerSec, estimated)} (${estimated ? "모델 시간 기준 추정" : "TTFT·도구 시간 제외 실측"})`]
      : []),
    ...(perf.durationMs > 0 ? [`총 소요 · ${formatDurationShort(perf.durationMs)} (모델 ${formatDurationShort(perf.modelMs)} · 도구 ${formatDurationShort(perf.toolMs)})`] : []),
  ];
  return (
    <button
      type="button"
      data-turn-perf
      data-perf-source={perf.source}
      data-rate-source={perf.tokPerSecSource}
      data-ttft-source={perf.ttftSource}
      data-ttfa-source={perf.ttfaSource}
      aria-label={`응답 성능 상세 · ${words}`}
      aria-expanded={open}
      onClick={onToggle}
      title={about.join("\n")}
      className={className}
    >
      {words}
    </button>
  );
}

export function PerformanceDetail({ perf }: { perf: TurnPerformance }) {
  const estimated = perf.tokPerSecSource === "estimated";
  const share = (ms: number) => `${perf.durationMs > 0 ? Math.min(100, (ms / perf.durationMs) * 100) : 0}%`;
  const ofModel = Math.max(0, perf.modelMs - perf.waitMs);
  const facts: [name: string, value: string][] = [
    ["TTFT (첫 토큰)", perf.ttftMs !== undefined ? (perf.ttftSource === "estimated" ? "~" : "") + formatLatencyMs(perf.ttftMs) : "N/A"],
    ["TTFA (첫 답변)", perf.ttfaMs !== undefined ? (perf.ttfaSource === "estimated" ? "~" : "") + formatLatencyMs(perf.ttfaMs) : "N/A"],
    [estimated ? "평균 속도 (추정)" : "생성 속도", formatTokPerSec(perf.tokPerSec, estimated)],
    ["총 소요 시간", formatDurationShort(perf.durationMs)],
  ];
  return (
    <section data-turn-perf-detail aria-label="응답 성능 상세" className="pt-1 pb-3 space-y-2 text-12 text-dim">
      <dl className="flex flex-wrap gap-x-8 gap-y-2">
        {facts.map(([name, value]) => (
          <div key={name}>
            <dt>{name}</dt>
            <dd className="text-13 tabular-nums text-text">{value}</dd>
          </div>
        ))}
      </dl>
      {perf.durationMs > 0 && (
        <>
          <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-panel3" aria-hidden>
            <div className="bg-warning" style={{ width: share(perf.waitMs) }} />
            <div className="bg-accent" style={{ width: share(ofModel) }} />
            <div className="bg-cyan" style={{ width: share(perf.toolMs) }} />
          </div>
          <div className="flex flex-wrap gap-x-4 gap-y-0.5 tabular-nums">
            {perf.waitMs > 0 && <Part color="bg-warning">누적 대기 {formatLatencyMs(perf.waitMs)}</Part>}
            <Part color="bg-accent">모델 생성 {formatDurationShort(ofModel)}</Part>
            <Part color="bg-cyan">도구 실행 {formatDurationShort(perf.toolMs)}</Part>
          </div>
        </>
      )}
      <p className="tabular-nums">
        {perf.stepCount}단계{perf.genTokens > 0 ? ` · 생성 ${formatTokens(perf.genTokens)} tok` : ""} ·{" "}
        {!perf.tokPerSecSource ? "속도 측정 불가" : estimated ? "생성 속도 추정" : "생성 속도 실측"}
      </p>
    </section>
  );
}

function Part({ color, children }: { color: string; children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span className={cn("h-1.5 w-1.5 rounded-full", color)} />
      {children}
    </span>
  );
}
