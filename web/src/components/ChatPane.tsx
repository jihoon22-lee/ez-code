import { HistoryTarget } from "./HistoryTarget";
import { conversationMatches } from "../lib/conversation-search";
import { useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type Ref, type RefObject } from "react";
import * as DialogPrimitive from "@radix-ui/react-dialog";
import { defaultRangeExtractor, useVirtualizer, type Virtualizer } from "@tanstack/react-virtual";
import {
  AlertTriangle,
  ArrowDown,
  Check,
  CheckSquare,
  CloudOff,
  ChevronDown,
  ClipboardCopy,
  ChevronUp,
  ListChecks,
  GitBranch,
  GitCompareArrows,
  MessageSquare,
  PanelRight,
  Pencil,
  RotateCcw,
  Search,
  X,
} from "lucide-react";
import { api, ApiError } from "../lib/api";
import { useSessionAudio } from "../lib/session-audio";
import { retryingRead, transient } from "../lib/retrying-read";
import {
  loadCheckpoints,
  matchCheckpoints,
  RESTORE_TEXT,
  restoreConfirmText,
  restoreToastKey,
  restoreWithUndo,
  undoFailedRestore,
  useRestoreFailure,
  type RestoreDeps,
  type SessionCheckpoint,
} from "../lib/checkpoints";
import { createCoalescedTask, createThrottle, type CoalescedTask } from "../lib/coalesce";
import { createTranscriptFollow, followBottomOnResize } from "../lib/follow-bottom";
import { mergeDraft } from "../lib/draft-merge";
import {
  announce,
  copyConversation,
  exportCapability,
  conversationExportActions,
  conversationExportState,
  SELECT_MODE,
  useConversationBusy,
  type CopyFormat,
} from "../lib/conversation-actions";
import { copyRange, exportTurns, type TurnContext } from "../lib/turn-actions";
import {
  applyHistoryHead,
  createDisplayBuilder,
  createGapLatch,
  EMPTY_OVERLAY,
  mergeOlderPage,
  nextTailSeq,
  overlayIsEmpty,
  overlayWithReasoning,
  overlayWithText,
  overlayWithTool,
  retireOverlay,
  type HistoryPage,
  type HistoryResponse,
  type LiveOverlay,
} from "../lib/conversation-state";
import { buildConversationEntries, CONVERSATION_TERMS } from "../lib/menus/conversation-menus";
import { backgroundOffered, requestBackground, useSessionControls } from "../lib/session-controls";
import { countRender } from "../lib/render-probe";
import { useWorkspaceGit, workspaceGit } from "../store/workspace-git";
import { createListKeeper, createTurnGrouper, type GroupedTurn } from "../lib/turn-grouping";
import { chipsByMessage, hasScopedSurfaces, type ScopedSurface } from "../lib/scoped-surfaces";
import { useProjectPanels } from "../store/scoped-surfaces";
import type { InlineCardActionEvent } from "./A2UIInteractiveBlocks";
import {
  EMPTY_SELECTION,
  pruneSelection,
  rekeySelection,
  selectableKeys,
  selectAll,
  selectedTurns,
  toggleTurn,
  turnsFrom,
  turnWithQuestion,
  type TurnSelection,
} from "../lib/turn-selection";
import type { AttentionItem, GeneratedSurfaceEntry, Message, Session } from "../lib/types";
import { formatClockTime, isRunningStatus, workspaceLabel } from "../lib/utils";
import { StreamText } from "../stream-text";
import {
  getCachedSessionDetail,
  requestStreamSnapshot,
  setCachedSessionDetail,
  streamBus,
  trimInactiveSessionDetails,
  useAppStore,
} from "../store/app-store";
import { isUserTyping } from "../lib/input-priority";
import {
  discardPending,
  getPendingPrompts,
  reconcileSessionPending,
  recheckReceipts,
  retryPrompt,
  usePendingPrompts,
} from "../store/pending-prompts";
import { renameSession } from "../store/session-actions";
import { storedSession } from "../store/session-storage";
import { toast, useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ActionMenu } from "../ui/action-menu";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { Button } from "../ui/primitives";
import { BoundaryGrantsChip } from "./ProjectBoundary";
import { AttentionCard } from "./AttentionCard";
import { CutRunNotice } from "./CutRunNotice";
import { Composer } from "./Composer";
import { SessionTreeModal } from "./modals/SessionTreeModal";
import { MessageTurn } from "./MessageTurn";
import { CompactionBanner, RetryIndicator } from "./SessionActivity";
import { SessionBar, type WorkspaceChanges } from "./SessionBar";
import { SessionChecklist, useChecklist } from "./SessionChecklist";
import { StateBadge } from "./SessionProgress";
import type { ShellBackground } from "./ShellToolLive";
import { pendingStatusLabel } from "../lib/pending-status";
import { isImeEnter, shortcutLabel } from "../lib/shortcuts";
import { SelectableTurn, SelectionBar } from "./TurnSelection";

const EMPTY_SURFACES: GeneratedSurfaceEntry[] = [];
const EMPTY_PANELS: ScopedSurface[] = [];
const SETTLE_ATTEMPTS = 4;
const SETTLE_RETRY_MS = 700;
const GAP_REFETCH_MS = 1000;
const HISTORY_RETRY_MS = 1500;
const HISTORY_RETRY_MAX_MS = 30000;
const EMPTY_ATTENTION: AttentionItem[] = [];

/** Key handling of the session title input; Enter submits the form natively. */
export function titleKeyDown(
  e: { key: string; isComposing?: boolean; keyCode?: number; nativeEvent?: { isComposing?: boolean }; preventDefault: () => void },
  stopRename: () => void,
) {
  // Committing an IME syllable must not submit the form with half a title.
  if (e.key === "Enter" && isImeEnter(e)) e.preventDefault();
  else if (e.key === "Escape") stopRename();
}

// Keep recent turns mounted for copy, keyboard navigation and streaming
// at the tail. Elsewhere keep one neighbour on either side so that a
// prepend can still measure the row after a re-keyed first answer.
// In CPU Saver Mode, cap tail overscan to 2 so off-screen turns don't add
// DOM nodes or layout work during software rendering.
const transcriptRangeNormal: typeof defaultRangeExtractor = (range) =>
  defaultRangeExtractor(range.endIndex === range.count - 1 ? { ...range, overscan: 8 } : range);
const transcriptRangeReduced: typeof defaultRangeExtractor = (range) =>
  defaultRangeExtractor(range.endIndex === range.count - 1 ? { ...range, overscan: 2 } : range);

type TurnWindow = Virtualizer<HTMLDivElement, HTMLDivElement, string | number>;

// A growing message can resize a row, change the visible range, and scroll
// the transcript. Only the window of rows needs those updates. The pane
// uses the handle when prepending history or jumping to a search result.
function TranscriptRows({
  ref, scrollRef, turnKeys, reducedMotion, onHeight, children,
}: {
  ref: Ref<TurnWindow>;
  scrollRef: RefObject<HTMLDivElement | null>;
  turnKeys: readonly string[];
  reducedMotion: boolean;
  /** All rows together have another height, which the page just got. */
  onHeight: () => void;
  children: (index: number) => ReactNode;
}) {
  countRender("window");
  const getItemKey = useCallback((index: number) => turnKeys[index] ?? index, [turnKeys]);
  const height = useRef(0);
  const rows = useVirtualizer<HTMLDivElement, HTMLDivElement, string | number>({
    // Measuring a growing answer changes the height on every batch.
    // Let the virtualizer own the positions without rendering the pane
    // a second time when the visible range stayed the same.
    directDomUpdates: true,
    count: turnKeys.length,
    getScrollElement: () => scrollRef.current,
    getItemKey,
    // Keep the visible row at its offset during the same layout commit as
    // the prepend. A queued animation frame can run before React commits.
    anchorTo: "end",
    // Only anchor key changes. The virtualizer's end gap is nonnegative,
    // so this disables its independent bottom pin on row resize. Our
    // follower distinguishes streaming growth from a card the reader opens.
    scrollEndThreshold: -1,
    estimateSize: () => 150,
    overscan: 1,
    rangeExtractor: reducedMotion ? transcriptRangeReduced : transcriptRangeNormal,
    onChange: (rows) => {
      const total = rows.getTotalSize();
      if (total === height.current) return;
      height.current = total;
      onHeight();
    },
  });
  useImperativeHandle(ref, () => rows, [rows]);
  return (
    <div ref={rows.containerRef} style={{ position: "relative", width: "100%" }}>
      {rows.getVirtualItems().map(({ key, index }) => (
        <div
          key={key}
          data-index={index}
          data-transcript-row
          ref={rows.measureElement}
          style={{ position: "absolute", top: 0, left: 0, width: "100%" }}
        >
          {children(index)}
        </div>
      ))}
    </div>
  );
}

function requestKey(item: AttentionItem) {
  return JSON.stringify([item.session, item.kind, item.id, item.epoch, item.version]);
}

