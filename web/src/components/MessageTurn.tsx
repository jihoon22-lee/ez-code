import { pendingOffersResend, pendingStatusLabel, type PendingState } from "../lib/pending-status";
import { lazy, memo, startTransition, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, Check, FileCode2, History, Layers, RotateCcw, X } from "lucide-react";
import { writeClipboard } from "../lib/conversation-actions";
import { attachmentName, stoppedCalls } from "../lib/conversation-format";
import { StepChoices } from "../lib/step-choices";
import { buildAssistantTimeline, type AssistantTimelineEntry } from "../lib/tool-grouping";
import { workspaceFolder } from "../lib/file-link";
import { hasInlineUIFences, splitInlineUISegments } from "../lib/inline-ui";
import { extractFencedLangs, getWorkerCachedMarkdownHtml, putWorkerCachedMarkdownHtml, renderMarkdownHtml, subscribeShikiReady } from "../lib/markdown";
import { hasMarkdownWorkerSupport, renderMarkdownInWorker } from "../lib/markdown-worker-client";
import type { GroupedTurn } from "../lib/turn-grouping";
import type { AttentionItem, GeneratedSurfaceEntry } from "../lib/types";
import type { ScopedSurface } from "../lib/scoped-surfaces";
import { cn, modelLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ContextMenuArea } from "../ui/action-menu";
import { countRender } from "../lib/render-probe";
import { useCoarsePointer } from "../ui/use-coarse-pointer";
import { AttentionCard } from "./AttentionCard";
import { CardPlace } from "./RequestJump";
import type { InlineCardActionEvent } from "./A2UIInteractiveBlocks";
import { RichCard } from "./RichCard";
import { SurfaceChip } from "./SurfaceChip";
import type { ShellBackground } from "./ShellToolLive";
import { InterruptedMark, StepGroup, StepLine, type StepPlace } from "./turn/ToolLines";
import { TurnHead, TurnHeadTouch, turnMenu, turnMenuDetail, turnMenuHeader, turnName, useTurnCopy, type TurnTools } from "./turn/TurnHead";
import { PerformanceDetail } from "./turn/TurnPerformance";
import { useTurnSpeech, type TurnSpeechTarget } from "./turn/use-turn-speech";

const LazyMermaidDiagram = lazy(() => import("./MermaidDiagram"));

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

/** The turn that owns an open menu is marked like rows, tabs and cards (the menu sets data-state on it). */
const TURN = "group/turn -mx-2 px-2 rounded-lg data-[state=open]:bg-panel2/60 data-[state=open]:ring-1 data-[state=open]:ring-accent/55";
const HIGHLIGHT = "ring-2 ring-accent/70 bg-accent/8";

/**
 * Whether the button of a turn can stand beside what the turn begins with, on
 * a touch screen: lines go around it. A card, a code block and a table would
 * be as narrow as what is left of the width, from top to bottom.
 */
