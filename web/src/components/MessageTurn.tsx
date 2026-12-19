import { pendingOffersResend, pendingStatusLabel, type PendingState } from "../lib/pending-status";
import { createContext, memo, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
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
  History,
  Layers,
  MoreHorizontal,
  RotateCcw,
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
  CUT_RUN,
  INTERRUPTED,
  isInterruptPart,
  partFailed,
  stoppedCallOutput,
  stoppedCalls,
  type StoppedCallKind,
  type SurfaceSummary,
} from "../lib/conversation-format";
import { extractFencedLangs, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import { formatDurationShort, formatLatencyMs, formatTokPerSec, type LiveStreamTiming, type TurnPerformance } from "../lib/performance";
import type { GroupedTurn } from "../lib/turn-grouping";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "../lib/types";
import type { ScopedSurface } from "../lib/scoped-surfaces";
import { cn, formatClockTime, formatTokens } from "../lib/utils";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ActionMenu, ContextMenuArea, type MenuSource } from "../ui/action-menu";
import { countRender } from "../lib/render-probe";
import { EzMark } from "../ui/brand";
import { AttentionCard } from "./AttentionCard";
import { RichCard } from "./RichCard";
import { SurfaceChip } from "./SurfaceChip";
import { BackgroundButton, ShellOutput, type ShellBackground } from "./ShellToolLive";

const READ_TOOLS = new Set(["read", "grep", "glob", "search", "list", "ls", "find"]);
const EDIT_TOOLS = new Set(["edit", "write", "apply_patch", "patch", "multiedit"]);
const SHELL_TOOLS = new Set(["shell", "bash", "exec", "command"]);

