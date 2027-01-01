import { pendingOffersResend, pendingStatusLabel, type PendingState } from "../lib/pending-status";
import { createContext, lazy, memo, startTransition, Suspense, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import {
  AlertTriangle,
  Brain,
  Check,
  ChevronDown,
  ChevronRight,
  CircleStop,
  Copy,
  FileCode2,
  FileDiff,
  FileSearch,
  Gauge,
  Globe,
  History,
  Layers,
  MoreHorizontal,
  RotateCcw,
  Sparkles,
  Square,
  Terminal,
  Volume2,
  Wrench,
  X,
} from "lucide-react";
import { copyTurn } from "../lib/turn-actions";
import { writeClipboard, type CopyFormat } from "../lib/conversation-actions";
import { buildTurnMenu } from "../lib/menus/conversation-menus";
import {
  attachmentName,
  CUT_RUN,
  INTERRUPTED,
  partFailed,
  stoppedCallOutput,
  stoppedCalls,
  type StoppedCallKind,
  type SurfaceSummary,
} from "../lib/conversation-format";
import {
  buildAssistantTimeline,
  classifyToolPart,
  commandOf,
  countDiffLines,
  formatClusterSummaryParts,
  stepPreviewLabel,
  type ClusterSummary,
  type StepItem,
} from "../lib/tool-grouping";
import { workspaceFolder } from "../lib/file-link";
import { hasInlineUIFences, splitInlineUISegments } from "../lib/inline-ui";
import { extractFencedLangs, getWorkerCachedMarkdownHtml, putWorkerCachedMarkdownHtml, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import { hasMarkdownWorkerSupport, renderMarkdownInWorker } from "../lib/markdown-worker-client";
import { formatDurationShort, formatLatencyMs, formatTokPerSec, type LiveStreamTiming, type TurnPerformance } from "../lib/performance";
import type { GroupedTurn } from "../lib/turn-grouping";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "../lib/types";
import type { ScopedSurface } from "../lib/scoped-surfaces";
import { useT } from "../lib/use-t";
import { cn, formatClockTime, formatTokens } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { countRender } from "../lib/render-probe";
import { EzMark } from "../ui/brand";
import { AttentionCard } from "./AttentionCard";
import type { InlineCardActionEvent } from "./A2UIInteractiveBlocks";
import { RichCard } from "./RichCard";
import { SurfaceChip } from "./SurfaceChip";
import { BackgroundButton, ShellOutput, type ShellBackground } from "./ShellToolLive";

const LazyMermaidDiagram = lazy(() => import("./MermaidDiagram"));

function toRelativePath(rawPath: string | undefined, workspaceDir?: string): string {
  if (!rawPath) return "";
  const folder = workspaceDir?.replace(/\/+$/, "");
  return folder && rawPath.startsWith(`${folder}/`) ? rawPath.slice(folder.length + 1) : rawPath;
}

// Split long streaming markdown into stable completed prefix blocks + live tail
// so completed paragraphs & fenced code blocks don't re-parse on every 50ms delta.
function splitStreamingMarkdown(source: string): [string, string] {
  if (source.length < 400) return ["", source];
  let inFence = false;
  let lastSafeBreak = -1;
  const lines = source.split("\n");
  let offset = 0;
  for (let i = 0; i < lines.length - 1; i++) {
    const line = lines[i];
    if (/^```/.test(line.trimStart())) {
      inFence = !inFence;
    }
    offset += line.length + 1;
    if (!inFence && line.trim() === "" && i < lines.length - 2) {
      lastSafeBreak = offset;
    }
  }
  if (lastSafeBreak <= 0) return ["", source];
  return [source.slice(0, lastSafeBreak), source.slice(lastSafeBreak)];
}

/** Rendered Markdown. A file it names opens in the Workspace, and so does a command that is run. */
export const MarkdownChunk = memo(function MarkdownChunk({
  text,
  workspaceId,
  skipHighlight,
  streaming,
  className = "text-[14px]",
}: {
  text: string;
  workspaceId: string;
  skipHighlight?: boolean;
  streaming?: boolean;
  className?: string;
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const runInTerminal = useUI((s) => s.runInTerminal);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const folder = useAppStore((s) => workspaceFolder(s.projects, workspaceId));
  const [shikiRev, setShikiRev] = useState(0);
  const [workerResult, setWorkerResult] = useState<{ key: string; html: string } | null>(null);
  const fencedLangs = useMemo(() => (text.includes("```") || text.includes("~~~") ? extractFencedLangs(text) : null), [text]);
  const maxHighlightChars = reducedMotion ? 16_000 : undefined;
  const workerKey = `${skipHighlight ? 1 : 0}:${maxHighlightChars ?? 0}:${folder ?? ""}\u0000${text}`;
  const workerCached = !streaming && !skipHighlight ? getWorkerCachedMarkdownHtml(text, { maxHighlightChars, folder }) : undefined;
  // Offload uncached fenced code blocks (Shiki tokenization) or oversized prose
  // to the dedicated Web Worker so syntax highlighting never blocks typing frames.
  const shouldOffload =
    !streaming &&
    !skipHighlight &&
    !workerCached &&
    hasMarkdownWorkerSupport() &&
    Boolean((fencedLangs && fencedLangs.size > 0) || text.length >= 6_000);

  useEffect(() => {
    if (!shouldOffload) return;
    const controller = new AbortController();
    void renderMarkdownInWorker(text, { folder, maxHighlightChars }, controller.signal).then((rendered) => {
      if (controller.signal.aborted || !rendered) return;
      putWorkerCachedMarkdownHtml(text, rendered, { folder, maxHighlightChars });
      startTransition(() => {
        setWorkerResult({ key: workerKey, html: rendered });
      });
    });
    return () => controller.abort();
  }, [shouldOffload, text, folder, maxHighlightChars, workerKey]);

  useEffect(() => {
    // When the worker handles Shiki highlighting, main-thread Shiki doesn't need to wake up.
    if (shouldOffload || !fencedLangs || fencedLangs.size === 0 || skipHighlight) return;
    let idleId: number | null = null;
    let timerId: number | null = null;
    const trigger = () => {
      if (!reducedMotion) {
        setShikiRev((r) => r + 1);
        return;
      }
      // In CPU Saver Mode, defer post-load syntax highlighting to an idle slot
      // so scrolling or typing frames aren't preempted.
      if (idleId !== null || timerId !== null) return;
      const ric = (window as unknown as { requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number }).requestIdleCallback;
      if (typeof ric === "function") {
        idleId = ric(() => {
          idleId = null;
          setShikiRev((r) => r + 1);
        }, { timeout: 250 });
      } else {
        timerId = window.setTimeout(() => {
          timerId = null;
          setShikiRev((r) => r + 1);
        }, 80);
      }
    };
    const unsub = subscribeShikiReady(trigger, fencedLangs);
    return () => {
      unsub();
      const cic = (window as unknown as { cancelIdleCallback?: (id: number) => void }).cancelIdleCallback;
      if (idleId !== null && typeof cic === "function") cic(idleId);
      if (timerId !== null) window.clearTimeout(timerId);
    };
  }, [shouldOffload, fencedLangs, skipHighlight, reducedMotion]);

  const html = useMemo(() => {
    if (workerCached) return workerCached;
    if (workerResult && workerResult.key === workerKey) return workerResult.html;
    return renderMarkdownHtml(
      text,
      { skipHighlight: skipHighlight || shouldOffload, maxHighlightChars, folder, streaming },
    );
    // shikiRev is not read: the highlighter loads outside React, and its revision renders the text again once it is ready.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [text, shikiRev, skipHighlight, shouldOffload, maxHighlightChars, folder, streaming, workerCached, workerResult, workerKey]);

  const onClick = useCallback((e: React.MouseEvent<HTMLDivElement>) => {
    const target = e.target as HTMLElement | null;
    if (!target) return;

    const fileBtn = target.closest<HTMLButtonElement>("[data-file-path]");
    if (fileBtn) {
      const path = fileBtn.dataset.filePath;
      const line = fileBtn.dataset.fileLine ? Number(fileBtn.dataset.fileLine) : undefined;
      if (path && workspaceId) {
        jumpToFile(workspaceId, path, { line: Number.isFinite(line) ? line : undefined });
      }
      return;
    }

    const runBtn = target.closest<HTMLButtonElement>("[data-run-code]");
    if (runBtn) {
      const block = runBtn.closest(".ez-code-block");
      const code = (block?.querySelector("pre")?.textContent ?? "").trim();
      if (code && workspaceId) {
        runInTerminal(workspaceId, code);
        toast("터미널에 명령을 전달했습니다", "info");
      }
      return;
    }

    const copyBtn = target.closest<HTMLButtonElement>("[data-copy-code]");
    if (copyBtn) {
      const block = copyBtn.closest(".ez-code-block");
      const code = block?.querySelector("pre")?.textContent ?? "";
      if (!code) return;
      void writeClipboard(code, "코드 복사").then((ok) => {
        if (!ok) return;
        copyBtn.textContent = "복사됨";
        window.setTimeout(() => { copyBtn.textContent = "복사"; }, 1400);
      });
    }
  }, [workspaceId, jumpToFile, runInTerminal]);

  return (
    <div
      className={cn("prose-ez", className)}
      onClick={onClick}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
});

function InlineA2UIFallback({ raw, error, incomplete }: { raw: string; error?: string; incomplete?: boolean }) {
  const [showRaw, setShowRaw] = useState(false);
  if (incomplete) {
    return (
      <div
        data-inline-a2ui="loading"
        className="my-2 rounded-lg border border-border bg-panel2/40 px-3 py-2.5 text-[12px] text-dim flex items-center gap-2"
      >
        <Layers size={13} className="text-accent animate-pulse shrink-0" />
        <span>A2UI 카드 구성 중…</span>
      </div>
    );
  }
  return (
    <div data-inline-a2ui="error" className="my-2 rounded-lg border border-warning/40 bg-warning/8 p-2.5 space-y-1.5 text-[12px]">
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-warning font-medium">
          <AlertTriangle size={13} className="shrink-0" />
          <span>{error || "A2UI 카드를 표시하지 못했습니다."}</span>
        </span>
        <button
          type="button"
          onClick={() => setShowRaw((s) => !s)}
          className="text-dim hover:text-text underline cursor-pointer shrink-0"
        >
          {showRaw ? "원본 숨기기" : "원본 보기"}
        </button>
      </div>
      {showRaw && (
        <pre className="p-2 rounded bg-code-bg border border-border text-[12px] font-mono text-dim overflow-x-auto whitespace-pre-wrap max-h-60">
          {raw}
        </pre>
      )}
    </div>
  );
}

const MarkdownBlock = memo(function MarkdownBlock({
  text,
  workspaceId,
  skipHighlight,
  streaming,
  onInlineAction,
}: {
  text: string;
  workspaceId: string;
  skipHighlight?: boolean;
  streaming?: boolean;
  onInlineAction?: (event: InlineCardActionEvent) => void;
}) {
  // Keep completed inline a2ui entries referentially stable across streaming
  // deltas so React.memo(RichCard) does not re-render finished cards every tick.
  const entryCacheRef = useRef<Map<string, GeneratedSurfaceEntry>>(new Map());
  const segments = useMemo(() => {
    if (!hasInlineUIFences(text)) return null;
    const rawSegs = splitInlineUISegments(text, Boolean(streaming));
    const prevCache = entryCacheRef.current;
    const nextCache = new Map<string, GeneratedSurfaceEntry>();
    const wrapped = rawSegs.map((seg, idx) => {
      if (seg.kind !== "a2ui" || seg.incomplete || !seg.document) {
        return { seg, entry: null as GeneratedSurfaceEntry | null };
      }
      const cacheKey = `${idx}:${seg.raw}`;
      let entry = prevCache.get(cacheKey);
      if (!entry) {
        entry = {
          id: `inline-a2ui-${idx}`,
          session: "",
          message: "",
          kind: seg.document.kind,
          title: seg.document.title,
          fallback: seg.document.fallback,
          state: "ready",
          created: 0,
          document: seg.document,
        };
      }
      nextCache.set(cacheKey, entry);
      return { seg, entry };
    });
    entryCacheRef.current = nextCache;
    return wrapped;
  }, [text, streaming]);

  if (segments) {
    const lastIdx = segments.length - 1;
    return (
      <>
        {segments.map(({ seg, entry }, idx) => {
          if (seg.kind === "markdown") {
            if (streaming && idx === lastIdx) {
              const [prefix, tail] = splitStreamingMarkdown(seg.text);
              if (prefix) {
                return (
                  <span key={`md:${idx}`}>
                    <MarkdownChunk text={prefix} workspaceId={workspaceId} skipHighlight={skipHighlight} streaming />
                    {tail ? <MarkdownChunk text={tail} workspaceId={workspaceId} skipHighlight={skipHighlight} streaming /> : null}
                  </span>
                );
              }
            }
            return (
              <MarkdownChunk
                key={`md:${idx}`}
                text={seg.text}
                workspaceId={workspaceId}
                skipHighlight={skipHighlight}
                streaming={streaming && idx === lastIdx}
              />
            );
          }
          if (seg.kind === "mermaid") {
            return (
              <Suspense
                key={`mmd:${idx}`}
                fallback={
                  <div className="my-2 rounded-lg border border-border bg-panel2/40 px-3 py-2.5 text-[12px] text-faint">
                    다이어그램 불러오는 중…
                  </div>
                }
              >
                <LazyMermaidDiagram source={seg.source} incomplete={seg.incomplete} />
              </Suspense>
            );
          }
          if (seg.incomplete || !entry) {
            return <InlineA2UIFallback key={`a2ui:${idx}`} raw={seg.raw} error={seg.error} incomplete={seg.incomplete} />;
          }
          return <RichCard key={`a2ui:${idx}`} entry={entry} workspaceId={workspaceId} inline onInlineAction={onInlineAction} />;
        })}
      </>
    );
  }

  if (!streaming) {
    return <MarkdownChunk text={text} workspaceId={workspaceId} skipHighlight={skipHighlight} />;
  }
  const [prefix, tail] = splitStreamingMarkdown(text);
  if (!prefix) {
    return <MarkdownChunk text={tail} workspaceId={workspaceId} skipHighlight={skipHighlight} streaming />;
  }
  return (
    <>
      <MarkdownChunk text={prefix} workspaceId={workspaceId} skipHighlight={skipHighlight} streaming />
      {tail ? <MarkdownChunk text={tail} workspaceId={workspaceId} skipHighlight={skipHighlight} streaming /> : null}
    </>
  );
});

function LiveElapsedBadge({
  active,
  empty,
  liveTiming,
  created,
}: {
  active: boolean;
  /** Nothing of the reply is there yet. */
  empty: boolean;
  liveTiming?: LiveStreamTiming;
  created?: number;
}) {
  const reducedMotion = useUI((s) => s.reducedMotion);
  const [now, setNow] = useState(() => Date.now());
  const localStartRef = useRef<number>(0);
  useEffect(() => {
    if (!active) {
      localStartRef.current = 0;
      return;
    }
    localStartRef.current = Date.now();
    setNow(Date.now());
    // In CPU Saver Mode, tick at 1 Hz instead of 4 Hz to reduce idle React work.
    const id = window.setInterval(() => {
      setNow(Date.now());
    }, reducedMotion ? 1000 : 250);
    return () => window.clearInterval(id);
  }, [active, reducedMotion]);

  if (!active) return null;
  const start = created || liveTiming?.startedAt || localStartRef.current;
  const elapsedMs = start > 0 ? Math.max(0, now - start) : 0;
  const firstTokenAt = liveTiming?.firstTokenAt;
  const ttftMs = firstTokenAt && start > 0 && firstTokenAt >= start ? firstTokenAt - start : undefined;
  const genMs = firstTokenAt ? Math.max(0, now - firstTokenAt) : 0;
  const chars = liveTiming?.chars ?? 0;
  // Rough live preview throughput (~4 chars/token) until final usage tokens arrive.
  const liveEstTps = chars >= 16 && genMs >= 300 ? (chars / 4) / (genMs / 1000) : undefined;

  if (elapsedMs < 300 && ttftMs === undefined) return null;
  const parts: string[] = [];
  if (ttftMs !== undefined) {
    parts.push(`TTFT ${formatLatencyMs(ttftMs)}`);
  } else if (empty && elapsedMs >= 500) {
    // A page opened into a running reply did not see its first token.
    parts.push("모델 응답 대기");
  }
  if (liveEstTps !== undefined) {
    parts.push(formatTokPerSec(liveEstTps, true));
  }
  if (elapsedMs >= 1000) {
    parts.push(`${(elapsedMs / 1000).toFixed(elapsedMs < 10_000 ? 1 : 0)}s`);
  }
  if (parts.length === 0) return null;
  return (
    <span
      data-live-perf
      className="text-[12px] font-mono tabular-nums text-status-running shrink-0 whitespace-nowrap"
      title="스트리밍 중에는 글자 수로 속도를 추정합니다. 완료 후에는 확인 가능한 토큰과 시간을 사용합니다."
    >
      {parts.join(" · ")}
    </span>
  );
}

function TurnPerformanceBadge({
  perf,
  open,
  onToggle,
}: {
  perf: TurnPerformance;
  open: boolean;
  onToggle: () => void;
}) {
  const estimated = perf.tokPerSecSource === "estimated";
  const summaryParts: string[] = [];
  if (perf.ttftMs !== undefined) summaryParts.push(`TTFT ${perf.ttftSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttftMs)}`);
  if (perf.tokPerSec !== undefined) summaryParts.push(formatTokPerSec(perf.tokPerSec, estimated));
  if (perf.durationMs > 0) summaryParts.push(formatDurationShort(perf.durationMs));
  if (summaryParts.length === 0) return null;

  const tooltipLines = [
    perf.ttftMs !== undefined ? `TTFT (첫 토큰) · ${perf.ttftSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttftMs)}` : "TTFT 측정 불가 (과거/가져온 기록)",
    ...(perf.ttfaMs !== undefined && perf.ttfaMs !== perf.ttftMs ? [`TTFA (첫 답변) · ${perf.ttfaSource === "estimated" ? "~" : ""}${formatLatencyMs(perf.ttfaMs)}`] : []),
    ...(perf.tokPerSec !== undefined
      ? [`생성 속도 · ${formatTokPerSec(perf.tokPerSec, estimated)} (${estimated ? "모델 시간 기준 추정" : "TTFT·도구 시간 제외 실측"})`]
      : []),
    ...(perf.durationMs > 0 ? [`총 소요 · ${formatDurationShort(perf.durationMs)} (모델 ${formatDurationShort(perf.modelMs)} · 도구 ${formatDurationShort(perf.toolMs)})`] : []),
    "응답 성능 상세 보기",
  ];

  return (
    <button
      type="button"
      data-turn-perf
      data-perf-source={perf.source}
      data-rate-source={perf.tokPerSecSource}
      data-ttft-source={perf.ttftSource}
      data-ttfa-source={perf.ttfaSource}
      aria-label={`응답 성능 상세 · ${summaryParts.join(" · ")}`}
      aria-expanded={open}
      onClick={onToggle}
      title={tooltipLines.join("\n")}
      className={cn(
        "inline-flex items-center justify-center gap-1 px-1 py-0.5 pointer-coarse:max-sm:size-[38px] rounded text-[12px] font-mono tabular-nums whitespace-nowrap shrink-0 cursor-pointer transition-colors",
        open ? "bg-accent/15 text-accent" : "text-faint hover:text-text hover:bg-panel2",
      )}
    >
      <Gauge size={11} className="shrink-0 pointer-coarse:max-sm:size-4" />
      <span className="pointer-coarse:max-sm:hidden">{summaryParts.join(" · ")}</span>
    </button>
  );
}

function TurnPerformanceDetail({ perf }: { perf: TurnPerformance }) {
  const estimated = perf.tokPerSecSource === "estimated";
  const total = Math.max(perf.durationMs, 1);
  const waitPct = perf.durationMs > 0 ? Math.min(100, (perf.waitMs / total) * 100) : 0;
  const toolPct = perf.durationMs > 0 ? Math.min(100 - waitPct, (perf.toolMs / total) * 100) : 0;
  const genPct = perf.durationMs > 0 ? Math.max(0, 100 - waitPct - toolPct) : 0;

  return (
    <div
      data-turn-perf-detail
      className="mb-2.5 ml-6.5 rounded-lg border border-border bg-panel2/45 px-3 py-2.5 text-[12px] space-y-2"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-text">
          <Gauge size={12} className="text-accent shrink-0" />
          <span>응답 성능 상세</span>
          <span
            className={cn(
              "rounded px-1.5 py-0.25 text-[12px] font-normal",
              perf.tokPerSecSource !== "live" ? "bg-panel3 text-dim" : "bg-success/15 text-success",
            )}
          >
            {!perf.tokPerSecSource ? "속도 측정 불가" : estimated ? "생성 속도 추정" : "생성 속도 실측"}
          </span>
        </div>
        <span className="font-mono tabular-nums text-faint">
          {perf.stepCount}단계{perf.genTokens > 0 ? ` · 생성 ${formatTokens(perf.genTokens)} tok` : ""}
        </span>
      </div>

      <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
        <div className="rounded-md bg-panel/80 border border-border/70 px-2 py-1.5">
          <div className="text-[12px] text-faint">TTFT (첫 토큰)</div>
          <div className="mt-0.5 font-mono font-medium tabular-nums text-text">
            {perf.ttftSource === "estimated" && "~"}{perf.ttftMs !== undefined ? formatLatencyMs(perf.ttftMs) : "N/A"}
          </div>
        </div>
        <div className="rounded-md bg-panel/80 border border-border/70 px-2 py-1.5">
          <div className="text-[12px] text-faint">TTFA (첫 답변)</div>
          <div className="mt-0.5 font-mono font-medium tabular-nums text-text">
            {perf.ttfaSource === "estimated" && "~"}{perf.ttfaMs !== undefined ? formatLatencyMs(perf.ttfaMs) : "N/A"}
          </div>
        </div>
        <div className="rounded-md bg-panel/80 border border-border/70 px-2 py-1.5">
          <div className="text-[12px] text-faint">{estimated ? "평균 속도 (추정)" : "생성 속도"}</div>
          <div className="mt-0.5 font-mono font-medium tabular-nums text-text">
            {formatTokPerSec(perf.tokPerSec, estimated)}
          </div>
        </div>
        <div className="rounded-md bg-panel/80 border border-border/70 px-2 py-1.5">
          <div className="text-[12px] text-faint">총 소요 시간</div>
          <div className="mt-0.5 font-mono font-medium tabular-nums text-text">
            {formatDurationShort(perf.durationMs)}
          </div>
        </div>
      </div>

      {perf.durationMs > 0 && (
        <div className="space-y-1">
          <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-panel3" aria-hidden>
            {waitPct > 0 && <div className="bg-warning" style={{ width: `${waitPct}%` }} />}
            {genPct > 0 && <div className="bg-accent" style={{ width: `${genPct}%` }} />}
            {toolPct > 0 && <div className="bg-cyan" style={{ width: `${toolPct}%` }} />}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-dim tabular-nums">
            {perf.waitMs > 0 && (
              <span className="inline-flex items-center gap-1">
                <span className="h-1.5 w-1.5 rounded-full bg-warning" />
                누적 대기 {formatLatencyMs(perf.waitMs)}
              </span>
            )}
            <span className="inline-flex items-center gap-1">
              <span className="h-1.5 w-1.5 rounded-full bg-accent" />
              모델 생성 {formatDurationShort(Math.max(0, perf.modelMs - perf.waitMs))}
            </span>
            <span className="inline-flex items-center gap-1">
              <span className="h-1.5 w-1.5 rounded-full bg-cyan" />
              도구 실행 {formatDurationShort(perf.toolMs)}
            </span>
          </div>
        </div>
      )}
    </div>
  );
}

const pendingActionClass = "inline-flex items-center gap-1 px-1.5 py-0.5 rounded hover:bg-panel2 cursor-pointer";

// Not a live region itself: ChatPane announces send status once per pane.
function PendingStatus({
  state,
  steer,
  stale,
  error,
  unresolved,
  command,
  onRetry,
  onDiscard,
  onResend,
}: {
  state: PendingState;
  steer: boolean;
  stale: boolean;
  error?: string;
  /** Uncertain, and the Daemon no longer follows it. */
  unresolved: boolean;
  command: boolean;
  onRetry?: () => void;
  onDiscard?: () => void;
  onResend?: () => void;
}) {
  const label = pendingStatusLabel(state, steer, stale, error, { unresolved, command });
  const failed = state === "failed";
  if (failed || stale || (unresolved && state === "uncertain")) {
    return (
      <div className="flex flex-wrap items-center justify-end gap-x-2 gap-y-1 pt-0.5 text-[12px]">
        <span className={cn("inline-flex items-center gap-1 min-w-0", failed ? "text-danger" : "text-warning")}>
          <AlertTriangle size={11} className="shrink-0" />
          <span className="truncate">{label}</span>
        </span>
        {failed && onRetry && (
          <button type="button" onClick={onRetry} className={cn(pendingActionClass, "text-text")}>
            <RotateCcw size={11} />
            <span>다시 시도</span>
          </button>
        )}
        {onResend && pendingOffersResend(state, stale) && (
          <button type="button" onClick={onResend} className={cn(pendingActionClass, "text-text")}>
            <RotateCcw size={11} />
            <span>다시 보내기</span>
          </button>
        )}
        {onDiscard && (
          <button type="button" onClick={onDiscard} className={cn(pendingActionClass, "text-faint hover:text-danger")}>
            <X size={11} />
            <span>지우기</span>
          </button>
        )}
      </div>
    );
  }
  return (
    <div className="flex items-center justify-end gap-1 pt-0.5 text-[12px] text-faint">
      {state === "accepted" ? <Check size={11} /> : <span className="h-1.5 w-1.5 rounded-full bg-faint" />}
      <span>{label}</span>
    </div>
  );
}

const STEP_KINDS = new Set(["tool", "shell", "patch", "subtask", "file", "compaction"]);

const COARSE_QUERY = "(pointer: coarse)";
// One query and one listener for every turn, however many are mounted.
const coarseQuery = typeof window !== "undefined" ? window.matchMedia?.(COARSE_QUERY) : undefined;
let coarse = Boolean(coarseQuery?.matches);
const coarseListeners = new Set<() => void>();
coarseQuery?.addEventListener("change", (e) => {
  coarse = e.matches;
  for (const fn of coarseListeners) fn();
});
function subscribeCoarse(onChange: () => void) {
  coarseListeners.add(onChange);
  return () => coarseListeners.delete(onChange);
}
const coarseNow = () => coarse;

/** The turn that owns an open menu is marked like rows, tabs and cards (the menu sets data-state on it). */
const TURN_MENU_OPEN =
  "data-[state=open]:bg-panel2/60 data-[state=open]:ring-1 data-[state=open]:ring-accent/55 data-[state=open]:-mx-2 data-[state=open]:px-2";

/** True on a touch-first device. */
function useCoarsePointer(): boolean {
  return useSyncExternalStore(subscribeCoarse, coarseNow, () => false);
}

interface TurnCopy {
  copy: (format: CopyFormat) => void;
  /** Feedback sentence of the last copy, for a short while. */
  copied: string;
  /** One menu for the "…" button and the turn's right-click / long-press / Shift+F10 menu. */
  items: MenuSource;
}

function useTurnCopy(
  turn: GroupedTurn,
  workspaceDir: string | undefined,
  surfaces: GeneratedSurfaceEntry[],
  ranges: { onCopyFromHere?: (key: string) => void; onCopyWithQuestion?: (key: string) => void; onStartSelect?: (key: string) => void },
): TurnCopy {
  const [copied, setCopied] = useState("");
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const summaries = useMemo<SurfaceSummary[]>(
    () => surfaces.map((s) => ({ message: s.message, title: s.title, kind: s.kind })),
    [surfaces],
  );
  const copy = useCallback(
    (format: CopyFormat) => {
      void copyTurn(turn, format, { workspaceDir, surfaces: summaries }).then((message) => {
        if (!message) return;
        setCopied(message);
        window.clearTimeout(timer.current);
        timer.current = window.setTimeout(() => setCopied(""), 1600);
      });
    },
    [turn, workspaceDir, summaries],
  );
  const { onCopyFromHere, onCopyWithQuestion, onStartSelect } = ranges;
  const items = useMemo<MenuSource>(
    () => () =>
      buildTurnMenu(
        {
          kind: turn.kind,
          hasSteps: turn.kind === "assistant" && turn.parts.some((p) => STEP_KINDS.has(p.kind)),
          ranges: Boolean(onCopyFromHere && onCopyWithQuestion && onStartSelect),
        },
        {
          copy,
          copyWithQuestion: () => onCopyWithQuestion?.(turn.key),
          copyFromHere: () => onCopyFromHere?.(turn.key),
          select: () => onStartSelect?.(turn.key),
        },
      ),
    [turn, copy, onCopyFromHere, onCopyWithQuestion, onStartSelect],
  );
  return { copy, copied, items };
}

/**
 * Always-visible copy control of a turn: one click copies Markdown, the menu
 * beside it offers plain text, tool steps and range actions. The result is
 * announced through the shared status region (CopyDialogs).
 */
function TurnCopyControl({ turn, control }: { turn: GroupedTurn; control: TurnCopy }) {
  const { copy, copied, items } = control;
  const who = turn.kind === "user" ? "내 메시지" : "응답";
  return (
    <div
      data-turn-copy
      className="inline-flex items-center rounded-md select-none text-faint group-hover:text-dim focus-within:text-dim transition-colors"
    >
      <button
        type="button"
        onClick={() => copy("markdown")}
        title={copied || `${turn.kind === "user" ? "내 메시지를" : "응답을"} Markdown으로 복사`}
        aria-label={`${who} 복사 (Markdown)`}
        className="inline-flex items-center gap-1 h-7 pointer-coarse:h-[38px] pl-1.5 pr-1 pointer-coarse:pl-2.5 pointer-coarse:pr-2 rounded-l-md text-[12px] hover:text-text hover:bg-panel2 cursor-pointer whitespace-nowrap"
      >
        {copied ? <Check size={12} className="text-success" /> : <Copy size={12} />}
        <span className="min-w-[3.6em] text-left">{copied ? "복사됨" : "복사"}</span>
      </button>
      <ActionMenu
        align="end"
        header={turnMenuHeader(turn)}
        trigger={
          <button
            type="button"
            data-turn-menu
            aria-label={`${who} 복사 옵션`}
            title="복사 옵션"
            className="inline-flex items-center justify-center h-7 w-7 pointer-coarse:h-[38px] pointer-coarse:w-[38px] rounded-r-md hover:text-text hover:bg-panel2 data-[state=open]:bg-panel2 data-[state=open]:text-text cursor-pointer"
          >
            <MoreHorizontal size={13} />
          </button>
        }
        items={items}
      />
    </div>
  );
}

/** "응답 · 오후 03:21" / "내 메시지 · …": the header both menus of a turn show. */
function turnMenuHeader(turn: GroupedTurn): string {
  const created = turn.kind === "user" ? turn.message.created : turn.created;
  const who = turn.kind === "user" ? "내 메시지" : "응답";
  return created ? `${who} · ${formatClockTime(created)}` : who;
}

export interface TurnSpeechTarget {
  providerId: string;
  model: string;
  storageScope: string;
  project: string;
  workspace: string;
}

function TurnSpeechButton({ text, target }: { text: string; target: TurnSpeechTarget }) {
  const [state, setState] = useState<"idle" | "loading" | "playing">("idle");
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const urlRef = useRef<string>("");
  const pending = useRef<AbortController | null>(null);

  const cleanup = useCallback(() => {
    pending.current?.abort();
    pending.current = null;
    if (audioRef.current) {
      audioRef.current.pause();
      audioRef.current.onended = null;
      audioRef.current.onerror = null;
      audioRef.current = null;
    }
    if (urlRef.current) {
      URL.revokeObjectURL(urlRef.current);
      urlRef.current = "";
    }
    setState("idle");
  }, []);

  useEffect(() => cleanup, [cleanup, target, text]);

  async function toggle() {
    if (state === "playing") {
      cleanup();
      return;
    }
    if (state === "loading") return;
    if (new TextEncoder().encode(text.trim()).length > 8192) {
      toast("음성으로 읽을 수 있는 응답은 최대 8,192바이트입니다", "info");
      return;
    }
    setState("loading");
    const controller = new AbortController();
    pending.current = controller;
    try {
      const res = await fetch(`/api/providers/${encodeURIComponent(target.providerId)}/audio/speech`, {
        method: "POST",
        credentials: "same-origin",
        signal: controller.signal,
        headers: { "Content-Type": "application/json", "X-Ez-Session-Store": "v1:" + target.storageScope },
        body: JSON.stringify({
          text: text.trim(),
          model: target.model,
          project: target.project,
          workspace: target.workspace,
        }),
      });
      if (!res.ok) {
        const msg = (await res.text().catch(() => "")).trim() || `요청 실패 (${res.status})`;
        toast("음성 재생 실패", "error", msg);
        setState("idle");
        return;
      }
      const blob = await res.blob();
      if (controller.signal.aborted) return;
      const url = URL.createObjectURL(blob);
      const audio = new Audio(url);
      urlRef.current = url;
      audioRef.current = audio;
      audio.onended = cleanup;
      audio.onerror = () => {
        toast("오디오를 재생하지 못했습니다", "error");
        cleanup();
      };
      setState("playing");
      await audio.play();
    } catch {
      if (controller.signal.aborted) return;
      toast("음성 재생에 실패했습니다", "error");
      cleanup();
    }
  }

  return (
    <button
      type="button"
      data-turn-tts
      disabled={state === "loading"}
      onClick={() => void toggle()}
      title={state === "playing" ? "음성 재생 정지" : `음성으로 듣기 · ${target.model}`}
      aria-label={state === "playing" ? "음성 재생 정지" : "음성으로 듣기"}
      className={cn(
        "inline-flex items-center justify-center gap-1 h-6 px-1.5 pointer-coarse:h-[38px] pointer-coarse:w-[38px] pointer-coarse:px-0 rounded text-[12px] cursor-pointer whitespace-nowrap shrink-0 transition-opacity disabled:opacity-40",
        state === "playing"
          ? "text-accent bg-accent/15 opacity-100"
          : "text-faint hover:text-accent hover:bg-panel2 sm:opacity-0 sm:group-hover:opacity-100 focus-visible:opacity-100",
      )}
    >
      {state === "playing" ? <Square size={11} className="fill-current" /> : <Volume2 size={12} />}
      <span className="pointer-coarse:sr-only">{state === "playing" ? "정지" : "듣기"}</span>
    </button>
  );
}

/**
 * True inside the turn of a run that ended with its Provider process. A step
 * Native still records as running did not finish and never will: it is shown
 * as unfinished, not as running.
 */
const RunCutContext = createContext(false);

const NO_PANELS: ScopedSurface[] = [];

export const MessageTurn = memo(function MessageTurn({
  turn,
  assistantLabel,
  workspaceId,
  workspaceDir,
  surfaces,
  panels = NO_PANELS,
  attentionItems,
  streaming,
  cutShort,
  highlighted,
  checkpointId,
  checkpointUnavailable,
  onRetry,
  onPendingRetry,
  onPendingDiscard,
  onPendingResend,
  onRestoreCheckpoint,
  onSurfaceUpdated,
  onInlineAction,
  onCopyFromHere,
  onCopyWithQuestion,
  onStartSelect,
  onOpenImage,
  background,
  ttsTarget,
}: {
  turn: GroupedTurn;
  assistantLabel: string;
  workspaceId: string;
  workspaceDir?: string;
  surfaces: GeneratedSurfaceEntry[];
  /** Panels whose shown revision a message of this turn wrote: a chip each, which opens the tools' Surface tab. */
  panels?: ScopedSurface[];
  attentionItems: AttentionItem[];
  streaming?: boolean;
  /** This turn is the answer of a run that ended with its Provider process. */
  cutShort?: boolean;
  highlighted?: boolean;
  checkpointId?: string;
  checkpointUnavailable?: string;
  onRetry?: (messageId: string, text: string) => void;
  onPendingRetry?: (key: string) => void;
  onPendingDiscard?: (key: string) => void;
  onPendingResend?: (key: string) => void;
  onRestoreCheckpoint?: (checkpointId: string, label: string) => void;
  onSurfaceUpdated: () => void;
  onInlineAction?: (event: InlineCardActionEvent) => void;
  /** Copies this turn and every later one. */
  onCopyFromHere?: (key: string) => void;
  /** Copies the question this answer replies to with the answer. */
  onCopyWithQuestion?: (key: string) => void;
  /** Starts selection mode with this turn selected. */
  onStartSelect?: (key: string) => void;
  /**
   * Shows an attached image enlarged. The preview belongs to the pane: a row
   * is moved with `transform`, so nothing in it can cover the viewport.
   */
  onOpenImage?: (image: { src: string; name: string }) => void;
  /** Offered on running shell tools while the session runs and its Provider can move them to the background. */
  background?: ShellBackground;
  /** OpenCode 2.6.3+ TTS target for assistant turns when a speech model is selected. */
  ttsTarget?: TurnSpeechTarget;
}) {
  countRender("turn");
  const jumpToFile = useUI((s) => s.jumpToFile);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const skipHighlight = Boolean(streaming && reducedMotion);
  const [perfOpen, setPerfOpen] = useState(false);
  const turnCopy = useTurnCopy(turn, workspaceDir, surfaces, { onCopyFromHere, onCopyWithQuestion, onStartSelect });
  // On touch a long-press on text is the platform's text selection: the
  // turn's menu then opens from its header (or its "…"), not from the text.
  const textKeepsNativeMenu = useCoarsePointer() ? "" : undefined;

  // Build assistant body blocks: prose segments interleaved with collapsible tool clusters,
  // extracted live shells / error cards, and inline surfaces/attention.
  const timeline = useMemo(() => {
    if (turn.kind === "user") return [];
    const stopped = stoppedCalls(turn, Boolean(cutShort));
    return buildAssistantTimeline({
      parts: turn.parts,
      turnText: turn.text,
      stopped,
      cutShort: Boolean(cutShort),
      surfaces,
      panels,
      attentionItems,
    });
  }, [turn, cutShort, surfaces, panels, attentionItems]);

  if (turn.kind === "user") {
    const message = turn.message;
    const imageParts = (message.parts ?? []).filter(
      (p) => (p.detail && p.detail.startsWith("data:image/")) || /\.(png|jpe?g|gif|webp)$/i.test(p.name ?? ""),
    );
    const chipParts = (message.parts ?? []).filter((p) => !imageParts.includes(p));

    const pending = message.pending;
    const failed = pending === "failed";

    return (
      <ContextMenuArea items={turnCopy.items} header={turnMenuHeader(turn)} disabled={Boolean(pending) || !(message.text || chipParts.length > 0)}>
        <div
          data-message-id={message.id}
          data-turn-key={turn.key}
          data-pending={pending}
          data-pending-stale={message.pendingStale || undefined}
          className={cn(
            "group flex justify-end py-2.5 rounded-lg transition-colors",
            TURN_MENU_OPEN,
            highlighted && "ring-2 ring-accent/70 bg-accent/8 px-2",
          )}
        >
          <div
            className={cn(
              "max-w-[85%] rounded-2xl rounded-tr-sm border px-3.5 py-2.5 text-[14px] text-text space-y-2",
              failed ? "bg-danger/8 border-danger/45" : "bg-accent/14 border-accent/30",
              pending === "sending" && "opacity-75",
            )}
          >
            {imageParts.length > 0 && (
              <div className="flex flex-wrap gap-2">
                {imageParts.map((p) =>
                  p.detail && p.detail.startsWith("data:image/") ? (
                    <button
                      key={p.id}
                      type="button"
                      onClick={() => onOpenImage?.({ src: p.detail!, name: p.name ?? "" })}
                      className="rounded-lg overflow-hidden border border-border hover:border-accent cursor-pointer"
                    >
                      <img data-native-menu="" src={p.detail} alt={p.name || "첨부 이미지"} loading="lazy" decoding="async" className="h-24 w-24 object-cover" />
                    </button>
                  ) : (
                    <span key={p.id} className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-panel border border-border text-[12px] font-mono text-dim">
                      <FileCode2 size={11} className="text-accent" />
                      {p.name || "image"}
                    </span>
                  ),
                )}
              </div>
            )}
            {chipParts.length > 0 && (
              <div className="flex flex-wrap gap-1.5">
                {chipParts.map((p) => (
                  <span key={p.id} className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-panel border border-border text-[12px] font-mono text-dim">
                    <FileCode2 size={11} className="text-accent" />
                    {attachmentName(p, workspaceDir)}
                  </span>
                ))}
              </div>
            )}
            {message.text && <div data-native-menu={textKeepsNativeMenu} className="whitespace-pre-wrap break-words leading-relaxed">{message.text}</div>}
            {pending ? (
              <PendingStatus
                state={pending}
                steer={Boolean(message.pendingSteer)}
                stale={Boolean(message.pendingStale)}
                error={message.pendingError}
                unresolved={Boolean(message.pendingUnresolved)}
                command={Boolean(message.pendingCommand)}
                onRetry={onPendingRetry ? () => onPendingRetry(turn.key) : undefined}
                onDiscard={onPendingDiscard ? () => onPendingDiscard(turn.key) : undefined}
                onResend={onPendingResend ? () => onPendingResend(turn.key) : undefined}
              />
            ) : (
              <div className="flex flex-wrap items-center justify-end gap-1 pointer-coarse:gap-1.5 -mr-1.5 select-none whitespace-nowrap">
                <div className="flex items-center gap-1 sm:opacity-0 sm:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
                  {onRetry && message.text && (
                    <button
                      type="button"
                      onClick={() => onRetry(message.id, message.text)}
                      title="다시 보내기 (입력창에 불러오기)"
                      className="inline-flex items-center justify-center gap-1 px-1.5 py-0.5 pointer-coarse:min-h-[38px] pointer-coarse:min-w-[38px] rounded text-[12px] text-faint hover:text-accent hover:bg-panel2 cursor-pointer"
                    >
                      <RotateCcw size={11} />
                      <span className="max-sm:sr-only">다시 시도</span>
                    </button>
                  )}
                  {checkpointId && onRestoreCheckpoint && (
                    <button
                      type="button"
                      onClick={() => onRestoreCheckpoint(checkpointId, message.text.slice(0, 60))}
                      disabled={Boolean(checkpointUnavailable)}
                      title={checkpointUnavailable || "이 턴 이전 워크스페이스 상태로 복원"}
                      className="inline-flex items-center justify-center gap-1 px-1.5 py-0.5 pointer-coarse:min-h-[38px] pointer-coarse:min-w-[38px] rounded text-[12px] text-faint hover:text-warning hover:bg-panel2 cursor-pointer"
                    >
                      <History size={11} />
                      <span className={checkpointUnavailable ? "whitespace-normal" : "max-sm:sr-only"}>{checkpointUnavailable || "이전으로 복원"}</span>
                    </button>
                  )}
                </div>
                {message.created ? (
                  <span className="text-[12px] text-faint tabular-nums px-1">{formatClockTime(message.created)}</span>
                ) : null}
                {(message.text || chipParts.length > 0) && (
                  <TurnCopyControl turn={turn} control={turnCopy} />
                )}
              </div>
            )}
          </div>
        </div>
      </ContextMenuArea>
    );
  }

  return (
    <ContextMenuArea
      items={turnCopy.items}
      header={turnMenuHeader(turn)}
      disabled={!(turn.text || timeline.length > 0 || turn.parts.length > 0)}
    >
      <article
        data-message-id={turn.id}
        data-turn-key={turn.key}
        className={cn(
          "group py-3.5 border-b border-border/50 last:border-b-0 rounded-lg transition-colors",
          TURN_MENU_OPEN,
          highlighted && "ring-2 ring-accent/70 bg-accent/8 px-2",
        )}
      >
        {/* On touch the header is one row by construction: it does not wrap, the
            name and model give way (truncate) and the controls keep their size. */}
        <div className="flex flex-wrap pointer-coarse:flex-nowrap items-center gap-x-1.5 gap-y-1 mb-2 pointer-coarse:mb-1 select-none">
          <EzMark size={18} className="shrink-0" />
          <span className="text-[12.5px] font-semibold text-text whitespace-nowrap min-w-0 truncate" title={assistantLabel}>{assistantLabel}</span>
          {turn.model && (
            <span className="hidden sm:inline min-w-0 text-[12px] font-mono text-faint truncate max-w-[140px]">{turn.model}</span>
          )}
          {turn.created ? (
            <span className="text-[12px] text-faint tabular-nums whitespace-nowrap shrink-0">{formatClockTime(turn.created)}</span>
          ) : null}
          {turn.totalTokens > 0 ? (
            // On a phone the token count gives way to the touch-sized controls.
            <span className="pointer-coarse:max-sm:hidden text-[12px] font-mono tabular-nums text-faint whitespace-nowrap shrink-0">
              {formatTokens(turn.totalTokens)} tok
            </span>
          ) : null}
          {!streaming && turn.performance ? (
            <TurnPerformanceBadge perf={turn.performance} open={perfOpen} onToggle={() => setPerfOpen((o) => !o)} />
          ) : null}
          <LiveElapsedBadge active={Boolean(streaming)} empty={!turn.text && !turn.parts.length} liveTiming={turn.liveTiming} created={turn.created} />
          <div className="ml-auto flex items-center gap-1 pointer-coarse:gap-0.5 shrink-0 -mr-1">
            {onRetry && (
              // On touch the label is for screen readers only, so the 38 px
              // targets still fit beside the name and time on one row.
              <button
                type="button"
                onClick={() => onRetry(turn.id, "")}
                title="직전 질문 다시 시도"
                className="inline-flex items-center justify-center gap-1 h-6 px-1.5 pointer-coarse:h-[38px] pointer-coarse:w-[38px] pointer-coarse:px-0 rounded text-[12px] text-faint hover:text-accent hover:bg-panel2 cursor-pointer whitespace-nowrap shrink-0 sm:opacity-0 sm:group-hover:opacity-100 focus-visible:opacity-100 transition-opacity"
              >
                <RotateCcw size={12} />
                <span className="pointer-coarse:sr-only">재시도</span>
              </button>
            )}
            {!streaming && ttsTarget && turn.text.trim() && (
              <TurnSpeechButton text={turn.text} target={ttsTarget} />
            )}
            {(turn.text || timeline.length > 0 || turn.parts.length > 0) && (
              <TurnCopyControl turn={turn} control={turnCopy} />
            )}
          </div>
        </div>

        {!streaming && perfOpen && turn.performance && (
          <TurnPerformanceDetail perf={turn.performance} />
        )}

        {turn.truncated && (
          <div className="mb-2 text-[12px] text-warning bg-warning/10 border border-warning/30 rounded px-2.5 py-1.5">
            긴 응답의 실시간 미리보기 한도에 도달했습니다. 완료 후 전체 내용이 자동 동기화됩니다.
          </div>
        )}
        {turn.unverified && (
          <div
            data-turn-unverified
            className="mb-2 text-[12px] text-warning bg-warning/10 border border-warning/30 rounded px-2.5 py-1.5"
          >
            연결이 끊긴 동안 시작된 응답이라 앞부분이 빠져 있을 수 있습니다. 완료 후 전체 내용이 자동 동기화됩니다.
          </div>
        )}

        <RunCutContext.Provider value={Boolean(cutShort)}>
          <div data-native-menu={textKeepsNativeMenu} className="pl-6.5 space-y-2.5">
            {timeline.map((entry) => {
              if (entry.kind === "prose") {
                return (
                  <MarkdownBlock
                    key={entry.id}
                    text={entry.text}
                    workspaceId={workspaceId}
                    skipHighlight={skipHighlight}
                    streaming={streaming}
                    onInlineAction={onInlineAction}
                  />
                );
              }
              if (entry.kind === "cluster") {
                return (
                  <ToolClusterCard
                    key={entry.id}
                    steps={entry.steps}
                    summary={entry.summary}
                    workspaceId={workspaceId}
                    workspaceDir={workspaceDir}
                    onJump={jumpToFile}
                    background={background}
                  />
                );
              }
              if (entry.kind === "step") {
                if (entry.step.category === "reasoning") {
                  return <ReasoningCard key={entry.id} part={entry.step.part} />;
                }
                return (
                  <ToolOperationCard
                    key={entry.id}
                    part={entry.step.part}
                    stopped={entry.step.stopped}
                    waitsFor={entry.step.waitsFor}
                    workspaceId={workspaceId}
                    workspaceDir={workspaceDir}
                    onJump={jumpToFile}
                    background={background}
                  />
                );
              }
              if (entry.kind === "interrupted") {
                return <InterruptedMark key={entry.id} />;
              }
              if (entry.kind === "surface") {
                return (
                  <RichCard
                    key={entry.id}
                    entry={entry.entry}
                    workspaceId={workspaceId}
                    onSubmitted={onSurfaceUpdated}
                    onInlineAction={onInlineAction}
                  />
                );
              }
              if (entry.kind === "panel") {
                return <SurfaceChip key={entry.id} panel={entry.panel} workspaceId={workspaceId} />;
              }
              return <AttentionCard key={entry.id} item={entry.item} inline />;
            })}
          </div>
        </RunCutContext.Provider>
      </article>
    </ContextMenuArea>
  );
});

export function ToolClusterCard({
  steps,
  summary,
  workspaceId,
  workspaceDir,
  onJump,
  background,
}: {
  steps: StepItem[];
  summary: ClusterSummary;
  workspaceId: string;
  workspaceDir?: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  background?: ShellBackground;
}) {
  const [open, setOpen] = useState(false);
  const summaryBits = formatClusterSummaryParts(summary);
  const isRunning = Boolean(summary.activeStep);
  const activeLabel = summary.activeStep ? stepPreviewLabel(summary.activeStep.part, workspaceDir) : "";

  return (
    <div
      data-tool-cluster
      data-tool-cluster-count={summary.total}
      data-tool-cluster-running={isRunning || undefined}
      className={cn(
        "rounded-lg border overflow-hidden transition-colors",
        isRunning ? "bg-panel2/50 border-accent/40" : "bg-panel2/35 border-border",
      )}
    >
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer select-none min-w-0"
      >
        {isRunning ? (
          <span className="relative flex h-3.5 w-3.5 items-center justify-center shrink-0" aria-hidden>
            <span className="absolute inline-flex h-2.5 w-2.5 rounded-full bg-status-running/40 animate-ping" />
            <span className="relative inline-flex h-2 w-2 rounded-full bg-status-running" />
          </span>
        ) : (
          <Layers size={13} className="text-accent shrink-0" />
        )}
        <span className="font-medium text-text tabular-nums shrink-0 whitespace-nowrap">
          작업 과정 {summary.total}단계
        </span>
        {summaryBits.length > 0 && (
          <span className="text-[12px] text-faint truncate min-w-0">· {summaryBits.join(" · ")}</span>
        )}
        {(summary.added > 0 || summary.deleted > 0) && (
          <span className="hidden sm:inline-flex items-center gap-1 font-mono text-[12px] tabular-nums shrink-0">
            {summary.added > 0 && <span className="text-success">+{summary.added}</span>}
            {summary.deleted > 0 && <span className="text-danger">-{summary.deleted}</span>}
          </span>
        )}
        {isRunning && activeLabel && (
          <span
            data-tool-cluster-active
            className="hidden sm:inline text-[12px] font-mono text-status-running truncate max-w-[240px]"
            title={activeLabel}
          >
            · {activeLabel}
          </span>
        )}
        {!isRunning && summary.durationMs >= 100 && (
          <span className="hidden sm:inline text-[12px] font-mono tabular-nums text-faint shrink-0">
            {formatDurationShort(summary.durationMs)}
          </span>
        )}
        <span className="ml-auto text-faint shrink-0">
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        </span>
      </button>
      {open && (
        <div
          data-tool-cluster-items
          className="px-2 pb-2 pt-1.5 space-y-1 border-t border-border/60 bg-panel/30"
        >
          {steps.map((step) =>
            step.category === "reasoning" ? (
              <ReasoningCard key={`reason:${step.part.id}`} part={step.part} inCluster />
            ) : (
              <ToolOperationCard
                key={`op:${step.part.kind}:${step.part.id}`}
                part={step.part}
                stopped={step.stopped}
                waitsFor={step.waitsFor}
                workspaceId={workspaceId}
                workspaceDir={workspaceDir}
                onJump={onJump}
                background={background}
                inCluster
              />
            ),
          )}
        </div>
      )}
    </div>
  );
}

function ReasoningCard({ part, inCluster }: { part: ConversationPart; inCluster?: boolean }) {
  const cut = useContext(RunCutContext);
  const isRunning = !cut && (part.status === "running" || part.status === "streaming");
  const [open, setOpen] = useState(!inCluster && isRunning);

  useEffect(() => {
    if (!isRunning) setOpen(false);
  }, [isRunning]);

  const preview = (part.detail ?? "").trim().split("\n").slice(0, 2).join(" ");

  return (
    <div
      data-reasoning-card
      className={cn(
        "overflow-hidden border",
        inCluster ? "rounded-md bg-panel/60 border-border/70" : "rounded-lg bg-panel2/45 border-border",
      )}
    >
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer select-none min-w-0"
      >
        <Brain size={13} className="text-violet shrink-0" />
        <span className="font-medium shrink-0">{isRunning ? "생각하는 중…" : "생각 과정"}</span>
        {!open && preview && (
          <span className="text-[12px] text-faint truncate flex-1 italic">{preview}</span>
        )}
        <span className="ml-auto text-faint shrink-0">
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        </span>
      </button>
      {open && part.detail && (
        <div className="px-3 pb-2.5 pt-1 text-[12px] text-dim whitespace-pre-wrap leading-relaxed border-t border-border/60 max-h-64 overflow-y-auto">
          {part.detail}
        </div>
      )}
    </div>
  );
}

/** The reply was stopped, by the user or with its Provider process: a quiet line, not an error card. */
function InterruptedMark() {
  return (
    <div data-turn-interrupted className="flex items-center gap-1.5 text-[12px] text-dim select-none">
      <CircleStop size={13} className="shrink-0 text-faint" />
      <span className="font-medium">{INTERRUPTED.label}</span>
      <span className="text-faint">· {INTERRUPTED.text}</span>
    </div>
  );
}

function formatToolInputPreview(input?: Record<string, unknown>, hasDiff?: boolean): string {
  if (!input) return "";
  const entries = Object.entries(input).filter(([k, v]) => {
    if (v === undefined || v === null || v === "") return false;
    if (hasDiff && (k === "content" || k === "newString" || k === "oldString" || k === "new_string" || k === "old_string" || k === "patch")) {
      return false;
    }
    return true;
  });
  if (entries.length === 0) return "";
  return entries
    .slice(0, 8)
    .map(([k, v]) => {
      const text = typeof v === "string" ? v : JSON.stringify(v);
      const clipped = text.length > 240 ? `${text.slice(0, 240)}…` : text;
      return `${k}: ${clipped}`;
    })
    .join("\n");
}

export function ToolOperationCard({
  part,
  stopped,
  waitsFor,
  workspaceId,
  workspaceDir,
  onJump,
  background,
  inCluster,
}: {
  part: ConversationPart;
  /** The call ran when its reply was stopped or cut (stoppedCalls): it did not fail. */
  stopped?: StoppedCallKind;
  /** The request the call waits for before it runs. */
  waitsFor?: AttentionItem["kind"];
  workspaceId: string;
  workspaceDir?: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  background?: ShellBackground;
  /** Compact nested row inside a ToolClusterCard (starts collapsed for 2-level expansion). */
  inCluster?: boolean;
}) {
  const { t } = useT();
  const category = classifyToolPart(part);
  const isShell = category === "shell";
  const isEdit = category === "edit";
  const isRead = category === "read";
  const isWeb = category === "web";
  const isAgent = category === "agent";
  const runCut = useContext(RunCutContext);
  const isError = !stopped && partFailed(part);
  const unsettled = !stopped && (part.status === "running" || part.status === "pending");
  // In a run that ended with its Provider this step did not finish.
  const unfinished = stopped === "cut" || (runCut && unsettled && !isError);
  const halted = stopped === "stopped";
  const isRunning = unsettled && !unfinished;
  // Native's closing words of a stopped call are not its error.
  const error = stopped ? "" : part.error;
  // A running command shows what it prints and, when offered, the move to
  // the background, with or without output so far.
  const liveShell = isShell && isRunning && !isError && !waitsFor;
  const shownOutput = stopped ? stoppedCallOutput(part) : part.output || (!part.diff && !part.error ? part.detail : "") || "";
  // Inside a cluster, rows start collapsed for crisp 2-level inspection.
  const [open, setOpen] = useState(
    inCluster ? false : isRunning || isError || Boolean(part.diff) || Boolean(stopped && shownOutput),
  );
  useEffect(() => {
    if (liveShell) setOpen(true);
  }, [liveShell]);
  const offerBackground = liveShell && Boolean(background);
  // The head of a command shows it.
  const inputPreview = useMemo(() => isShell ? "" : formatToolInputPreview(part.input, Boolean(part.diff)), [isShell, part.input, part.diff]);
  const diffStats = useMemo(() => countDiffLines(part.diff), [part.diff]);

  const relPath = toRelativePath(part.path, workspaceDir);
  const commandLine = commandOf(part.input);
  const readPattern = typeof part.input?.pattern === "string" ? part.input.pattern : typeof part.input?.query === "string" ? part.input.query : "";
  const headerText = isShell
    ? commandLine || part.title || part.name || "셸 명령"
    : isEdit
      ? relPath || part.title || part.name || "파일 수정"
      : isRead
        ? (relPath ? `${part.name || "read"} ${relPath}` : readPattern ? `${part.name || "search"} ${readPattern}` : part.title || part.name || "파일 읽기")
        : part.title || part.name || part.kind;
  const locations = (part.locations ?? []).filter((loc) => Boolean(loc.path));
  const primaryLoc = locations[0];
  const primaryLine = primaryLoc?.line && primaryLoc.line > 0 ? primaryLoc.line : undefined;
  // A call that waits for the user mostly has nothing more to show.
  const hasBody = Boolean(part.diff || error || shownOutput || offerBackground || inputPreview || locations.length > 1 || part.intent);
  const Head = hasBody ? "button" : "div";

  return (
    <div
      data-tool-card
      data-tool-status={isError ? "error" : isRunning ? "running" : unfinished ? "unfinished" : halted ? "stopped" : "done"}
      data-tool-call={part.call || undefined}
      data-tool-shell={isShell || undefined}
      className={cn(
        "border overflow-hidden",
        inCluster
          ? isError
            ? "rounded-md bg-danger/8 border-danger/35"
            : "rounded-md bg-panel/60 border-border/70"
          : isError
            ? "rounded-lg bg-danger/8 border-danger/35"
            : "rounded-lg bg-panel2/45 border-border",
      )}
    >
      <div className="flex items-center gap-2 px-2.5 py-1.5 text-[12px] min-w-0">
        <Head
          {...(hasBody && { type: "button", "aria-expanded": open, onClick: () => setOpen((o) => !o) })}
          className={cn("flex items-center gap-2 flex-1 min-w-0 text-left", hasBody && "cursor-pointer")}
        >
          <span className="shrink-0">
            {isError ? (
              <AlertTriangle size={13} className="text-danger" />
            ) : isShell ? (
              <Terminal size={13} className="text-green" />
            ) : isEdit ? (
              <FileDiff size={13} className="text-yellow" />
            ) : isRead ? (
              <FileSearch size={13} className="text-cyan" />
            ) : isWeb ? (
              <Globe size={13} className="text-accent" />
            ) : isAgent ? (
              <Sparkles size={13} className="text-violet" />
            ) : (
              <Wrench size={13} className="text-dim" />
            )}
          </span>
          <span className="font-mono text-[12px] text-text truncate flex-1">{headerText}</span>
          {part.intent && part.intent !== headerText && (
            <span className="text-[12px] text-dim truncate max-w-[260px] hidden sm:inline" title={part.intent}>
              · {part.intent}
            </span>
          )}
        </Head>

        {(diffStats.added > 0 || diffStats.deleted > 0) && (
          <span className="hidden sm:inline-flex items-center gap-1 font-mono text-[12px] tabular-nums shrink-0 select-none">
            {diffStats.added > 0 && <span className="text-success">+{diffStats.added}</span>}
            {diffStats.deleted > 0 && <span className="text-danger">-{diffStats.deleted}</span>}
          </span>
        )}

        {relPath && (
          <button
            type="button"
            onClick={() => onJump(workspaceId, relPath, { line: primaryLine, diff: isEdit && !primaryLine })}
            className="text-[12px] text-accent hover:underline shrink-0 cursor-pointer select-none"
          >
            {primaryLine ? `:${primaryLine} 열기` : isEdit ? "Diff 열기" : "파일 열기"}
          </button>
        )}

        {part.durationMs !== undefined && part.durationMs > 0 && (
          <span className="text-[12px] font-mono tabular-nums text-faint shrink-0 select-none">
            {part.durationMs >= 1000 ? `${(part.durationMs / 1000).toFixed(1)}s` : `${part.durationMs}ms`}
          </span>
        )}

        {part.auto && (
          <span data-tool-auto={part.auto} title={t(`approval.auto.${part.auto}`)} className="text-12 text-dim shrink-0 select-none">
            {t("approval.auto")}
          </span>
        )}

        <span
          className={cn(
            "text-[12px] px-1.5 py-0.5 rounded font-medium shrink-0 select-none",
            isError
              ? "bg-danger/20 text-danger"
              : isRunning
                ? waitsFor
                  ? "bg-status-input/15 text-status-input"
                  : "bg-status-running/20 text-status-running"
                : unfinished
                  ? "bg-warning/15 text-warning"
                  : "bg-panel3 text-dim",
          )}
        >
          {isError ? "오류" : isRunning ? (waitsFor ? (waitsFor === "permission" ? "승인 대기" : "답변 대기") : "실행 중") : unfinished ? CUT_RUN.step : halted ? INTERRUPTED.label : "완료"}
        </span>

        {hasBody && (
          <button type="button" aria-label={open ? "세부 내용 접기" : "세부 내용 펼치기"} onClick={() => setOpen((o) => !o)} className="text-faint hover:text-text cursor-pointer shrink-0">
            {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
          </button>
        )}
      </div>

      {open && hasBody && (
        <div className="px-2.5 pb-2.5 pt-1.5 border-t border-border/60 space-y-2">
          {part.intent && (
            <p className="text-[12px] text-dim leading-snug" data-tool-intent>
              {part.intent}
            </p>
          )}
          {locations.length > 0 && (
            <div className="flex flex-wrap gap-1.5" data-tool-locations>
              {locations.map((loc, idx) => {
                const rel = toRelativePath(loc.path, workspaceDir) || loc.path;
                const label = loc.line && loc.line > 0 ? `${rel}:${loc.line}` : rel;
                return (
                  <button
                    key={`${loc.path}:${loc.line ?? 0}:${idx}`}
                    type="button"
                    onClick={() => onJump(workspaceId, rel, { line: loc.line && loc.line > 0 ? loc.line : undefined })}
                    className="inline-flex items-center rounded border border-border bg-panel px-2 py-0.5 font-mono text-[12px] text-accent hover:border-accent/50 hover:underline cursor-pointer"
                  >
                    {label}
                  </button>
                );
              })}
            </div>
          )}
          {inputPreview && (
            <pre
              data-tool-input
              className="p-2 rounded bg-panel2/60 border border-border/70 text-[12px] font-mono text-dim whitespace-pre-wrap break-all overflow-x-auto max-h-36"
            >
              {inputPreview}
            </pre>
          )}
          {part.diff && (
            <pre className="p-2 rounded bg-code-bg border border-border text-[12px] font-mono overflow-x-auto max-h-60 leading-relaxed">
              {part.diff.split("\n").map((line, i) => (
                <div
                  key={i}
                  className={cn(
                    line.startsWith("+") && !line.startsWith("+++") && "bg-success/15 text-success",
                    line.startsWith("-") && !line.startsWith("---") && "bg-danger/15 text-danger",
                    line.startsWith("@@") && "text-accent",
                  )}
                >
                  {line}
                </div>
              ))}
            </pre>
          )}
          {error && (
            <pre className="p-2 rounded bg-danger/10 border border-danger/30 text-[12px] font-mono text-danger whitespace-pre-wrap overflow-x-auto max-h-48">
              {error}
            </pre>
          )}
          {shownOutput &&
            (isShell ? (
              <ShellOutput text={shownOutput} live={liveShell} />
            ) : (
              <pre className="p-2 rounded bg-code-bg border border-border text-[12px] font-mono text-dim whitespace-pre-wrap overflow-x-auto max-h-60">
                {shownOutput}
              </pre>
            ))}
          {offerBackground && background && (
            <div className="flex justify-end">
              <BackgroundButton pending={background.pending} onClick={background.run} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}