function sameAttentionList(a: AttentionItem[], b: AttentionItem[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

export function ChatPane({
  session,
  parent,
  focused,
  leading,
}: {
  session: Session;
  /** Set when this pane shows a sub-agent session of `parent`. */
  parent?: Session;
  focused: boolean;
  /**
   * Shown in the context bar after the status badge (the sub-agent chips).
   * Where the session runs then moves into the badge's tooltip.
   */
  leading?: ReactNode;
}) {
  countRender("pane");
  const project = useAppStore((s) => s.projects.find((p) => p.id === session.project));
  const features = useAppStore((s) => s.features);
  const provider = useAppStore((s) => s.providers.find((p) => p.id === session.provider));
  const sessionAttentionRef = useRef<AttentionItem[]>(EMPTY_ATTENTION);
  const sessionAttention = useAppStore((s) => {
    const filtered = s.attention.filter((a) => a.session === session.key);
    const next = filtered.length === 0 ? EMPTY_ATTENTION : filtered;
    if (sameAttentionList(sessionAttentionRef.current, next)) {
      return sessionAttentionRef.current;
    }
    sessionAttentionRef.current = next;
    return next;
  });

  const setMobileToolsOpen = useUI((s) => s.setMobileToolsOpen);
  const setCollaborateSessionKey = useUI((s) => s.setCollaborateSessionKey);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const reducedMotionRef = useRef(reducedMotion);
  reducedMotionRef.current = reducedMotion;

  const workspace = useMemo(
    () => project?.workspaces.find((w) => w.id === session.workspace),
    [project, session.workspace],
  );
  const scope = session.storageScope ?? "";
  const audio = useSessionAudio(session, provider, features.includes("opencode-media-v2"));
  const speech = audio?.selected.speech;
  const ttsTarget = useMemo(() => speech ? {
    providerId: session.provider, project: session.project, workspace: session.workspace,
    storageScope: session.storageScope ?? "", model: speech,
  } : undefined, [speech, session.provider, session.project, session.workspace, session.storageScope]);
  // The project name is already shown: a checkout in the project's own folder
  // reads as its branch (or nothing), other worktrees by their label.
  const workspaceText = workspace
    ? workspace.directory.replace(/\/+$/, "").endsWith(`/${project?.name ?? ""}`)
      ? workspace.branch ?? ""
      : workspaceLabel(workspace)
    : "";

  const cachedInit = useMemo(() => getCachedSessionDetail(session.key), [session.key]);
  const [history, setHistory] = useState<HistoryPage>(() => ({
    messages: cachedInit?.messages ?? [],
    olderCursor: cachedInit?.olderCursor ?? "",
    trimmed: cachedInit?.trimmed,
  }));
  useEffect(() => {
    const layout = useUI.getState().layout;
    trimInactiveSessionDetails([session.key, layout.left.active ?? "", layout.right?.active ?? ""]);
  }, [session.key]);
  const historyRef = useRef(history);
  const olderHeader = useRef<HTMLDivElement>(null);
  const scrollInput = useRef(0);
  const prepend = useRef<{
    page: HistoryPage;
    firstKey?: string;
    next?: { key: string; start: number };
    top: number;
    height: number;
    removedHeader: number;
  } | null>(null);
  const [loading, setLoading] = useState(() => !cachedInit);
  const [historyError, setHistoryError] = useState("");
  const [offlineHistory, setOfflineHistory] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [awaitingHead, setAwaitingHead] = useState(true);
  const pageFetch = useRef<AbortController | undefined>(undefined);
  useEffect(() => () => pageFetch.current?.abort(), [session.key, scope]);
  const [olderError, setOlderError] = useState("");
  const messages = history.messages;
  const olderCursor = history.olderCursor;

  // Live streaming overlay (never mutates canonical messages)
  const [overlay, setOverlay] = useState<LiveOverlay>(EMPTY_OVERLAY);
  // Source of truth for the overlay. Written only by apply/clear/retire (never
  // during render, where a sync-lane render could rewind it to an older state).
  const overlayRef = useRef(overlay);
  const textBufRef = useRef(new StreamText());
  const reasoningBufRef = useRef(new StreamText());
  const pendingPrompts = usePendingPrompts(session.key);
  // The Daemon settles an uncertain send on its own schedule and reports it
  // only as a change of the session row (its sending mark ends). Read the
  // receipts of uncertain bubbles again then, and when the pane mounts, so a
  // bubble keeps its state until the Daemon has decided it. The row also
  // changes with Native's session updates during a run: at most one read a
  // second, the last change always followed by one.
  const receiptRecheckRef = useRef<ReturnType<typeof createThrottle> | null>(null);
  useEffect(() => {
    const throttle = createThrottle(() => void recheckReceipts(session.key), 1000);
    receiptRecheckRef.current = throttle;
    return () => {
      throttle.cancel();
      receiptRecheckRef.current = null;
    };
  }, [session.key]);
  useEffect(() => {
    if (getPendingPrompts(session.key).pending.some((p) => p.state === "uncertain")) receiptRecheckRef.current?.call();
  }, [session]);

  const [surfaces, setSurfaces] = useState<GeneratedSurfaceEntry[]>(() => cachedInit?.surfaces ?? []);
  const checklist = useChecklist(session);
  const [progressOpen, setProgressOpen] = useState(false);
  const [treeOpen, setTreeOpen] = useState(false);
  const [checkpoints, setCheckpoints] = useState<SessionCheckpoint[]>([]);
  const [restoreTarget, setRestoreTarget] = useState<{ id: string; label: string } | null>(null);
  // The change bar reads the workspace's shared Git status, which follows
  // changes in the workspace and a stream that came back on its own.
  const git = useWorkspaceGit(session.workspace);
  const changes = useMemo<WorkspaceChanges | undefined>(() => {
    const staged = git.data?.staged?.length ?? 0;
    const total = staged + (git.data?.unstaged?.length ?? 0);
    return git.data?.available && total > 0 ? { total, staged, branch: git.data.branch } : undefined;
  }, [git.data]);

  // Inline title rename state
  const editingTitle = useUI((s) => s.renamingKey === session.key);
  const stopRename = useUI((s) => s.stopRename);
  const startRename = useUI((s) => s.startRename);
  const [titleDraft, setTitleDraft] = useState(session.title);

  // In-chat search state (Cmd/Ctrl+F)
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [searchTools, setSearchTools] = useState(false);
  const [searchCursor, setSearchCursor] = useState(0);
  const searchInputRef = useRef<HTMLInputElement>(null);

  // Selection mode: turns picked by key for copying or exporting together.
  const [selecting, setSelecting] = useState(false);
  const [selection, setSelection] = useState<TurnSelection>(EMPTY_SELECTION);

  const scrollRef = useRef<HTMLDivElement>(null);
  const transcriptRef = useRef<HTMLDivElement>(null);
  const [showScrollBtn, setShowScrollBtn] = useState(false);
  // Whether the transcript follows its last line (lib/follow-bottom.ts).
  const [transcriptFollow] = useState(() => createTranscriptFollow(setShowScrollBtn));

  const running = isRunningStatus(session.status);
  // The last run ended with its Provider process (a Daemon with the field).
  const runCut = Boolean(session.cut) && session.status === "interrupted";

  const surfSeqRef = useRef(0);
  const wasRunningRef = useRef(running);
  const runningRef = useRef(running);
  runningRef.current = running;
  const runRef = useRef(0);
  const runStartSeqRef = useRef(0);
  const idleSeqRef = useRef(0);
  // Set on running -> idle until canonical history covers the live overlay.
  // Only reads started by the settle step count as attempts.
  const settleRef = useRef<{ attempts: number; timer: number | null; wanted: boolean } | null>(null);
  const [settling, setSettling] = useState(false);
  const historyTaskRef = useRef<CoalescedTask | null>(null);
  const afterRunRef = useRef<{ commandsBeforeSeq: number; idleSeq: number } | undefined>(undefined);

  const requestHistory = useCallback(() => historyTaskRef.current?.request(), []);

  const clearOverlay = useCallback(() => {
    textBufRef.current = new StreamText();
    reasoningBufRef.current = new StreamText();
    overlayRef.current = EMPTY_OVERLAY;
    setOverlay(EMPTY_OVERLAY);
  }, []);

  const endSettle = useCallback((clear: boolean) => {
    if (settleRef.current?.timer) window.clearTimeout(settleRef.current.timer);
    settleRef.current = null;
    setSettling(false);
    if (clear) clearOverlay();
  }, [clearOverlay]);

  // One settle attempt finished (read ok or not): stop when covered, else
  // read again until the bounded budget is spent.
  const settleStep = useCallback(
    (covered: boolean, readOk: boolean) => {
      const settle = settleRef.current;
      if (!settle || runningRef.current) return;
      if (covered) {
        endSettle(true);
      } else if (++settle.attempts >= SETTLE_ATTEMPTS) {
        // Bounded fallback: drop a stale overlay only when history was read.
        endSettle(readOk);
      } else {
        settle.timer = window.setTimeout(() => {
          settle.timer = null;
          settle.wanted = true;
          requestHistory();
        }, SETTLE_RETRY_MS);
      }
    },
    [endSettle, requestHistory],
  );

  // Runs after every online head page: retires covered overlay entries and,
  // for a settle read, decides whether the run's live text is now canonical.
  const afterCanonical = useCallback(
    (canonical: Message[], settleRead: boolean) => {
      if (settleRead && settleRef.current && !runningRef.current) {
        afterRunRef.current = { commandsBeforeSeq: runStartSeqRef.current, idleSeq: idleSeqRef.current };
      }
      const retired = retireOverlay(overlayRef.current, canonical);
      if (retired !== overlayRef.current) {
        overlayRef.current = retired;
        setOverlay(retired);
      }
      if (settleRead) settleStep(overlayIsEmpty(retired), true);
    },
    [settleStep],
  );

  useEffect(() => {
    const url = `/api/sessions/${encodeURIComponent(session.key)}/messages?timeline=1`;
    const task = createCoalescedTask(async (signal) => {
      const settle = settleRef.current;
      const settleRead = Boolean(settle?.wanted);
      if (settle) settle.wanted = false;
      let ok = false;
      try {
        const res = await api<HistoryResponse>(url, { signal, sessionStore: scope });
        if (signal.aborted) return;
        const next = applyHistoryHead(historyRef.current, res);
        setOfflineHistory(next.offline);
        setHistoryError("");
        if (next.offline) return;
        ok = true;
        const page = { messages: next.messages, olderCursor: next.olderCursor };
        historyRef.current = page;
        setHistory(page);
        setCachedSessionDetail(session.key, page, scope);
        afterCanonical(page.messages, settleRead);
      } catch (err) {
        if (signal.aborted) return;
        setHistoryError(err instanceof ApiError ? err.message : "대화 기록을 불러오지 못했습니다.");
      } finally {
        if (!signal.aborted) {
          setLoading(false);
          setAwaitingHead(false);
          if (settleRead && !ok) settleStep(false, false);
        }
      }
    });
    historyTaskRef.current = task;
    return () => {
      task.dispose();
      if (historyTaskRef.current === task) historyTaskRef.current = null;
      if (settleRef.current?.timer) window.clearTimeout(settleRef.current.timer);
      settleRef.current = null;
    };
  }, [session.key, scope, afterCanonical, settleStep]);

  // The surfaces are read on an event. A read that fails is tried again by
  // itself: otherwise what is shown stays as it was until the next event,
  // with nothing to say that it is old.
  const surfaceRead = useMemo(
    () => retryingRead(async () => {
      const seq = ++surfSeqRef.current;
      const res = await api<{ surfaces?: GeneratedSurfaceEntry[] }>(
        `/api/sessions/${encodeURIComponent(session.key)}/surfaces`, { sessionStore: scope },
      );
      if (seq !== surfSeqRef.current) return;
      const next = res.surfaces ?? [];
      setSurfaces(next);
      setCachedSessionDetail(session.key, { surfaces: next }, scope);
    }, { again: transient }),
    [session.key, scope],
  );
  useEffect(() => () => surfaceRead.stop(), [surfaceRead]);
  const fetchSurfaces = surfaceRead.run;

  const fetchCheckpoints = useCallback(async () => {
    // Null when the read failed or a newer read of this session overtook it:
    // the list on screen stays. The read also brings back a restore that left
    // the files mixed, which the banner above the transcript shows.
    const list = await loadCheckpoints(session.key);
    if (list) setCheckpoints(list);
  }, [session.key]);

  const fetchGitSummary = useCallback(async () => {
    if (session.workspace) await workspaceGit.reload(session.workspace);
  }, [session.workspace]);

  useEffect(() => {
    transcriptFollow.pinned = true;
    requestHistory();
    void fetchSurfaces();
    void fetchCheckpoints();
  }, [session.key, requestHistory, fetchSurfaces, fetchCheckpoints, transcriptFollow]);

  // A session older than the question is refused what it asks its Provider
  // until its Project has the answer. Once it has (from the notice above the
  // composer, the settings or another browser), everything is read again at
  // once instead of at the next retry or on 다시 시도.
  useEffect(
    () =>
      streamBus.onTrustAnswered((project) => {
        if (project !== session.project) return;
        requestHistory();
        void fetchSurfaces();
            void fetchCheckpoints();
      }),
    [session.project, requestHistory, fetchSurfaces, fetchCheckpoints],
  );

  // Run boundaries: a new run opens a new turn for its first live message; on
  // running -> idle the overlay stays until canonical history covers it.
  useEffect(() => {
    const prev = wasRunningRef.current;
    wasRunningRef.current = running;
    if (!prev && running) {
      runRef.current += 1;
      runStartSeqRef.current = nextTailSeq();
      if (settleRef.current) endSettle(false);
    } else if (prev && !running) {
      idleSeqRef.current = nextTailSeq();
      settleRef.current = { attempts: 0, timer: null, wanted: true };
      setSettling(true);
      requestHistory();
      void fetchSurfaces();
      void fetchCheckpoints();
      void fetchGitSummary();
    }
  }, [running, endSettle, requestHistory, fetchSurfaces, fetchCheckpoints, fetchGitSummary]);

  // Retry an offline or failed history read with backoff while the provider
  // reports healthy; stops as soon as a read succeeds.
  const providerOnline = Boolean(provider && provider.lifecycle === "running" && provider.health?.api);
  useEffect(() => {
    if (!providerOnline || (!offlineHistory && !historyError)) return;
    let delay = HISTORY_RETRY_MS;
    let timer = 0;
    const tick = () => {
      requestHistory();
      delay = Math.min(delay * 2, HISTORY_RETRY_MAX_MS);
      timer = window.setTimeout(tick, delay);
    };
    timer = window.setTimeout(tick, delay);
    return () => window.clearTimeout(timer);
  }, [providerOnline, offlineHistory, historyError, requestHistory]);

  // Subscribe to per-session SSE stream bus (zero app-wide re-renders, 50ms delta batching)
  useEffect(() => {
    textBufRef.current = new StreamText();
    reasoningBufRef.current = new StreamText();
    overlayRef.current = EMPTY_OVERLAY;
    setOverlay(EMPTY_OVERLAY);
    const pendingTexts = new Map<string, { id: string; text: string; truncated?: boolean; unverified?: boolean; startedAt?: number; firstTokenAt?: number; firstTextAt?: number }>();
    const pendingReasons = new Map<string, { id: string; text: string; startedAt?: number; firstTokenAt?: number; firstTextAt?: number }>();
    let flushTimer: number | null = null;
    const meta = () => ({ seq: nextTailSeq(), run: runRef.current });
    const apply = (fn: (o: LiveOverlay) => LiveOverlay) => {
      overlayRef.current = fn(overlayRef.current);
      setOverlay(overlayRef.current);
    };

    const flushStreams = () => {
      flushTimer = null;
      if (pendingTexts.size === 0 && pendingReasons.size === 0) return;
      const texts = [...pendingTexts.values()];
      const reasons = [...pendingReasons.values()];
      pendingTexts.clear();
      pendingReasons.clear();
      apply((o) => {
        let next = o;
        for (const text of texts) {
          next = overlayWithText(next, text.id, text.text, text.truncated, meta(), text.unverified, {
            startedAt: text.startedAt,
            firstTokenAt: text.firstTokenAt,
            firstTextAt: text.firstTextAt,
          });
        }
        for (const reason of reasons) {
          next = overlayWithReasoning(next, reason.id, reason.text, meta(), {
            startedAt: reason.startedAt,
            firstTokenAt: reason.firstTokenAt,
            firstTextAt: reason.firstTextAt,
          });
        }
        return next;
      });
    };

    let flushFrame: number | null = null;
    const scheduleFlush = () => {
      if (flushTimer !== null || flushFrame !== null) return;
      // In CPU Saver Mode, relax delta batching from 50 ms (~20 Hz) to 130 ms (~8 Hz).
      // While the user is actively typing, yield slightly longer and align to rAF
      // so keystroke paint frames are never preempted by incoming assistant deltas.
      const delay = reducedMotionRef.current ? 114 : isUserTyping() ? 95 : 34;
      flushTimer = window.setTimeout(() => {
        flushTimer = null;
        if (typeof window.requestAnimationFrame === "function" && document.visibilityState !== "hidden") {
          flushFrame = window.requestAnimationFrame(() => {
            flushFrame = null;
            flushStreams();
          });
        } else {
          flushStreams();
        }
      }, delay);
    };

    // A gap cannot be repaired from REST mid-run (text is empty until idle):
    // keep what is shown, refetch once per gapped message and at most once
    // per window.
    // Re-anchor: a subscription update makes the Gateway push the current
    // live text as a snapshot; the history read covers a run that ended.
    const gapRefetch = createThrottle(() => {
      requestStreamSnapshot();
      requestHistory();
    }, GAP_REFETCH_MS);
    const gapLatch = createGapLatch();

    const unsubSnap = streamBus.onTextSnapshot((ev) => {
      if (ev.key !== session.key) return;
      textBufRef.current.reset({
        id: ev.id,
        role: ev.role ?? "assistant",
        text: ev.text ?? "",
        truncated: ev.truncated,
        unverified: ev.unverified,
      });
      pendingTexts.delete(ev.id);
      gapLatch.clear();
      apply((o) => overlayWithText(o, ev.id, ev.text ?? "", ev.truncated, meta(), ev.unverified));
    });

    const unsubText = streamBus.onTextDelta((ev) => {
      if (ev.key !== session.key) return;
      const res = textBufRef.current.append({
        id: ev.id,
        offset: ev.offset,
        delta: ev.delta,
        truncated: ev.truncated,
        unverified: ev.unverified,
      });
      if (res === "gap") {
        if (gapLatch.gap(ev.id)) gapRefetch.call();
        return;
      }
      if (res) {
        gapLatch.clear();
        const prev = pendingTexts.get(res.id);
        pendingTexts.set(res.id, {
          id: res.id,
          text: res.text,
          truncated: res.truncated,
          unverified: res.unverified,
          startedAt: ev.startedAt ?? prev?.startedAt,
          firstTokenAt: ev.firstTokenAt ?? prev?.firstTokenAt,
          firstTextAt: ev.firstTextAt ?? prev?.firstTextAt,
        });
        scheduleFlush();
      }
    });

    const unsubReason = streamBus.onReasoningDelta((ev) => {
      if (ev.key !== session.key) return;
      const res = reasoningBufRef.current.append({
        id: ev.id,
        offset: ev.offset,
        delta: ev.delta,
        truncated: ev.truncated,
      });
      if (res && res !== "gap") {
        const prev = pendingReasons.get(res.id);
        pendingReasons.set(res.id, {
          id: res.id,
          text: res.text,
          startedAt: ev.startedAt ?? prev?.startedAt,
          firstTokenAt: ev.firstTokenAt ?? prev?.firstTokenAt,
          firstTextAt: ev.firstTextAt ?? prev?.firstTextAt,
        });
        scheduleFlush();
      }
    });

    const unsubTool = streamBus.onToolUpdate((ev) => {
      if (ev.key !== session.key) return;
      apply((o) => overlayWithTool(o, ev, meta()));
    });

    let detailTimer: number | null = null;
    const unsubDetail = streamBus.onDetail((ev) => {
      if (ev.key !== session.key) return;
      if (detailTimer !== null) return;
      detailTimer = window.setTimeout(() => {
        detailTimer = null;
        requestHistory();
      }, 350);
    });

    const unsubSurface = streamBus.onSurface((ev) => {
      if (ev.session !== session.key) return;
      void fetchSurfaces();
      });

    const unsubResync = streamBus.onResync(() => {
      requestHistory();
      void recheckReceipts(session.key);
      void fetchSurfaces();
        void fetchCheckpoints();
    });

    return () => {
      unsubSnap();
      unsubText();
      unsubReason();
      unsubTool();
      unsubDetail();
      unsubSurface();
      unsubResync();
      gapRefetch.cancel();
      if (flushTimer !== null) window.clearTimeout(flushTimer);
      if (flushFrame !== null && typeof window.cancelAnimationFrame === "function") window.cancelAnimationFrame(flushFrame);
      if (detailTimer !== null) window.clearTimeout(detailTimer);
    };
  }, [session.key, requestHistory, fetchSurfaces, fetchCheckpoints]);

  // Persist prompt reconciliation once the new history has rendered.
  useEffect(() => {
    const afterRun = afterRunRef.current;
    afterRunRef.current = undefined;
    reconcileSessionPending(session.key, messages, afterRun);
  }, [session.key, messages]);

  // Merge canonical history, the live overlay and prompts sent from here.
  // The builder keeps what depends on history alone, so a batch of streamed
  // text does not cost the length of the conversation.
  const [buildDisplay] = useState(() => createDisplayBuilder());
  const latestMessages = useMemo(
    () => buildDisplay(messages, overlay, pendingPrompts.pending, pendingPrompts.aliases),
    [buildDisplay, messages, overlay, pendingPrompts],
  );

  // A tool can arrive between pointerdown and pointerup on its approval
  // card. Keep the history above that button still for the press. The
  // request itself stays live: a version change or dismissal takes effect
  // immediately. Only a native click can submit the reply.
  const [press, setPress] = useState<{ key: string; pointer: number; messages: Message[] }>();
  const displayMessages = press && sessionAttention.some((item) => requestKey(item) === press.key)
    ? press.messages : latestMessages;
  useLayoutEffect(() => {
    if (!press) return;
    const events = new AbortController();
    const options = { capture: true, signal: events.signal };
    const release = () => setPress(undefined);
    const end = (event: PointerEvent) => {
      if (event.pointerId === press.pointer && (event.type !== "pointermove" || !event.buttons)) release();
    };
    window.addEventListener("pointerup", end, options);
    window.addEventListener("pointercancel", end, options);
    // A mouse can leave the window pressed and re-enter after release.
    window.addEventListener("pointermove", end, options);
    window.addEventListener("blur", release, { signal: events.signal });
    return () => events.abort();
  }, [press]);

  // Auto-follow bottom during streaming when user hasn't scrolled up
  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    return transcriptFollow.follow(el);
  }, [displayMessages.length, overlay, sessionAttention.length, transcriptFollow]);

  // Stay on the last line when the scroller or its content changes size
  // without a new message (change-set bar, composer growing, late layout).
  // A turn the reader expands keeps its place and releases the follow.
  const settleBottom = useRef<() => void>(undefined);
  useEffect(() => {
    const el = scrollRef.current;
    const content = transcriptRef.current;
    if (!el || !content) return;
    const bottom = followBottomOnResize(el, content, {
      row: "[data-transcript-row]",
      pinned: () => transcriptFollow.pinned,
      moved: transcriptFollow.moved,
      released: transcriptFollow.released,
      rejoined: transcriptFollow.rejoined,
    });
    settleBottom.current = bottom.settle;
    return () => {
      settleBottom.current = undefined;
      bottom.stop();
    };
  }, [session.key, transcriptFollow]);
  const onRowsHeight = useCallback(() => settleBottom.current?.(), []);

  function onScroll() {
    if (scrollRef.current) transcriptFollow.scrolled(scrollRef.current);
  }

  // Wheel, touch drag, scroll keys and the scrollbar: a scroll right after
  // one of these is the reader's, so even a small move up releases the follow.
  function onReaderInput(e: React.WheelEvent | React.TouchEvent | React.KeyboardEvent | React.PointerEvent) {
    const target = e.target as HTMLElement;
    scrollInput.current++;
    transcriptFollow.input(
      {
        type: e.type,
        key: "key" in e ? e.key : undefined,
        button: "button" in e ? e.button : undefined,
        onScroller: e.target === e.currentTarget,
        deltaY: "deltaY" in e ? e.deltaY : undefined,
        shiftKey: "shiftKey" in e ? e.shiftKey : undefined,
        editable: Boolean(target?.closest?.("input, textarea, select, [contenteditable='true']")),
      },
      scrollRef.current ?? undefined,
    );
  }

  function scrollToBottom() {
    if (scrollRef.current) transcriptFollow.toBottom(scrollRef.current);
  }

  async function loadOlder(targetSeq?: number) {
    if (!olderCursor || loadingOlder || pageFetch.current) return;
    const controller = new AbortController();
    pageFetch.current = controller;
    const active = () => !controller.signal.aborted &&
      (targetSeq === undefined || useUI.getState().messageTarget?.seq === targetSeq);
    setLoadingOlder(true);
    setOlderError("");
    const reqKey = session.key;
    const cursor = olderCursor;
    try {
      const res = await api<HistoryResponse>(
        `/api/sessions/${encodeURIComponent(reqKey)}/messages?timeline=1&cursor=${encodeURIComponent(cursor)}`, { sessionStore: scope, signal: controller.signal },
      );
      if (!active()) return;
      if (res.offline) {
        setOlderError("Provider가 오프라인입니다.");
        return;
      }
      // A head refresh that replaced the list meanwhile moved the cursor;
      // prepending this page would leave a hole.
      if (historyRef.current.olderCursor !== cursor) return;
      const page = mergeOlderPage(historyRef.current.messages, res);
      if (page.olderCursor === cursor) {
        setOlderError("이전 페이지의 위치가 바뀌지 않았습니다.");
        return;
      }
      const el = scrollRef.current;
      const first = groupedTurnsRef.current[0];
      if (el && (!page.olderCursor || first?.kind === "assistant")) {
        // Only a leading assistant answer can acquire a different key when
        // the preceding page supplies its first step. Read the position now,
        // not at the click, since the reader could move during the fetch.
        const atStart = first?.kind === "assistant" && rowVirtualizer.current?.getVirtualItemForOffset(el.scrollTop)?.index === 0;
        const next = atStart && rowVirtualizer.current?.getVirtualItems().find((row) => row.index === 1);
        prepend.current = {
          page,
          firstKey: atStart ? first.key : undefined,
          next: next ? { key: String(next.key), start: next.start } : undefined,
          top: el.scrollTop,
          height: el.scrollHeight,
          removedHeader: page.olderCursor ? 0 : olderHeader.current?.getBoundingClientRect().height ?? 0,
        };
      }
      historyRef.current = page;
      setHistory(page);
      setCachedSessionDetail(reqKey, page, scope);
    } catch (err) {
      if (active()) setOlderError(err instanceof ApiError ? err.message : "이전 메시지를 불러오지 못했습니다.");
    } finally {
      if (pageFetch.current === controller) pageFetch.current = undefined;
      if (!controller.signal.aborted) setLoadingOlder(false);
    }
  }

  // A request can appear before the message that asked it. Moving a card
  // into the timeline during an interaction would unmount its focused input
  // or confirmation. Keep only those cards here, for this request version.
  const [heldRequests, setHeldRequests] = useState<string[]>([]);
  function keepRequest(key: string) {
    setHeldRequests((held) => held.includes(key) ? held :
      [...sessionAttention.map(requestKey).filter((id) => held.includes(id)), key]);
  }
  const unattachedAttention = useMemo(() => {
    if (!sessionAttention.length) return EMPTY_ATTENTION;
    const known = new Set(displayMessages.map((m) => m.id));
    return sessionAttention.filter((a) => !a.message || !known.has(a.message) || heldRequests.includes(requestKey(a)));
  }, [sessionAttention, displayMessages, heldRequests]);

  // Pre-index surfaces and attention by message ID so MessageTurn React.memo gets stable references!
  const surfacesByMsg = useMemo(() => {
    const map = new Map<string, GeneratedSurfaceEntry[]>();
    for (const s of surfaces) {
      if (!s.message) continue;
      const list = map.get(s.message);
      if (list) list.push(s);
      else map.set(s.message, [s]);
    }
    return map;
  }, [surfaces]);

  // The panels this session wrote, as a chip on the message that wrote the
  // revision shown (the Project's and this Workspace's panels).
  const panelsQuery = useProjectPanels(session.project, session.workspace, hasScopedSurfaces(features));
  const panelsByMsg = useMemo(
    () => chipsByMessage(panelsQuery.data ?? EMPTY_PANELS, session.key, surfaces),
    [panelsQuery.data, session.key, surfaces],
  );

  const attentionByMsg = useMemo(() => {
    const map = new Map<string, AttentionItem[]>();
    for (const a of sessionAttention) {
      if (!a.message || heldRequests.includes(requestKey(a))) continue;
      const list = map.get(a.message);
      if (list) list.push(a);
      else map.set(a.message, [a]);
    }
    return map;
  }, [sessionAttention, heldRequests]);

  // One grouper for the pane's lifetime: a turn whose messages did not change
  // stays the object it was, so a streamed batch draws only the live turn.
  const [groupTurns] = useState(createTurnGrouper);
  const [turnLists] = useState(() => ({
    keys: createListKeeper<string>([]),
    surfaces: createListKeeper<GeneratedSurfaceEntry>(EMPTY_SURFACES),
    panels: createListKeeper<ScopedSurface>(EMPTY_PANELS),
    attention: createListKeeper<AttentionItem>(EMPTY_ATTENTION),
  }));
  const groupedTurns = useMemo<GroupedTurn[]>(() => groupTurns(displayMessages), [groupTurns, displayMessages]);
  const groupedTurnsRef = useRef(groupedTurns);
  groupedTurnsRef.current = groupedTurns;

  const orderedKeys = useMemo(
    () => turnLists.keys("selectable", selecting ? selectableKeys(groupedTurns) : []),
    [turnLists, selecting, groupedTurns],
  );
  const selectableSet = useMemo(() => new Set(orderedKeys), [orderedKeys]);
  const orderedKeysRef = useRef(orderedKeys);
  orderedKeysRef.current = orderedKeys;
  useEffect(() => {
    setSelecting(false);
    setSelection(EMPTY_SELECTION);
  }, [session.key]);
  useEffect(() => {
    // A turn's key can move to an earlier message when an older page loads;
    // follow it before dropping keys that are really gone.
    setSelection((current) => pruneSelection(rekeySelection(current, groupedTurnsRef.current), orderedKeys));
  }, [orderedKeys]);

  const copyContextRef = useRef<TurnContext>({});
  copyContextRef.current = {
    workspaceDir: workspace?.directory,
    surfaces: surfaces.map((s) => ({ message: s.message, title: s.title, kind: s.kind })),
  };
  const selectingRef = useRef(selecting);
  selectingRef.current = selecting;
  const selectionBarRef = useRef<HTMLDivElement>(null);
  const selectButtonRef = useRef<HTMLSpanElement>(null);
  /** Turn whose menu started selection mode; focus returns to its menu button. */
  const selectOriginRef = useRef("");
  const focusSoon = (find: () => HTMLElement | null | undefined) => {
    // Let Radix restore the menu trigger first. The reader may have started
    // editing in the meantime, and blurring the title cancels that edit.
    window.requestAnimationFrame(() => window.setTimeout(() => {
      if (document.activeElement?.closest("input, textarea, select, [contenteditable='true']")) return;
      find()?.focus({ preventScroll: true });
    }, 0));
  };
  const handleToggleTurn = useCallback((key: string, range: boolean) => {
    setSelection((current) => toggleTurn(current, orderedKeysRef.current, key, range));
  }, []);
  const handleStartSelect = useCallback((key?: string) => {
    if (selectingRef.current) {
      // Already selecting: add the turn, keep what was picked.
      if (key) setSelection((current) => (current.keys.has(key) ? current : toggleTurn(current, selectableKeys(groupedTurnsRef.current), key)));
      return;
    }
    selectOriginRef.current = key ?? "";
    setSelecting(true);
    setSelection(key ? toggleTurn(EMPTY_SELECTION, selectableKeys(groupedTurnsRef.current), key) : EMPTY_SELECTION);
    announce(`${SELECT_MODE}: 복사할 메시지를 고르세요. Shift를 누르고 고르면 범위가 선택됩니다. Esc로 끝냅니다.`);
    const scroller = scrollRef.current;
    focusSoon(() => {
      const row = key ? scroller?.querySelector<HTMLElement>(`[data-selectable-turn="${CSS.escape(key)}"] [data-selection-checkbox]`) : null;
      return row ?? firstVisible(scroller, "[data-selection-checkbox]:not(:disabled)") ?? selectionBarRef.current;
    });
  }, []);
  const handleCopyFromHere = useCallback((key: string) => {
    void copyRange(turnsFrom(groupedTurnsRef.current, key), "markdown", copyContextRef.current);
  }, []);
  const handleCopyWithQuestion = useCallback((key: string) => {
    const turns = turnWithQuestion(groupedTurnsRef.current, key);
    const note = turns.some((t) => t.kind === "user") ? undefined : "이 응답 바로 앞에 불러온 질문이 없어 응답만 복사했습니다.";
    void copyRange(turns, "markdown", { ...copyContextRef.current, note });
  }, []);
  const endSelection = useCallback(() => {
    const active = document.activeElement as HTMLElement | null;
    // Focus inside the bar or on a checkbox is about to disappear with them.
    const restore =
      !active ||
      active === document.body ||
      Boolean(selectionBarRef.current?.contains(active)) ||
      Boolean(active.closest("[data-selection-checkbox]"));
    setSelecting(false);
    setSelection(EMPTY_SELECTION);
    announce(`${SELECT_MODE}를 끝냈습니다.`);
    if (!restore) return;
    const origin = selectOriginRef.current;
    const scroller = scrollRef.current;
    focusSoon(() =>
      (origin ? scroller?.querySelector<HTMLElement>(`[data-turn-key="${CSS.escape(origin)}"] [data-turn-menu]`) : null) ??
      selectButtonRef.current?.querySelector<HTMLElement>("button"),
    );
  }, []);
  const copySelection = (format: CopyFormat) => {
    void copyRange(selectedTurns(groupedTurns, selection), format, copyContextRef.current).then((ok) => {
      if (ok) endSelection();
    });
  };
  const exportSelection = () => {
    exportTurns(session, selectedTurns(groupedTurns, selection), copyContextRef.current);
    endSelection();
  };
  useEffect(() => {
    if (!selecting || !focused) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if ((document.activeElement as HTMLElement | null)?.closest("[role='dialog'], [role='menu']")) return;
      endSelection();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [selecting, focused, endSelection]);
  const exportReady = exportCapability(Boolean(provider?.health.api));
  const exportBusy = useConversationBusy((s) => Boolean(s.busy[storedSession(session.key, scope)]));

  // Map checkpoints to user turns by label/timestamp proximity so users can restore before any turn
  const checkpointByUserTurn = useMemo(() => {
    if (!Array.isArray(checkpoints)) throw new Error("체크포인트 목록의 응답 형식을 확인하세요.");
    if (checkpoints.length === 0) return new Map<string, SessionCheckpoint>();
    const userTurns = groupedTurns.filter((t): t is Extract<GroupedTurn, { kind: "user" }> => t.kind === "user");
    return matchCheckpoints(
      userTurns.map((t) => ({ id: t.id, messageId: t.message.id, text: t.message.text })),
      checkpoints,
    );
  }, [groupedTurns, checkpoints]);

  const liveTargetId = useMemo(() => {
    if (overlay.current) return overlay.current;
    if (overlay.reasoning) return overlay.reasoning.id;
    const tools = Object.values(overlay.tools);
    if (tools.length === 0) return "";
    return tools.find((t) => t.messageID)?.messageID ?? "live-streaming";
  }, [overlay]);
  // Stable per key list: a new function on every render would invalidate the
  // virtualizer's measurement memo on every streamed delta.
  const turnKeys = useMemo(() => turnLists.keys("all", groupedTurns.map((t) => t.key)), [groupedTurns, turnLists]);
  const rowVirtualizer = useRef<TurnWindow | null>(null);
  useLayoutEffect(() => {
    const saved = prepend.current;
    if (!saved) return;
    if (saved.page !== history && saved.page === historyRef.current) return;
    prepend.current = null;
    if (saved.page !== history) return;
    const el = scrollRef.current;
    if (!el) return;
    if (saved.firstKey && !turnKeys.includes(saved.firstKey)) {
      // A re-keyed answer has no match. Anchor on its next neighbour,
      // whose virtual offset accounts for sizes measured during commit.
      const index = saved.next ? turnKeys.indexOf(saved.next.key) : -1;
      const input = scrollInput.current;
      const adjust = () => {
        if (input !== scrollInput.current || historyRef.current !== history) return;
        const offset = index >= 0 ? rowVirtualizer.current?.getOffsetForIndex(index, "start")?.[0] : undefined;
        el.scrollTop = saved.top + (offset !== undefined && saved.next
          ? offset - saved.next.start - saved.removedHeader
          : el.scrollHeight - saved.height);
        transcriptFollow.moved(el.scrollTop, el.clientHeight);
      };
      adjust();
      // The first pass brings the neighbour into the mounted range. Once
      // measured, compensate for the change from its estimated position.
      let frame = requestAnimationFrame(() => { frame = requestAnimationFrame(adjust); });
      return () => cancelAnimationFrame(frame);
    } else if (saved.removedHeader) {
      // The load button is outside the virtualized rows.
      el.scrollTop -= saved.removedHeader;
    }
    transcriptFollow.moved(el.scrollTop, el.clientHeight);
  }, [history, rowVirtualizer, transcriptFollow, turnKeys]);
  const handleSurfaceUpdated = useCallback(() => {
    void fetchSurfaces();
  }, [fetchSurfaces]);
  const triggerInlineAction = useUI((s) => s.triggerInlineAction);
  const handleInlineAction = useCallback(
    (event: InlineCardActionEvent) => {
      triggerInlineAction(session.key, event.mode, event.text);
    },
    [session.key, triggerInlineAction],
  );

  // "백그라운드로 전환" on running shell tools: one object while nothing
  // changes, so the memoized turns keep their cards.
  const canBackground = backgroundOffered(provider, session);
  const backgroundPending = useSessionControls((s) => Boolean(s.background[session.key]));
  const background = useMemo<ShellBackground | undefined>(
    () => (canBackground ? { pending: backgroundPending, run: () => void requestBackground(session.key) } : undefined),
    [canBackground, backgroundPending, session.key],
  );

  const handleRequestRestore = useCallback((checkpointId: string, label: string) => {
    setRestoreTarget({ id: checkpointId, label });
  }, []);
  // What this pane shows now, for a restore's undo that runs later; null once
  // the pane is gone.
  const restoreScopeRef = useRef<{ workspace: string; fetchGitSummary: () => Promise<void> | void } | null>(null);
  useEffect(() => {
    restoreScopeRef.current = { workspace: session.workspace, fetchGitSummary };
    return () => {
      restoreScopeRef.current = null;
    };
  }, [session.workspace, fetchGitSummary]);
  // The state saved before a restore is the one to return to only until the
  // session works again: a new run withdraws the offer.
  useEffect(() => {
    if (!running) return;
    const key = restoreToastKey(session.key);
    const toasts = useToasts.getState();
    for (const t of toasts.items) if (t.key === key) toasts.dismiss(t.id);
  }, [running, session.key]);

  // The enlarged image lives here, not in its row: rows are positioned with
  // `transform` (a fixed overlay inside one is clipped to it) and unmount as
  // the list scrolls.
  const [lightbox, setLightbox] = useState<{ src: string; name: string } | null>(null);
  // The thumbnail that opened it, to hand the focus back: the dialog has no
  // trigger element of its own.
  const lightboxOpenerRef = useRef<HTMLElement | null>(null);
  const handleOpenImage = useCallback((image: { src: string; name: string }) => {
    lightboxOpenerRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setLightbox(image);
  }, []);
  const closeLightbox = useCallback(() => setLightbox(null), []);
  const restoreLightboxFocus = useCallback(() => {
    const opener = lightboxOpenerRef.current;
    lightboxOpenerRef.current = null;
    // The row may have scrolled out of the virtual list meanwhile.
    if (opener?.isConnected) opener.focus({ preventScroll: true });
  }, []);

  // The offer to undo outlives this render: it keeps the session it was made
  // for, and reloads the Git summary only while this pane still shows that
  // workspace (the Daemon's workspace-changed event covers the rest).
  function restoreDeps(): RestoreDeps {
    const sessionKey = session.key;
    const workspace = session.workspace;
    return {
      restore: (id) =>
        api(`/api/sessions/${encodeURIComponent(sessionKey)}/checkpoints/${encodeURIComponent(id)}/restore`, {
          method: "POST",
          sessionStore: scope,
          body: {},
        }),
      notify: (item, sticky) => {
        useToasts.getState().push(item, sticky);
      },
      changed: () => {
        const shown = restoreScopeRef.current;
        if (shown && shown.workspace === workspace) void shown.fetchGitSummary();
      },
    };
  }

  async function confirmRestoreCheckpoint() {
    if (!restoreTarget) return;
    await restoreWithUndo(restoreDeps(), restoreTarget.id, restoreToastKey(session.key));
  }

  // A restore that left the files of two states stays on screen until it is
  // undone or a restore succeeds: the toast that reported it can be closed,
  // and it is gone after a reload.
  const restoreFailure = useRestoreFailure(session.key);
  const [undoingRestore, setUndoingRestore] = useState(false);
  async function undoMixedRestore() {
    if (undoingRestore) return;
    setUndoingRestore(true);
    try {
      await undoFailedRestore(restoreDeps(), restoreToastKey(session.key));
    } finally {
      setUndoingRestore(false);
      void fetchCheckpoints();
    }
  }

  // Inline session rename (started from the context bar, a tab or a menu)
  useEffect(() => {
    setTitleDraft(session.title);
  }, [session.key, session.title, editingTitle]);

  async function saveSessionTitle(e: React.FormEvent) {
    e.preventDefault();
    if (await renameSession(session, titleDraft)) stopRename();
  }

  // In-chat search matches & Cmd/Ctrl+F shortcut
  const searchMatchIndices = useMemo(
    () => conversationMatches(groupedTurns, searchQuery, searchTools),
    [groupedTurns, searchQuery, searchTools],
  );
  const partialSearch = !!olderCursor || awaitingHead || offlineHistory || !!historyError ||
    searchOpen && displayMessages.some((m) => m.truncated || m.unverified);

  const activeMatchTurnId =
    searchMatchIndices.length > 0
      ? groupedTurns[searchMatchIndices[searchCursor % searchMatchIndices.length]]?.id ?? ""
      : "";

  const messageTarget = useUI((s) => s.messageTarget?.sessionKey === session.key ? s.messageTarget : null);
  const targetIndex = messageTarget ? groupedTurns.findIndex((turn) =>
    turn.id === messageTarget.messageId || (turn.kind === "assistant" && turn.messageIds.includes(messageTarget.messageId))) : -1;
  const [jumpedTurnId, setJumpedTurnId] = useState("");
  useEffect(() => {
    if (!jumpedTurnId) return;
    const timer = window.setTimeout(() => setJumpedTurnId(""), 3000);
    return () => window.clearTimeout(timer);
  }, [jumpedTurnId]);

  const jumpToSearchMatch = useCallback(
    (nextCursor: number) => {
      if (searchMatchIndices.length === 0) return;
      const wrapped = ((nextCursor % searchMatchIndices.length) + searchMatchIndices.length) % searchMatchIndices.length;
      setSearchCursor(wrapped);
      const turnIdx = searchMatchIndices[wrapped];
      if (!groupedTurns[turnIdx]) return;
      rowVirtualizer.current?.scrollToIndex(turnIdx, { align: "center" });
    },
    [searchMatchIndices, groupedTurns, rowVirtualizer],
  );

  useEffect(() => {
    if (!focused) return;
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "f") {
        const active = document.activeElement as HTMLElement | null;
        if (active?.closest(".cm-editor, .xterm, [role='dialog']")) return;
        e.preventDefault();
        setSearchOpen(true);
        window.setTimeout(() => searchInputRef.current?.focus(), 0);
      } else if (e.key === "Escape" && searchOpen && !e.defaultPrevented) {
        // An Esc a dialog (the image preview, a confirm) took closes only that.
        setSearchOpen(false);
        setSearchQuery("");
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [focused, searchOpen]);

  // Retry handler: stable callback keyed by messageId so MessageTurn React.memo never breaks!
  const displayMessagesRef = useRef(displayMessages);
  displayMessagesRef.current = displayMessages;
  const handleRetryMessage = useCallback(
    (msgId: string, directText: string) => {
      let prompt = directText.trim();
      if (!prompt) {
        const list = displayMessagesRef.current;
        const idx = list.findIndex((m) => m.id === msgId);
        for (let i = idx - 1; i >= 0; i--) {
          if (list[i]?.role === "user" && list[i].text.trim()) {
            prompt = list[i].text.trim();
            break;
          }
        }
      }
      if (!prompt) return;
      // What the user typed since stays; the prompt is added after it.
      const ui = useUI.getState();
      ui.setDraft(session.key, mergeDraft(ui.drafts[session.key] ?? "", prompt));
      toast("프롬프트를 입력창에 불러왔습니다", "info");
    },
    [session.key],
  );

  const promptTargetRef = useRef({ session, provider });
  promptTargetRef.current = { session, provider };
  const handlePendingRetry = useCallback((key: string) => {
    const { session: target, provider: p } = promptTargetRef.current;
    const entry = getPendingPrompts(target.key).pending.find((e) => e.key === key);
    if (!p || !entry) return;
    transcriptFollow.pinned = true;
    retryPrompt(key, { session: target, epoch: p.epoch, generation: useAppStore.getState().generation }, runningRef.current).catch((err) => {
      toast("전송 실패", "error", err instanceof ApiError ? err.message : undefined);
    });
  }, [transcriptFollow]);
  const handlePendingDiscard = useCallback((key: string) => {
    discardPending(promptTargetRef.current.session.key, key);
  }, []);
  // A prompt missing from history after its run: put the text back in the
  // composer and drop the bubble.
  const handlePendingResend = useCallback((key: string) => {
    const sessionKey = promptTargetRef.current.session.key;
    const entry = getPendingPrompts(sessionKey).pending.find((e) => e.key === key);
    if (!entry) return;
    const ui = useUI.getState();
    ui.setDraft(sessionKey, mergeDraft(ui.drafts[sessionKey] ?? "", entry.text));
    discardPending(sessionKey, key);
  }, []);
  const sendStatus = useMemo(() => {
    const latest = [...pendingPrompts.pending].sort((a, b) => b.seq - a.seq)[0];
    return latest
      ? pendingStatusLabel(latest.state, latest.steer, Boolean(latest.stale), latest.error, { unresolved: latest.unresolved, command: latest.command })
      : "";
  }, [pendingPrompts]);
  const transcriptUserIds = useCallback(
    () => historyRef.current.messages.filter((m) => m.role === "user").map((m) => m.id),
    [],
  );

  const handleComposerSending = useCallback(() => {
    transcriptFollow.pinned = true;
  }, [transcriptFollow]);
  const handleComposerSent = useCallback(() => {
    void fetchCheckpoints();
  }, [fetchCheckpoints]);

  // Keep Composer's session prop stable across session.updated/title ticks while streaming.
  const composerSession = useMemo(
    () => session,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [
      session.key,
      session.project,
      session.workspace,
      session.agent,
      session.model,
      session.variant,
      session.status,
      session.readOnlyReview,
      session.storageScope,
    ],
  );

  // Loading history and virtual scrolling do not change the input.
  // Its own subscriptions still handle edits, queues and attachments.
  const composer = useMemo(() => (
    <Composer
      audio={audio}
      session={composerSession}
      provider={provider}
      transcriptUserIds={transcriptUserIds}
      onSending={handleComposerSending}
      onSent={handleComposerSent}
    />
  ), [audio, composerSession, provider, transcriptUserIds, handleComposerSending, handleComposerSent]);

  const openTodos = checklist.items.filter((i) => !i.done).length;

  // Keep the controls mounted without redrawing them for every virtual scroll event.
  const exportHeader = !exportReady.available ? exportReady.reason : exportBusy ? CONVERSATION_TERMS.busy : undefined;
  const conversationActions = useMemo(() => (
    <div className="flex items-center gap-0.5 shrink-0">
      <BoundaryGrantsChip session={session} />
      {!editingTitle && (
        <Button size="xs" variant="ghost" onClick={() => startRename(session.key)} title="세션 이름 변경" aria-label="세션 이름 변경">
          <Pencil size={12} />
        </Button>
      )}
      <Button
        size="xs"
        variant={searchOpen ? "secondary" : "ghost"}
        onClick={() => {
          setSearchOpen((o) => {
            const next = !o;
            if (next) window.setTimeout(() => searchInputRef.current?.focus(), 0);
            else setSearchQuery("");
            return next;
          });
        }}
        title={`대화 내 검색 (${shortcutLabel("F")})`}
        aria-label="대화 내 검색"
      >
        <Search size={13} />
      </Button>
      <Button
        size="xs"
        variant={progressOpen ? "secondary" : "ghost"}
        aria-expanded={progressOpen}
        onClick={() => setProgressOpen((o) => !o)}
        title="작업 계획"
      >
        <CheckSquare size={13} />
        <span className="hidden @lg/pane:inline @lg/pane:sr-only @2xl/pane:not-sr-only">계획</span>
        {openTodos > 0 && <span className="font-mono text-accent">{openTodos}</span>}
      </Button>
      <Button
        size="xs"
        variant="ghost"
        onClick={() => setCollaborateSessionKey(session.key)}
        title="다른 Provider와 협업 (리뷰·비교·이어가기)"
      >
        <GitCompareArrows size={13} />
        <span className="hidden @lg/pane:inline @lg/pane:sr-only @2xl/pane:not-sr-only">협업</span>
      </Button>
      {(provider?.protocol === "omp-acp" || provider?.protocol === "pi-rpc") && (
        <Button
          size="xs"
          variant={treeOpen ? "secondary" : "ghost"}
          onClick={() => setTreeOpen(true)}
          title="JSONL 세션 분기 트리 보기"
        >
          <GitBranch size={13} />
          <span className="hidden @lg/pane:inline @lg/pane:sr-only @2xl/pane:not-sr-only">트리</span>
        </Button>
      )}
      <span ref={selectButtonRef} className="contents">
        <Button
          size="xs"
          variant={selecting ? "secondary" : "ghost"}
          aria-pressed={selecting}
          onClick={() => (selecting ? endSelection() : handleStartSelect())}
          title={selecting ? `${SELECT_MODE} 끝내기` : "복사할 메시지를 골라서 복사"}
          data-select-mode
        >
          <ListChecks size={13} />
          <span className="sr-only @2xl/pane:not-sr-only">선택</span>
        </Button>
      </span>
      <ActionMenu
        align="end"
        header={exportHeader}
        // The reason is said once, in the header.
        items={() => buildConversationEntries(conversationExportState(session.key), conversationExportActions(session.key, scope), { reasonOnEach: false })}
        trigger={
          <Button
            size="xs"
            variant="ghost"
            title="대화 복사·내보내기"
            aria-label="대화 복사·내보내기"
            data-conversation-actions
          >
            <ClipboardCopy size={13} />
            <span className="hidden @2xl/pane:inline">대화 복사</span>
          </Button>
        }
      />
      <Button
        size="xs"
        variant="ghost"
        className="md:hidden"
        onClick={() => setMobileToolsOpen(true)}
        title="도구 열기"
      >
        <PanelRight size={14} />
        <span className="sr-only @md/pane:not-sr-only">도구</span>
      </Button>
    </div>
  ), [
    session, scope, editingTitle, startRename, searchOpen, progressOpen, openTodos,
    setCollaborateSessionKey, provider?.protocol, treeOpen, selecting, endSelection,
    handleStartSelect, exportHeader, setMobileToolsOpen,
  ]);

  return (
    <div data-session-key={session.key} className="flex flex-col h-full min-w-0 bg-bg relative">
      {/* Slim context bar: the title lives in the tab; this bar holds the
          session's status, where it runs and the session-scoped actions. */}
      <div className="h-9 px-3 border-b border-border bg-panel/40 flex items-center justify-between gap-2 shrink-0">
        <div className="flex items-center gap-2 min-w-0 flex-1">
          {editingTitle ? (
            <form onSubmit={saveSessionTitle} className="flex items-center gap-1 min-w-0 flex-1">
              <input
                value={titleDraft}
                onChange={(e) => setTitleDraft(e.target.value)}
                onKeyDown={(e) => titleKeyDown(e, stopRename)}
                onBlur={(e) => {
                  if (!e.currentTarget.parentElement?.contains(e.relatedTarget as Node)) stopRename();
                }}
                autoFocus
                onFocus={(e) => e.currentTarget.select()}
                aria-label="세션 이름"
                className="h-6.5 px-2 rounded-md bg-bg border border-accent text-[12.5px] font-medium text-text outline-none w-full max-w-[320px] min-w-0"
              />
              <button
                type="submit"
                onMouseDown={(e) => e.preventDefault()}
                aria-label="제목 저장"
                className="h-6.5 w-6.5 inline-flex items-center justify-center rounded-md bg-accent/15 text-accent cursor-pointer shrink-0"
              >
                <Check size={12} />
              </button>
            </form>
          ) : (
            <>
              <span
                className="inline-flex shrink-0"
                title={[
                  parent ? `서브에이전트 · ${session.title || "제목 없는 세션"}` : "",
                  session.readOnlyReview ? "읽기 전용 리뷰" : "",
                  project?.name,
                  workspaceText,
                  provider?.name,
                  workspace?.directory,
                ]
                  .filter(Boolean)
                  .join(" · ")}
              >
                <StateBadge sessionKey={session.key} status={session.status} />
              </span>
              {leading ?? (
                <div className="text-[12px] text-faint truncate min-w-0" title={workspace?.directory}>
                  {session.readOnlyReview && <><span className="text-dim">읽기 전용 리뷰</span> · </>}
                  {project?.name}
                  {workspaceText ? ` · ${workspaceText}` : ""}
                  {provider ? ` · ${provider.name}` : ""}
                </div>
              )}
            </>
          )}
        </div>

        {conversationActions}
      </div>

      {messageTarget && (
        <HistoryTarget
          key={messageTarget.seq}
          target={messageTarget}
          focused={focused}
          index={targetIndex}
          waiting={loading || loadingOlder || awaitingHead}
          cursor={olderCursor}
          headError={offlineHistory ? "Provider가 오프라인입니다." : historyError}
          pageError={olderError}
          retryHead={() => { setAwaitingHead(true); requestHistory(); }}
          load={() => void loadOlder(messageTarget.seq)}
          found={(index) => {
            transcriptFollow.pinned = false;
            scrollInput.current++;
            rowVirtualizer.current?.scrollToIndex(index, { align: "center" });
            setJumpedTurnId(groupedTurns[index].id);
          }}
        />
      )}

      {/* In-Chat Search Bar (Cmd/Ctrl+F) */}
      {searchOpen && (
        <div className="shrink-0 border-b border-border bg-panel px-3 py-1.5">
          <div className="flex items-center gap-1.5">
            <Search size={13} className="text-faint shrink-0" />
            <input
              ref={searchInputRef}
              value={searchQuery}
              onChange={(e) => { setSearchQuery(e.target.value); setSearchCursor(0); }}
              onKeyDown={(e) => {
                // The Enter that commits an IME syllable is not a jump with a half-typed query.
                if (isImeEnter(e)) return;
                if (e.key === "Enter") {
                  e.preventDefault();
                  jumpToSearchMatch(e.shiftKey ? searchCursor - 1 : searchCursor + 1);
                } else if (e.key === "Escape") {
                  // One Esc closes the search only, not selection mode as well.
                  e.preventDefault();
                  e.stopPropagation();
                  setSearchOpen(false);
                  setSearchQuery("");
                }
              }}
              placeholder="대화 내용 검색…"
              className="min-w-0 flex-1 h-7 px-2 rounded bg-bg border border-border text-[12px] text-text placeholder:text-faint focus:border-accent outline-none"
            />
            {searchQuery.trim() && (
              <span className="text-[12px] font-mono text-dim shrink-0">
                {searchMatchIndices.length === 0
                  ? (partialSearch ? "읽은 범위 0건" : "0건")
                  : `${(searchCursor % searchMatchIndices.length) + 1}/${searchMatchIndices.length}`}
              </span>
            )}
            <button
              type="button"
              disabled={searchMatchIndices.length === 0}
              onClick={() => jumpToSearchMatch(searchCursor - 1)}
              aria-label="이전 일치 항목"
              className="h-7 w-7 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel2 disabled:opacity-30 cursor-pointer"
            >
              <ChevronUp size={13} />
            </button>
            <button
              type="button"
              disabled={searchMatchIndices.length === 0}
              onClick={() => jumpToSearchMatch(searchCursor + 1)}
              aria-label="다음 일치 항목"
              className="h-7 w-7 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel2 disabled:opacity-30 cursor-pointer"
            >
              <ChevronDown size={13} />
            </button>
            <button
              type="button"
              onClick={() => { setSearchOpen(false); setSearchQuery(""); }}
              aria-label="검색 닫기"
              className="h-7 w-7 inline-flex items-center justify-center rounded text-dim hover:text-text hover:bg-panel2 cursor-pointer"
            >
              <X size={13} />
            </button>
          </div>
          <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-dim">
            <span role="status">{partialSearch ? "불러온 본문에서 검색" : "대화 본문에서 검색"}{olderCursor ? " · 이전 기록 남음" : partialSearch ? " · 일부 내용 미확인" : " · 처음까지 확인"}</span>
            <label className="inline-flex items-center gap-1">
              <input type="checkbox" checked={searchTools} onChange={(e) => { setSearchTools(e.target.checked); setSearchCursor(0); }} />
              도구 입력·출력 포함
            </label>
            {olderCursor && (
              <Button size="xs" disabled={loadingOlder} onClick={() => void loadOlder()}>
                {loadingOlder ? "이전 기록 조회 중…" : olderError ? "이전 기록 다시 검색" : "이전 페이지도 검색"}
              </Button>
            )}
            {olderError && <span role="alert" className="text-warning">이전 기록을 확인하지 못했습니다. {olderError}</span>}
          </div>
        </div>
      )}

      {/* Transcript Scroll Region */}
      <div className="relative flex-1 min-h-0 flex flex-col">
      <div
        ref={scrollRef}
        data-conversation-history
        data-live={running ? "running" : settling ? "settling" : "idle"}
        onScroll={onScroll}
        onWheel={onReaderInput}
        onTouchMove={onReaderInput}
        onKeyDown={onReaderInput}
        onPointerDown={onReaderInput}
        className="flex-1 overflow-y-auto px-4 py-3"
      >
        <div ref={transcriptRef} className="max-w-3xl mx-auto">
          <div className="sr-only" role="status" aria-live="polite">{sendStatus}</div>
          {historyError && displayMessages.length > 0 && (
            <div data-history-refresh-error className="mb-3 flex items-center justify-center gap-1.5 text-[12px] text-danger">
              <AlertTriangle size={12} className="shrink-0" />
              <span>새로 고침 실패</span>
              <button
                type="button"
                onClick={requestHistory}
                className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-text hover:bg-panel2 cursor-pointer"
              >
                <RotateCcw size={11} /> 다시 시도
              </button>
            </div>
          )}
          {restoreFailure && (
            <div
              role="alert"
              data-restore-failure
              className="mb-3 flex items-start gap-2 rounded-md border border-danger/40 bg-danger/10 px-3 py-2 text-[12px] text-text"
            >
              <AlertTriangle size={14} className="mt-0.5 shrink-0 text-danger" />
              <div className="min-w-0 flex-1">
                <div className="font-semibold">체크포인트 복원이 끝나지 않아 파일이 두 시점의 상태로 섞여 있을 수 있습니다</div>
                <div className="mt-0.5 break-words text-dim">{restoreFailure.message}</div>
              </div>
              {restoreFailure.undo && (
                <Button size="xs" variant="secondary" disabled={undoingRestore || running} onClick={() => void undoMixedRestore()}>
                  <RotateCcw size={12} /> {undoingRestore ? "되돌리는 중…" : RESTORE_TEXT.undo}
                </Button>
              )}
            </div>
          )}
          {offlineHistory && displayMessages.length > 0 && (
            <div
              role="status"
              data-history-offline
              className="mb-3 flex items-center justify-center gap-1.5 text-[12px] text-warning"
            >
              <CloudOff size={12} className="shrink-0" />
              <span>Provider 오프라인 — 마지막으로 불러온 대화</span>
            </div>
          )}

          {olderCursor && (
            <div ref={olderHeader} className="flex flex-col items-center gap-1 pb-3">
              {olderError && (
                <span role="alert" className="text-[12px] text-danger">
                  이전 메시지를 불러오지 못했습니다 · {olderError}
                </span>
              )}
              <Button size="xs" variant="secondary" disabled={loadingOlder} onClick={() => void loadOlder()}>
                {loadingOlder ? "불러오는 중…" : olderError ? "다시 시도" : "이전 메시지 불러오기"}
              </Button>
            </div>
          )}

          {displayMessages.length === 0 && loading ? (
            <div className="py-12 text-center text-[12.5px] text-faint">대화를 불러오는 중…</div>
          ) : displayMessages.length === 0 && (historyError || offlineHistory) ? (
            <div
              role="alert"
              data-history-error
              className="py-14 flex flex-col items-center text-center gap-2.5 text-dim"
            >
              <div className="h-10 w-10 rounded-xl bg-panel border border-border flex items-center justify-center text-warning">
                {offlineHistory ? <CloudOff size={18} /> : <AlertTriangle size={18} />}
              </div>
              <div className="text-[13.5px] font-semibold text-text">
                {offlineHistory ? "Provider 오프라인 — 대화를 불러올 수 없습니다" : "대화를 불러오지 못했습니다"}
              </div>
              {!offlineHistory && <p className="text-[12px] text-dim max-w-sm">{historyError}</p>}
              <Button size="xs" variant="secondary" onClick={requestHistory}>
                <RotateCcw size={12} /> 다시 시도
              </Button>
            </div>
          ) : displayMessages.length === 0 ? (
            <div className="py-16 flex flex-col items-center text-center gap-3 text-dim">
              <div className="h-11 w-11 rounded-xl bg-panel border border-border flex items-center justify-center text-accent">
                <MessageSquare size={20} />
              </div>
              <div className="space-y-1">
                <div className="text-[15px] font-semibold text-text">대화를 시작하세요</div>
                <p className="text-[12.5px] text-dim max-w-sm">
                  {provider?.name ?? session.provider} · <span className="font-mono">{session.model || provider?.defaultModel}</span>
                </p>
              </div>
              <div className="flex flex-wrap justify-center gap-1.5 mt-2">
                {[
                  "이 프로젝트 구조를 요약해줘",
                  "최근 Git 변경 사항을 리뷰해줘",
                  "테스트를 실행하고 실패 원인을 분석해줘",
                ].map((prompt) => (
                  <button
                    key={prompt}
                    type="button"
                    onClick={() => {
                      const ui = useUI.getState();
                      ui.setDraft(session.key, mergeDraft(ui.drafts[session.key] ?? "", prompt));
                    }}
                    className="px-2.5 py-1.5 rounded-lg bg-panel border border-border hover:border-border2 text-[12px] text-dim hover:text-text cursor-pointer transition-colors"
                  >
                    {prompt}
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <TranscriptRows ref={rowVirtualizer} scrollRef={scrollRef} turnKeys={turnKeys} reducedMotion={reducedMotion} onHeight={onRowsHeight}>
              {(index) => {
                const turn = groupedTurns[index];
                if (!turn) return null;
                // The same list object while its items are the same, so a
                // turn with a Surface or a request is not drawn again for
                // text streamed into another turn.
                const turnSurfaces =
                  turn.kind === "assistant"
                    ? turnLists.surfaces(turn.key, turn.messageIds.flatMap((id) => surfacesByMsg.get(id) ?? EMPTY_SURFACES))
                    : EMPTY_SURFACES;
                const turnAttention =
                  turn.kind === "assistant"
                    ? turnLists.attention(turn.key, turn.messageIds.flatMap((id) => attentionByMsg.get(id) ?? EMPTY_ATTENTION))
                    : EMPTY_ATTENTION;
                const turnPanels =
                  turn.kind === "assistant"
                    ? turnLists.panels(turn.key, turn.messageIds.flatMap((id) => panelsByMsg.get(id) ?? EMPTY_PANELS))
                    : EMPTY_PANELS;
                const isTurnStreaming =
                  running &&
                  turn.kind === "assistant" &&
                  Boolean(liveTargetId && turn.messageIds.includes(liveTargetId));
                const content = (
                  <MessageTurn
                    turn={turn}
                    assistantLabel={provider?.name ?? session.provider}
                    workspaceId={session.workspace}
                    workspaceDir={workspace?.directory}
                    surfaces={turnSurfaces}
                    panels={turnPanels}
                    attentionItems={turnAttention}
                    streaming={isTurnStreaming}
                    cutShort={runCut && turn.kind === "assistant" && index === groupedTurns.length - 1}
                    highlighted={Boolean((activeMatchTurnId && turn.id === activeMatchTurnId) || (jumpedTurnId && turn.id === jumpedTurnId))}
                    checkpointId={turn.kind === "user" ? checkpointByUserTurn.get(turn.id)?.id : undefined}
                    checkpointUnavailable={turn.kind === "user" ? checkpointByUserTurn.get(turn.id)?.unavailable : undefined}
                    onRetry={handleRetryMessage}
                    onPendingRetry={handlePendingRetry}
                    onPendingDiscard={handlePendingDiscard}
                    onPendingResend={handlePendingResend}
                    onRestoreCheckpoint={running ? undefined : handleRequestRestore}
                    onSurfaceUpdated={handleSurfaceUpdated}
                    onInlineAction={handleInlineAction}
                    onCopyFromHere={handleCopyFromHere}
                    onCopyWithQuestion={handleCopyWithQuestion}
                    onStartSelect={handleStartSelect}
                    onOpenImage={handleOpenImage}
                    background={background}
                    ttsTarget={ttsTarget}
                  />
                );
                return (
                  <SelectableTurn
                    turnKey={turn.key}
                    selecting={selecting}
                    selected={selecting && selection.keys.has(turn.key)}
                    selectable={selecting && selectableSet.has(turn.key)}
                    label={selecting ? checkboxLabel(turn) : ""}
                    onToggle={handleToggleTurn}
                  >
                    {content}
                  </SelectableTurn>
                );
              }}
            </TranscriptRows>
          )}

          {/* Nobody stopped the last run: it ended with its Provider process. */}
          {runCut && groupedTurns.length > 0 && <CutRunNotice />}

          {/* Unattached session-level attention requests */}
          {unattachedAttention.length > 0 && (
            <div className="my-3 space-y-2">
              {unattachedAttention.map((item) => {
                const key = requestKey(item);
                const keep = () => keepRequest(key);
                const onPress = (event: React.PointerEvent<HTMLDivElement>) => {
                  keep();
                  if (item.kind === "permission" && event.button === 0 && event.isPrimary &&
                      event.target instanceof Element && event.target.closest("button")) {
                    setPress({ key, pointer: event.pointerId, messages: displayMessages });
                  }
                };
                return (
                  <div key={key} onPointerDownCapture={onPress} onFocusCapture={keep}>
                    <AttentionCard item={item} inline />
                  </div>
                );
              })}
            </div>
          )}

          {/* What the run is at stands above the composer; here only what
              belongs to the conversation. */}
          <CompactionBanner compaction={session.compaction} />
          {session.retry && <RetryIndicator retry={session.retry} />}
        </div>
      </div>

      {/* Floating Scroll-to-Bottom Button */}
      {showScrollBtn && !selecting && (
        <button
          type="button"
          onClick={scrollToBottom}
          aria-label="맨 아래로 이동"
          className="absolute right-5 bottom-3 z-20 inline-flex items-center gap-1 px-2.5 py-1.5 rounded-full bg-panel border border-border2 shadow-lg text-[12px] text-text hover:border-accent cursor-pointer"
        >
          <ArrowDown size={13} /> 맨 아래로
        </button>
      )}
      </div>

      {selecting && (
        <SelectionBar
          ref={selectionBarRef}
          count={selection.keys.size}
          total={orderedKeys.length}
          partial={Boolean(olderCursor)}
          onCopyWhole={exportReady.available && !exportBusy ? () => void copyConversation(session.key) : undefined}
          onCopy={() => copySelection("markdown")}
          onCopyText={() => copySelection("text")}
          onExport={exportSelection}
          onSelectAll={() => setSelection(selectAll(orderedKeys))}
          onDone={endSelection}
        />
      )}

      <SessionBar
        session={session}
        open={progressOpen}
        onOpenChange={setProgressOpen}
        changes={changes}
        onReview={() => useUI.getState().setFlowDialog({ kind: "review", workspace: session.workspace, session: session.key, since: "open" })}
      >
        <SessionChecklist {...checklist} />
      </SessionBar>

      {/* Composer */}
      <div className="max-w-3xl w-full mx-auto">
        {composer}
      </div>

      {treeOpen && (
        <SessionTreeModal
          open={treeOpen}
          onOpenChange={setTreeOpen}
          sessionKey={session.key}
          sessionTitle={session.title}
          storageScope={scope}
          readOnlyReview={session.readOnlyReview}
        />
      )}

      <ImageLightbox image={lightbox} onClose={closeLightbox} onClosed={restoreLightboxFocus} />

      {/* Git-Safe Turn Checkpoint Restore Confirm */}
      <ConfirmDialog
        open={Boolean(restoreTarget)}
        onOpenChange={(o) => { if (!o) setRestoreTarget(null); }}
        title="이 턴 이전 상태로 워크스페이스 복원"
        description={restoreConfirmText(restoreTarget?.label ?? "")}
        confirmLabel="이 시점으로 복원"
        danger
        onConfirm={confirmRestoreCheckpoint}
      />
    </div>
  );
}

/**
 * An attached image, enlarged over the whole viewport. A Radix dialog in a
 * portal: Esc and the backdrop close it, focus stays inside while it is open
 * and `onClosed` hands it back to the thumbnail afterwards.
 */
function ImageLightbox({
  image,
  onClose,
  onClosed,
}: {
  image: { src: string; name: string } | null;
  onClose: () => void;
  onClosed: () => void;
}) {
  return (
    <DialogPrimitive.Root open={Boolean(image)} onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onCloseAutoFocus={(e) => {
            e.preventDefault();
            onClosed();
          }}
          // The content covers the viewport, so a click beside the image is a click on it.
          onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}
          className="fixed inset-0 z-50 flex items-center justify-center p-6 outline-none"
        >
          <DialogPrimitive.Title className="sr-only">첨부 이미지 미리보기</DialogPrimitive.Title>
          <DialogPrimitive.Close
            aria-label="닫기"
            className="absolute top-4 right-4 h-9 w-9 rounded-full bg-panel border border-border2 text-text flex items-center justify-center cursor-pointer"
          >
            <X size={16} />
          </DialogPrimitive.Close>
          {image && (
            <img
              data-native-menu=""
              src={image.src}
              alt={image.name ? `${image.name} 확대 미리보기` : "확대 미리보기"}
              className="max-w-full max-h-[88dvh] rounded-xl border border-border2 shadow-2xl object-contain"
            />
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

/** Distinct accessible name of a turn's selection checkbox. */
function checkboxLabel(turn: GroupedTurn): string {
  const lead = (text: string) => {
    const line = text.replace(/\s+/g, " ").trim();
    return line.length > 20 ? `${line.slice(0, 20)}…` : line;
  };
  if (turn.kind === "user") return `내 메시지 선택: ${lead(turn.message.text) || "첨부"}`;
  const time = turn.created ? ` · ${formatClockTime(turn.created)}` : "";
  return `응답 선택${time}: ${lead(turn.text) || "작업 단계"}`;
}

/** First match inside the scroller's visible area (the virtual list renders some rows off screen). */
function firstVisible(scroller: HTMLElement | null, selector: string): HTMLElement | null {
  if (!scroller) return null;
  const view = scroller.getBoundingClientRect();
  for (const el of scroller.querySelectorAll<HTMLElement>(selector)) {
    const box = el.getBoundingClientRect();
    if (box.top >= view.top && box.bottom <= view.bottom) return el;
  }
  return null;
}