function toRelativePath(rawPath: string | undefined, workspaceDir?: string): string {
  if (!rawPath) return "";
  if (workspaceDir && rawPath.startsWith(workspaceDir)) {
    return rawPath.slice(workspaceDir.length).replace(/^\/+/, "");
  }
  return rawPath;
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

const MarkdownChunk = memo(function MarkdownChunk({
  text,
  workspaceId,
  skipHighlight,
}: {
  text: string;
  workspaceId: string;
  skipHighlight?: boolean;
}) {
  const jumpToFile = useUI((s) => s.jumpToFile);
  const runInTerminal = useUI((s) => s.runInTerminal);
  const [shikiRev, setShikiRev] = useState(0);
  const fencedLangs = useMemo(() => (text.includes("```") ? extractFencedLangs(text) : null), [text]);

  useEffect(() => {
    if (!fencedLangs || fencedLangs.size === 0 || skipHighlight) return;
    return subscribeShikiReady(() => setShikiRev((r) => r + 1), fencedLangs);
  }, [fencedLangs, skipHighlight]);

  const html = useMemo(
    () => renderMarkdownHtml(text, skipHighlight ? { skipHighlight: true } : undefined),
    // shikiRev is not read: the highlighter loads outside React, and its revision renders the text again once it is ready.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [text, shikiRev, skipHighlight],
  );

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
      className="prose-ez text-[14px]"
      onClick={onClick}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
});

const MarkdownBlock = memo(function MarkdownBlock({
  text,
  workspaceId,
  skipHighlight,
  streaming,
}: {
  text: string;
  workspaceId: string;
  skipHighlight?: boolean;
  streaming?: boolean;
}) {
  if (!streaming) {
    return <MarkdownChunk text={text} workspaceId={workspaceId} skipHighlight={skipHighlight} />;
  }
  const [prefix, tail] = splitStreamingMarkdown(text);
  if (!prefix) {
    return <MarkdownChunk text={tail} workspaceId={workspaceId} skipHighlight={skipHighlight} />;
  }
  return (
    <>
      <MarkdownChunk text={prefix} workspaceId={workspaceId} skipHighlight={skipHighlight} />
      {tail ? <MarkdownChunk text={tail} workspaceId={workspaceId} skipHighlight={skipHighlight} /> : null}
    </>
  );
});

function LiveElapsedBadge({ active, liveTiming, created }: { active: boolean; liveTiming?: LiveStreamTiming; created?: number }) {
  const [now, setNow] = useState(() => Date.now());
  const localStartRef = useRef<number>(0);
  useEffect(() => {
    if (!active) {
      localStartRef.current = 0;
      return;
    }
    localStartRef.current = Date.now();
    setNow(Date.now());
    const id = window.setInterval(() => {
      setNow(Date.now());
    }, 250);
    return () => window.clearInterval(id);
  }, [active]);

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
  } else if (elapsedMs >= 500) {
    parts.push("응답 대기");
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
        className="inline-flex items-center gap-1 h-6 pointer-coarse:h-[38px] pl-1.5 pr-1 pointer-coarse:pl-2.5 pointer-coarse:pr-2 rounded-l-md text-[12px] hover:text-text hover:bg-panel2 cursor-pointer whitespace-nowrap"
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
            className="inline-flex items-center justify-center h-6 w-5.5 pointer-coarse:h-[38px] pointer-coarse:w-[38px] rounded-r-md hover:text-text hover:bg-panel2 data-[state=open]:bg-panel2 data-[state=open]:text-text cursor-pointer"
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
  const [stepsExpanded, setStepsExpanded] = useState(false);
  const [perfOpen, setPerfOpen] = useState(false);
  const turnCopy = useTurnCopy(turn, workspaceDir, surfaces, { onCopyFromHere, onCopyWithQuestion, onStartSelect });
  // On touch a long-press on text is the platform's text selection: the
  // turn's menu then opens from its header (or its "…"), not from the text.
  const textKeepsNativeMenu = useCoarsePointer() ? "" : undefined;

  // Build assistant body blocks: intermediate step timeline + final prose + inline surfaces/attention.
  const assistantLayout = useMemo(() => {
    if (turn.kind === "user") {
      return { stepNodes: [] as React.ReactNode[], bodyNodes: [] as React.ReactNode[], stepCount: 0, readCount: 0, cmdCount: 0, editCount: 0, hasError: false };
    }
    const parts = turn.parts;
    // The call that ran when the reply was stopped or cut reads so, not as a failure.
    const stopped = stoppedCalls(turn, Boolean(cutShort));
    // `aside` items (a failure card, the stop line) are never the closing prose.
    const allItems: { isStep: boolean; aside?: boolean; node: React.ReactNode }[] = [];
    const attachedCalls = new Set<string>();
    let readCount = 0;
    let cmdCount = 0;
    let editCount = 0;
    let hasError = false;

    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      if (part.kind === "text") {
        const start = Math.max(0, part.start ?? 0);
        const end = Math.min(turn.text.length, Math.max(start, part.end ?? turn.text.length));
        const slice = turn.text.slice(start, end);
        if (slice.trim()) {
          allItems.push({
            isStep: false,
            node: (
              <MarkdownBlock
                key={`text:${part.id}`}
                text={slice}
                workspaceId={workspaceId}
                skipHighlight={skipHighlight}
                streaming={streaming}
              />
            ),
          });
        }
      } else if (part.kind === "reasoning") {
        allItems.push({
          isStep: true,
          node: <ReasoningCard key={`reason:${part.id}`} part={part} />,
        });
      } else if (part.kind === "tool" && READ_TOOLS.has((part.name ?? "").toLowerCase())) {
        const group: ConversationPart[] = [part];
        while (
          i + 1 < parts.length &&
          parts[i + 1].kind === "tool" &&
          READ_TOOLS.has((parts[i + 1].name ?? "").toLowerCase())
        ) {
          group.push(parts[++i]);
        }
        readCount += group.length;
        allItems.push({
          isStep: true,
          node: (
            <ReadGroupCard
              key={`readgroup:${part.id}`}
              items={group}
              workspaceId={workspaceId}
              workspaceDir={workspaceDir}
              onJump={jumpToFile}
            />
          ),
        });
      } else if (isInterruptPart(part)) {
        // A stop the user asked for is a state of the reply, not a failure:
        // it stays below the prose and leaves the steps collapsible.
        allItems.push({
          isStep: false,
          aside: true,
          node: <InterruptedMark key={`stop:${part.id}`} />,
        });
      } else {
        const lower = (part.name ?? "").toLowerCase();
        if (SHELL_TOOLS.has(lower) || part.kind === "shell") cmdCount++;
        else if (EDIT_TOOLS.has(lower) || part.kind === "patch") editCount++;
        const stop = stopped.get(part.id);
        const isErr = !stop && partFailed(part);
        if (isErr) hasError = true;
        allItems.push({
          isStep: !isErr,
          aside: isErr,
          node: (
            <ToolOperationCard
              key={`op:${part.kind}:${part.id}`}
              part={part}
              stopped={stop}
              workspaceId={workspaceId}
              workspaceDir={workspaceDir}
              onJump={jumpToFile}
              background={background}
            />
          ),
        });
        if (part.call && !attachedCalls.has(part.call)) {
          attachedCalls.add(part.call);
          const matchedSurfaces = surfaces.filter((s) => s.call === part.call);
          for (const s of matchedSurfaces) {
            allItems.push({
              isStep: false,
              node: <RichCard key={`surface:${s.id}`} entry={s} workspaceId={workspaceId} onSubmitted={onSurfaceUpdated} />,
            });
          }
          for (const panel of panels.filter((x) => x.call === part.call)) {
            allItems.push({
              isStep: false,
              node: <SurfaceChip key={`panel:${panel.id}`} panel={panel} workspaceId={workspaceId} />,
            });
          }
          const matchedAttention = attentionItems.filter((a) => a.call === part.call);
          for (const a of matchedAttention) {
            allItems.push({
              isStep: false,
              node: <AttentionCard key={`attention:${a.id}`} item={a} inline />,
            });
          }
        }
      }
    }

    if (parts.length === 0 && turn.text) {
      allItems.push({
        isStep: false,
        node: (
          <MarkdownBlock
            key="plain-text"
            text={turn.text}
            workspaceId={workspaceId}
            skipHighlight={skipHighlight}
            streaming={streaming}
          />
        ),
      });
    }

    // Any turn-level surfaces/attention not tied to a specific tool call
    for (const s of surfaces) {
      if (!s.call || !attachedCalls.has(s.call)) {
        allItems.push({
          isStep: false,
          node: <RichCard key={`surface:${s.id}`} entry={s} workspaceId={workspaceId} onSubmitted={onSurfaceUpdated} />,
        });
      }
    }
    for (const panel of panels) {
      if (!panel.call || !attachedCalls.has(panel.call)) {
        allItems.push({
          isStep: false,
          node: <SurfaceChip key={`panel:${panel.id}`} panel={panel} workspaceId={workspaceId} />,
        });
      }
    }
    for (const a of attentionItems) {
      if (!a.call || !attachedCalls.has(a.call)) {
        allItems.push({
          isStep: false,
          node: <AttentionCard key={`attention:${a.id}`} item={a} inline />,
        });
      }
    }

    // Find the last prose block; when completed with >=3 intermediate steps before it,
    // collapse intermediate steps into a Paseo-style summary accordion.
    let lastProseIdx = -1;
    for (let i = allItems.length - 1; i >= 0; i--) {
      if (!allItems[i].isStep && !allItems[i].aside) {
        lastProseIdx = i;
        break;
      }
    }
    const leadingSteps = lastProseIdx > 0 ? allItems.slice(0, lastProseIdx) : [];
    const canCollapse = !streaming && !hasError && leadingSteps.length >= 3 && leadingSteps.every((it) => it.isStep);

    if (canCollapse) {
      return {
        stepNodes: leadingSteps.map((x) => x.node),
        bodyNodes: allItems.slice(lastProseIdx).map((x) => x.node),
        stepCount: leadingSteps.length,
        readCount,
        cmdCount,
        editCount,
        hasError,
      };
    }

    return {
      stepNodes: [] as React.ReactNode[],
      bodyNodes: allItems.map((x) => x.node),
      stepCount: 0,
      readCount,
      cmdCount,
      editCount,
      hasError,
    };
  }, [turn, workspaceId, workspaceDir, surfaces, panels, attentionItems, jumpToFile, onSurfaceUpdated, skipHighlight, streaming, background, cutShort]);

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
                      <img data-native-menu="" src={p.detail} alt={p.name || "첨부 이미지"} className="h-24 w-24 object-cover" />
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
                    {toRelativePath(p.name || p.path || p.kind, workspaceDir)}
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
              <div className="flex items-center justify-end gap-1 pointer-coarse:gap-1.5 -mr-1.5 select-none">
                <div className="flex items-center gap-1 sm:opacity-0 sm:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
                  {onRetry && message.text && (
                    <button
                      type="button"
                      onClick={() => onRetry(message.id, message.text)}
                      title="다시 보내기 (입력창에 불러오기)"
                      className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[12px] text-faint hover:text-accent hover:bg-panel2 cursor-pointer"
                    >
                      <RotateCcw size={11} />
                      <span>다시 시도</span>
                    </button>
                  )}
                  {checkpointId && onRestoreCheckpoint && (
                    <button
                      type="button"
                      onClick={() => onRestoreCheckpoint(checkpointId, message.text.slice(0, 60))}
                      disabled={Boolean(checkpointUnavailable)}
                      title={checkpointUnavailable || "이 턴 이전 워크스페이스 상태로 복원"}
                      className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[12px] text-faint hover:text-warning hover:bg-panel2 cursor-pointer"
                    >
                      <History size={11} />
                      <span>{checkpointUnavailable || "이전으로 복원"}</span>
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

  const summaryBits: string[] = [];
  if (assistantLayout.readCount > 0) summaryBits.push(`읽기 ${assistantLayout.readCount}`);
  if (assistantLayout.editCount > 0) summaryBits.push(`수정 ${assistantLayout.editCount}`);
  if (assistantLayout.cmdCount > 0) summaryBits.push(`명령 ${assistantLayout.cmdCount}`);

  return (
    <ContextMenuArea
      items={turnCopy.items}
      header={turnMenuHeader(turn)}
      disabled={!(turn.text || assistantLayout.stepCount > 0 || turn.parts.length > 0)}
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
          <LiveElapsedBadge active={Boolean(streaming)} liveTiming={turn.liveTiming} created={turn.created} />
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
            {(turn.text || assistantLayout.stepCount > 0 || turn.parts.length > 0) && (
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
            {assistantLayout.stepNodes.length > 0 && (
              <div className="rounded-lg bg-panel2/35 border border-border overflow-hidden">
                <button
                  type="button"
                  onClick={() => setStepsExpanded((o) => !o)}
                  className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer select-none"
                >
                  <Layers size={13} className="text-accent shrink-0" />
                  <span className="font-medium text-text tabular-nums">작업 과정 {assistantLayout.stepCount}단계</span>
                  {summaryBits.length > 0 && (
                    <span className="text-[12px] text-faint truncate">· {summaryBits.join(" · ")}</span>
                  )}
                  <span className="ml-auto text-faint shrink-0">
                    {stepsExpanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                  </span>
                </button>
                {stepsExpanded && (
                  <div className="px-2.5 pb-2.5 pt-1.5 space-y-1.5 border-t border-border/60">
                    {assistantLayout.stepNodes}
                  </div>
                )}
              </div>
            )}
            {assistantLayout.bodyNodes}
          </div>
        </RunCutContext.Provider>
      </article>
    </ContextMenuArea>
  );
});

function ReasoningCard({ part }: { part: ConversationPart }) {
  const cut = useContext(RunCutContext);
  const isRunning = !cut && (part.status === "running" || part.status === "streaming");
  const [open, setOpen] = useState(isRunning);

  useEffect(() => {
    if (!isRunning) setOpen(false);
  }, [isRunning]);

  const preview = (part.detail ?? "").trim().split("\n").slice(0, 2).join(" ");

  return (
    <div className="rounded-lg bg-panel2/45 border border-border overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer select-none"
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

function ReadGroupCard({
  items,
  workspaceId,
  workspaceDir,
  onJump,
}: {
  items: ConversationPart[];
  workspaceId: string;
  workspaceDir?: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
}) {
  const [open, setOpen] = useState(false);
  const paths = items
    .map((i) => toRelativePath(i.path, workspaceDir) || (typeof i.input?.pattern === "string" ? i.input.pattern : i.name))
    .filter(Boolean);
  const summary = items.length === 1
    ? `${items[0].name}: ${paths[0] ?? ""}`
    : `파일 읽기·검색 ${items.length}건`;

  return (
    <div className="rounded-lg bg-panel2/40 border border-border overflow-hidden">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="w-full flex items-center gap-2 px-2.5 py-1.5 text-left text-[12px] text-dim hover:text-text cursor-pointer select-none"
      >
        <FileSearch size={13} className="text-cyan shrink-0" />
        <span className="truncate flex-1 font-mono text-[12px]">{summary}</span>
        <span className="text-faint shrink-0">{open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}</span>
      </button>
      {open && (
        <div className="px-2.5 pb-2 pt-1 space-y-1.5 border-t border-border/60">
          {items.map((item) => {
            const rel = toRelativePath(item.path, workspaceDir);
            return (
              <div key={item.id} className="text-[12px] space-y-1">
                <div className="flex items-center gap-2">
                  <span className="font-mono text-dim">{item.name}</span>
                  {rel && (
                    <button
                      type="button"
                      onClick={() => onJump(workspaceId, rel)}
                      className="font-mono text-accent hover:underline truncate cursor-pointer"
                    >
                      {rel}
                    </button>
                  )}
                </div>
                {item.output && (
                  <pre className="p-2 rounded bg-code-bg border border-border text-[12px] font-mono text-dim overflow-x-auto max-h-40">
                    {item.output}
                  </pre>
                )}
              </div>
            );
          })}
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

export function ToolOperationCard({
  part,
  stopped,
  workspaceId,
  workspaceDir,
  onJump,
  background,
}: {
  part: ConversationPart;
  /** The call ran when its reply was stopped or cut (stoppedCalls): it did not fail. */
  stopped?: StoppedCallKind;
  workspaceId: string;
  workspaceDir?: string;
  onJump: (wsId: string, path: string, opts?: { line?: number; diff?: boolean }) => void;
  background?: ShellBackground;
}) {
  const lower = (part.name ?? "").toLowerCase();
  const isShell = SHELL_TOOLS.has(lower) || part.kind === "shell";
  const isEdit = EDIT_TOOLS.has(lower) || part.kind === "patch";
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
  const liveShell = isShell && isRunning && !isError;
  const shownOutput = stopped ? stoppedCallOutput(part) : part.output || (!part.diff && !part.error ? part.detail : "") || "";
  // What a stopped call printed before the stop stays in sight.
  const [open, setOpen] = useState(isRunning || isError || Boolean(part.diff) || Boolean(stopped && shownOutput));
  useEffect(() => {
    if (liveShell) setOpen(true);
  }, [liveShell]);
  const offerBackground = liveShell && Boolean(background);
  const hasBody = Boolean(part.diff || error || shownOutput || offerBackground);

  const relPath = toRelativePath(part.path, workspaceDir);
  const commandLine = typeof part.input?.command === "string" ? part.input.command : "";
  const headerText = isShell
    ? commandLine || part.title || part.name || "셸 명령"
    : isEdit
      ? relPath || part.title || part.name || "파일 수정"
      : part.title || part.name || part.kind;
  const locations = (part.locations ?? []).filter((loc) => Boolean(loc.path));
  const primaryLoc = locations[0];
  const primaryLine = primaryLoc?.line && primaryLoc.line > 0 ? primaryLoc.line : undefined;

  return (
    <div
      data-tool-card
      data-tool-status={isError ? "error" : isRunning ? "running" : unfinished ? "unfinished" : halted ? "stopped" : "done"}
      data-tool-call={part.call || undefined}
      data-tool-shell={isShell || undefined}
      className={cn(
        "rounded-lg border overflow-hidden",
        isError ? "bg-danger/8 border-danger/35" : "bg-panel2/45 border-border",
      )}
    >
      <div className="flex items-center gap-2 px-2.5 py-1.5 text-[12px]">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          className="flex items-center gap-2 flex-1 min-w-0 text-left cursor-pointer"
        >
          <span className="shrink-0">
            {isError ? (
              <AlertTriangle size={13} className="text-danger" />
            ) : isShell ? (
              <Terminal size={13} className="text-green" />
            ) : isEdit ? (
              <FileDiff size={13} className="text-yellow" />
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
        </button>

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

        <span
          className={cn(
            "text-[12px] px-1.5 py-0.5 rounded font-medium shrink-0 select-none",
            isError
              ? "bg-danger/20 text-danger"
              : isRunning
                ? "bg-status-running/20 text-status-running"
                : unfinished
                  ? "bg-warning/15 text-warning"
                  : "bg-panel3 text-dim",
          )}
        >
          {isError ? "오류" : isRunning ? "실행 중" : unfinished ? CUT_RUN.step : halted ? INTERRUPTED.label : "완료"}
        </span>

        <button type="button" onClick={() => setOpen((o) => !o)} className="text-faint hover:text-text cursor-pointer">
          {open ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
        </button>
      </div>

      {open && (hasBody || locations.length > 1 || Boolean(part.intent)) && (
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