function goesAround(first: AssistantTimelineEntry | undefined): boolean {
  if (first?.kind === "prose") return !/^\s*(```|~~~|\||<|!\[|\$\$)/.test(first.text);
  return first?.kind === "step" || first?.kind === "group" || first?.kind === "interrupted";
}

function Notice({ children, ...data }: { children: string; "data-turn-unverified"?: boolean }) {
  return (
    <p {...data} className="flex items-start gap-1.5 pb-2 text-12 text-warning">
      <AlertTriangle size={12} className="mt-[3px] shrink-0" />
      {children}
    </p>
  );
}

const NO_PANELS: ScopedSurface[] = [];
const NO_CALLS: readonly string[] = [];

export const MessageTurn = memo(function MessageTurn({
  turn,
  assistantLabel,
  modelChanged,
  workspaceId,
  workspaceDir,
  surfaces,
  panels = NO_PANELS,
  attentionItems,
  askedElsewhere = NO_CALLS,
  streaming,
  working,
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
  choices,
  ttsTarget,
}: {
  turn: GroupedTurn;
  /** The Provider that answers. */
  assistantLabel: string;
  /** This answer comes from another model than the one before it. */
  modelChanged?: boolean;
  workspaceId: string;
  workspaceDir?: string;
  surfaces: GeneratedSurfaceEntry[];
  /** Panels whose shown revision a message of this turn wrote: a chip each, which opens the tools' Surface tab. */
  panels?: ScopedSurface[];
  attentionItems: AttentionItem[];
  /** Calls of this turn whose card stands below the conversation. */
  askedElsewhere?: readonly string[];
  streaming?: boolean;
  /** The run goes on and this is its answer, also between two of its steps. */
  working?: boolean;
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
  /** What the reader opened in this conversation. The pane keeps it: a turn out of sight is not drawn. */
  choices?: StepChoices;
  /** OpenCode 2.6.3+ TTS target for assistant turns when a speech model is selected. */
  ttsTarget?: TurnSpeechTarget;
}) {
  countRender("turn");
  const jumpToFile = useUI((s) => s.jumpToFile);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const skipHighlight = Boolean(streaming && reducedMotion);
  const touch = useCoarsePointer();
  const [perfOpen, setPerfOpen] = useState(false);
  const copying = useTurnCopy(turn, workspaceDir, surfaces);
  const spoken = turn.kind === "assistant" && !streaming && ttsTarget ? turn.text.trim() : "";
  const speech = useTurnSpeech(spoken, spoken ? ttsTarget : undefined);
  const asked = turn.kind === "user" ? turn.message : undefined;
  const perf = turn.kind === "assistant" && !streaming ? turn.performance : undefined;
  const tools: TurnTools = {
    ...copying,
    copyWithQuestion: onCopyWithQuestion && (() => onCopyWithQuestion(turn.key)),
    copyFromHere: onCopyFromHere && (() => onCopyFromHere(turn.key)),
    select: onStartSelect && (() => onStartSelect(turn.key)),
    retry: onRetry && (!asked || asked.text) ? () => onRetry(turn.id, asked?.text ?? "") : undefined,
    restore: asked && checkpointId && onRestoreCheckpoint ? { reason: checkpointUnavailable, run: () => onRestoreCheckpoint(checkpointId, asked.text.slice(0, 60)) } : undefined,
    speech: spoken && ttsTarget ? { ...speech, model: ttsTarget.model } : undefined,
    performance: perf ? { of: perf, open: perfOpen, toggle: () => setPerfOpen(!perfOpen) } : undefined,
  };
  const menu = {
    items: turnMenu(turn, tools),
    header: turnMenuHeader(turn),
    detail: touch ? turnMenuDetail(turn, assistantLabel) : undefined,
  };
  // On touch a long-press on text is the platform's text selection: the
  // turn's menu then opens from its "…", not from the text.
  const textKeepsNativeMenu = touch ? "" : undefined;

  const [ownChoices] = useState(() => new StepChoices());
  const opened = choices ?? ownChoices;
  const live = Boolean(working || streaming);
  const timeline = useMemo(() => {
    if (turn.kind === "user") return [];
    return buildAssistantTimeline({
      parts: turn.parts,
      turnText: turn.text,
      stopped: stoppedCalls(turn, Boolean(cutShort), live),
      cutShort: Boolean(cutShort),
      live,
      choices: opened,
      surfaces,
      panels,
      attentionItems,
      askedElsewhere,
    });
  }, [turn, cutShort, live, opened, surfaces, panels, attentionItems, askedElsewhere]);
  const place: StepPlace = { workspaceId, workspaceDir, onJump: jumpToFile, background, choices: opened };

  if (turn.kind === "user") {
    const message = turn.message;
    const imageParts = (message.parts ?? []).filter(
      (p) => (p.detail && p.detail.startsWith("data:image/")) || /\.(png|jpe?g|gif|webp)$/i.test(p.name ?? ""),
    );
    const chipParts = (message.parts ?? []).filter((p) => !imageParts.includes(p));

    const pending = message.pending;

    return (
      <ContextMenuArea {...menu} disabled={Boolean(pending)}>
        <article
          aria-label={turnName(turn)}
          data-message-id={message.id}
          data-turn-key={turn.key}
          data-pending={pending}
          data-pending-stale={message.pendingStale || undefined}
          className={cn(TURN, touch ? "py-[10px]" : "pb-1", highlighted && HIGHLIGHT)}
        >
          {!touch && (pending ? <div className="h-24px" /> : <TurnHead turn={turn} provider={assistantLabel} tools={tools} />)}
          <div className="flex items-start justify-end">
            {touch && !pending && <TurnHeadTouch turn={turn} provider={assistantLabel} tools={tools} />}
            <div
              className={cn(
                "min-w-0 max-w-[85%] rounded-2xl px-3.5 py-2.5 text-14 text-text space-y-2",
                pending === "failed" ? "bg-danger/10" : "bg-panel2",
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
                        className="rounded-lg overflow-hidden cursor-pointer"
                      >
                        <img data-native-menu="" src={p.detail} alt={p.name || "첨부 이미지"} loading="lazy" decoding="async" className="h-24 w-24 object-cover" />
                      </button>
                    ) : (
                      <span key={p.id} className="inline-flex items-center gap-1 min-w-0 text-12 font-mono text-dim">
                        <FileCode2 size={12} className="shrink-0" />
                        <span className="truncate">{p.name || "image"}</span>
                      </span>
                    ),
                  )}
                </div>
              )}
              {chipParts.length > 0 && (
                <div className="flex flex-wrap gap-x-3 gap-y-1">
                  {chipParts.map((p) => (
                    <span key={p.id} className="inline-flex items-center gap-1 min-w-0 text-12 font-mono text-dim">
                      <FileCode2 size={12} className="shrink-0" />
                      <span className="truncate">{attachmentName(p, workspaceDir)}</span>
                    </span>
                  ))}
                </div>
              )}
              {message.text && <div data-native-menu={textKeepsNativeMenu} className="whitespace-pre-wrap break-words leading-relaxed">{message.text}</div>}
              {pending && (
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
              )}
            </div>
          </div>
          {checkpointId && checkpointUnavailable && (
            <p className="flex items-start justify-end gap-1 pt-1 text-12 text-faint">
              <History size={12} className="mt-[3px] shrink-0" />
              {checkpointUnavailable}
            </p>
          )}
        </article>
      </ContextMenuArea>
    );
  }

  const empty = !turn.text && timeline.length === 0 && turn.parts.length === 0;
  const button = touch && !empty && <TurnHeadTouch turn={turn} provider={assistantLabel} tools={tools} />;
  const beside = goesAround(timeline[0]);
  // The line of a step is as high as the button. Beside text, and alone, the button needs less air above it.
  const raised = !beside || timeline[0].kind === "prose";
  return (
    <ContextMenuArea {...menu} disabled={empty}>
      <article
        aria-label={turnName(turn)}
        data-message-id={turn.id}
        data-turn-key={turn.key}
        className={cn(TURN, touch ? "flow-root py-[10px]" : "pb-1", highlighted && HIGHLIGHT)}
      >
        {!touch && (empty ? <div className="h-24px" /> : <TurnHead turn={turn} provider={assistantLabel} modelChanged={modelChanged} streaming={streaming} tools={tools} />)}
        {button &&
          (modelChanged && turn.model ? (
            <div className="flex items-center text-12 text-dim">
              <span title={turn.model} className="flex-1 min-w-0 truncate">{modelLabel(turn.model)}</span>
              {button}
            </div>
          ) : (
            // A line of its own would be empty.
            <div className={cn("flex justify-end -mr-2", beside && "float-right", raised && "-mt-[10px]")}>{button}</div>
          ))}

        {perf && perfOpen && <PerformanceDetail perf={perf} />}

        {turn.truncated && (
          <Notice>긴 응답의 실시간 미리보기 한도에 도달했습니다. 완료 후 전체 내용이 자동 동기화됩니다.</Notice>
        )}
        {turn.unverified && (
          <Notice data-turn-unverified>연결이 끊긴 동안 시작된 응답이라 앞부분이 빠져 있을 수 있습니다. 완료 후 전체 내용이 자동 동기화됩니다.</Notice>
        )}

        {/* Steps that follow one another stand close together; everything else has air around it. */}
        <div data-native-menu={textKeepsNativeMenu} className="[&>*+*]:mt-2.5 [&>[data-line]+[data-line]]:mt-0.5">
          {timeline.map((entry) => {
            switch (entry.kind) {
              case "prose":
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
              case "step":
                return <StepLine key={entry.id} step={entry.step} place={place} />;
              case "group":
                return <StepGroup key={entry.id} id={entry.id} steps={entry.steps} place={place} />;
              case "interrupted":
                return <InterruptedMark key={entry.id} />;
              case "surface":
                return (
                  <CardPlace key={entry.id} id={entry.id}>
                    <RichCard entry={entry.entry} workspaceId={workspaceId} onSubmitted={onSurfaceUpdated} onInlineAction={onInlineAction} />
                  </CardPlace>
                );
              case "panel":
                return <SurfaceChip key={entry.id} panel={entry.panel} workspaceId={workspaceId} />;
              case "attention":
                return (
                  <CardPlace key={entry.id} id={entry.id}>
                    <AttentionCard item={entry.item} inline />
                  </CardPlace>
                );
            }
          })}
        </div>
      </article>
    </ContextMenuArea>
  );
});
