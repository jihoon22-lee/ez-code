import { create } from "zustand";
import { parseSharedChange, type SharedChange } from "../lib/shared-sync-engine";
import { api, ApiError } from "../lib/api";
import { onUnauthorized } from "../lib/auth-events";
import { latestRequests } from "../lib/latest-request";
import { daemonTimeIs } from "../lib/daemon-clock";
import { retryingRead, transient } from "../lib/retrying-read";
import { hasScheduleNotices } from "../lib/schedule-features";
import { scheduleNoticesOf, type ScheduleNoticeItem } from "../lib/schedule-notices";
import { listAll, listOne, type ListedSession } from "../lib/session-list";
import { createStreamSupervisor, type StreamView } from "../lib/stream-supervisor";
import { editorBuffers } from "./editor-buffers";
import { progressArrived, progressReplaced, useProgressStore } from "./progress";
import { providerOfSessionKey, selectSessionStores, sessionScope } from "./session-storage";
import { keepsSessionState, sessionRemoved, sessionsListed } from "./session-lifecycle";
import { createStateJournal, mergeStateAnswer } from "./state-order";
// Each keeps something per session and registers it for cleanup (session-lifecycle.ts).
import "./attention-drafts";
import "./composer-memory";
import "./pending-prompts";
import "./unsettled-queue";
import type { CommandRun, PullUpdate } from "../lib/wire.gen";
import type { TransferApproval } from "../lib/project-boundary";
import type { AttentionItem, GeneratedSurfaceEntry, LiveToolUpdate, McpChangedEvent, Message, ProgressSummary, Project, Provider, Session, StateSnapshot } from "../lib/types";

export interface StreamDeltaPayload {
  key: string;
  providerEpoch?: string;
  id: string;
  offset: number;
  delta: string;
  truncated?: boolean;
  unverified?: boolean;
  startedAt?: number;
  firstTokenAt?: number;
  firstTextAt?: number;
}

export interface StreamSnapshotPayload {
  key: string;
  providerEpoch?: string;
  id: string;
  role?: "assistant" | "user" | "event";
  text: string;
  truncated?: boolean;
  unverified?: boolean;
}

export interface SessionDetailNotice {
  key: string;
  messageID?: string;
  providerEpoch?: string;
}

export interface WorkspaceChangedEvent {
  paths?: string[];
  workspace: string;
  kinds: string[];
  branch?: string;
}

export interface CachedSessionDetail {
  messages: Message[];
  olderCursor: string;
  surfaces: GeneratedSurfaceEntry[];
  plan: { revision: number; items: { text: string; done: boolean }[] } | null;
  updatedAt: number;
  /** True when the cached tail was trimmed while inactive; next head read replaces it cleanly. */
  trimmed?: boolean;
}

export const SESSION_CACHE_LIMIT = 32;
export const SESSION_CACHE_MAX_BYTES = 16 * 1024 * 1024;
export const SESSION_CACHE_INACTIVE_MESSAGES = 100;

const sessionDetailCache = new Map<string, CachedSessionDetail>();
const sessionCacheBytes = new Map<string, number>();
let totalSessionCacheBytes = 0;

function estimateMessageBytes(m: Message): number {
  let bytes = 256 + (m.id.length + (m.text?.length ?? 0)) * 2;
  if (m.parts) {
    for (const part of m.parts) {
      bytes += 128 + ((part.detail?.length ?? 0) + (part.output?.length ?? 0) + (part.error?.length ?? 0) + (part.diff?.length ?? 0) + (part.path?.length ?? 0)) * 2;
      if (part.input) {
        try {
          bytes += JSON.stringify(part.input).length * 2;
        } catch {
          bytes += 256;
        }
      }
    }
  }
  return bytes;
}

export function estimateSessionDetailBytes(detail: CachedSessionDetail): number {
  let bytes = 512 + detail.olderCursor.length * 2;
  for (const m of detail.messages) bytes += estimateMessageBytes(m);
  for (const s of detail.surfaces) {
    bytes += 256 + (s.id.length + (s.fallback?.length ?? 0)) * 2;
    if (s.document) {
      try {
        bytes += JSON.stringify(s.document).length * 2;
      } catch {
        bytes += 1024;
      }
    }
  }
  if (detail.plan) {
    for (const item of detail.plan.items) bytes += 64 + item.text.length * 2;
  }
  return bytes;
}

function evictSessionCache(preserve?: Set<string>) {
  for (const key of sessionDetailCache.keys()) {
    if (sessionDetailCache.size <= SESSION_CACHE_LIMIT && totalSessionCacheBytes <= SESSION_CACHE_MAX_BYTES) break;
    if (preserve?.has(key) && sessionDetailCache.size <= SESSION_CACHE_LIMIT) continue;
    deleteCachedSessionDetail(key);
  }
  // If preserved active sessions alone still exceed the hard count limit, evict oldest anyway.
  while (sessionDetailCache.size > SESSION_CACHE_LIMIT) {
    const oldest = sessionDetailCache.keys().next().value;
    if (!oldest) break;
    deleteCachedSessionDetail(oldest);
  }
}

export function getSessionCacheStats(): { count: number; bytes: number } {
  return { count: sessionDetailCache.size, bytes: totalSessionCacheBytes };
}

export function getCachedSessionDetail(key: string): CachedSessionDetail | undefined {
  const hit = sessionDetailCache.get(key);
  if (!hit) return undefined;
  // Refresh LRU order
  sessionDetailCache.delete(key);
  sessionDetailCache.set(key, hit);
  return hit;
}

export function setCachedSessionDetail(key: string, patch: Partial<CachedSessionDetail>, scope = sessionScope(key)) {
  // A read can complete after the provider notification cleared this cache.
  if (scope !== sessionScope(key)) return;
  const prev = sessionDetailCache.get(key) ?? {
    messages: [],
    olderCursor: "",
    surfaces: [],
    plan: null,
    updatedAt: 0,
  };
  let next: CachedSessionDetail = {
    ...prev,
    ...patch,
    // A fresh authoritative history write clears any prior trimmed flag unless explicitly set.
    trimmed: patch.trimmed !== undefined ? patch.trimmed : patch.messages !== undefined ? false : prev.trimmed,
    updatedAt: Date.now(),
  };
  let bytes = estimateSessionDetailBytes(next);
  // Keep a single huge session from blowing the whole 16 MiB budget on its own.
  if (bytes > SESSION_CACHE_MAX_BYTES / 2 && next.messages.length > SESSION_CACHE_INACTIVE_MESSAGES) {
    next = {
      ...next,
      messages: next.messages.slice(-SESSION_CACHE_INACTIVE_MESSAGES),
      olderCursor: "",
      trimmed: true,
    };
    bytes = estimateSessionDetailBytes(next);
  }
  const prevBytes = sessionCacheBytes.get(key) ?? 0;
  totalSessionCacheBytes = Math.max(0, totalSessionCacheBytes - prevBytes + bytes);
  sessionDetailCache.delete(key);
  sessionDetailCache.set(key, next);
  sessionCacheBytes.set(key, bytes);
  evictSessionCache(new Set([key]));
}

/**
 * Trims inactive cached sessions down to their recent tail so switching across
 * dozens of long conversations stays well within the 16 MiB cache budget.
 */
export function trimInactiveSessionDetails(activeKeys: Iterable<string>) {
  const active = new Set<string>();
  for (const key of activeKeys) {
    if (key) active.add(key);
  }
  for (const [key, detail] of sessionDetailCache.entries()) {
    if (active.has(key)) continue;
    if (detail.messages.length <= SESSION_CACHE_INACTIVE_MESSAGES) continue;
    const trimmed: CachedSessionDetail = {
      ...detail,
      messages: detail.messages.slice(-SESSION_CACHE_INACTIVE_MESSAGES),
      olderCursor: "",
      trimmed: true,
    };
    const prevBytes = sessionCacheBytes.get(key) ?? 0;
    const nextBytes = estimateSessionDetailBytes(trimmed);
    totalSessionCacheBytes = Math.max(0, totalSessionCacheBytes - prevBytes + nextBytes);
    sessionDetailCache.set(key, trimmed);
    sessionCacheBytes.set(key, nextBytes);
  }
  evictSessionCache(active);
}

export function deleteCachedSessionDetail(key: string) {
  const prevBytes = sessionCacheBytes.get(key) ?? 0;
  if (sessionDetailCache.delete(key)) {
    sessionCacheBytes.delete(key);
    totalSessionCacheBytes = Math.max(0, totalSessionCacheBytes - prevBytes);
  }
}

keepsSessionState({ name: "session detail cache", drop: deleteCachedSessionDetail, sessions: () => sessionDetailCache.keys() });

/** A slot of a Project's (workspace "") or a Workspace's panel changed. */
export interface ScopedSurfaceEvent {
  id: string;
  scope: "workspace" | "project";
  project: string;
  workspace: string;
}

type StreamListeners = {
  textSnapshot: Set<(e: StreamSnapshotPayload) => void>;
  textDelta: Set<(e: StreamDeltaPayload) => void>;
  reasoningDelta: Set<(e: StreamDeltaPayload) => void>;
  toolUpdate: Set<(e: LiveToolUpdate) => void>;
  detail: Set<(e: SessionDetailNotice) => void>;
  surface: Set<(e: { session: string; id: string }) => void>;
  scopedSurface: Set<(e: ScopedSurfaceEvent) => void>;
  surfaceForms: Set<() => void>;
  workspaceChanged: Set<(e: WorkspaceChangedEvent) => void>;
  mcp: Set<(e: McpChangedEvent) => void>;
  guide: Set<() => void>;
  updateMode: Set<() => void>;
  budget: Set<(scope: string) => void>;
  shared: Set<(e: SharedChange | undefined) => void>;
  boundary: Set<(e: BoundaryChangedEvent) => void>;
  schedules: Set<() => void>;
  work: Set<(project: string) => void>;
  commandRun: Set<(run: CommandRun) => void>;
  commands: Set<(project: string) => void>;
  flow: Set<(workspace: string) => void>;
  presets: Set<() => void>;
  snippets: Set<() => void>;
  githubHosts: Set<(removed?: string) => void>;
  pulls: Set<(update: PullUpdate) => void>;
  queue: Set<(session: string) => void>;
  resync: Set<() => void>;
  trustAnswered: Set<(project: string) => void>;
  sessionAsset: Set<(e: { key?: string; type?: string }) => void>;
};

/**
 * The Project boundary changed (global `boundary` event, `project-scope-v1`):
 * a session's grants or transfer approvals (`session`, the root session for
 * grants), persistent access from a Project (`project`), or a Provider's saved grants (`provider`).
 */
export interface BoundaryChangedEvent {
  project?: string;
  session?: string;
  provider?: string;
}

const listeners: StreamListeners = {
  textSnapshot: new Set(),
  textDelta: new Set(),
  reasoningDelta: new Set(),
  toolUpdate: new Set(),
  detail: new Set(),
  surface: new Set(),
  scopedSurface: new Set(),
  surfaceForms: new Set(),
  workspaceChanged: new Set(),
  mcp: new Set(),
  guide: new Set(),
  updateMode: new Set(),
  budget: new Set(),
  shared: new Set(),
  boundary: new Set(),
  schedules: new Set(),
  work: new Set(),
  commandRun: new Set(),
  commands: new Set(),
  flow: new Set(),
  presets: new Set(),
  snippets: new Set(),
  githubHosts: new Set(),
  pulls: new Set(),
  queue: new Set(),
  resync: new Set(),
  trustAnswered: new Set(),
  sessionAsset: new Set(),
};

export const streamBus = {
  onTextSnapshot(fn: (e: StreamSnapshotPayload) => void) {
    listeners.textSnapshot.add(fn);
    return () => { listeners.textSnapshot.delete(fn); };
  },
  onTextDelta(fn: (e: StreamDeltaPayload) => void) {
    listeners.textDelta.add(fn);
    return () => { listeners.textDelta.delete(fn); };
  },
  onReasoningDelta(fn: (e: StreamDeltaPayload) => void) {
    listeners.reasoningDelta.add(fn);
    return () => { listeners.reasoningDelta.delete(fn); };
  },
  onToolUpdate(fn: (e: LiveToolUpdate) => void) {
    listeners.toolUpdate.add(fn);
    return () => { listeners.toolUpdate.delete(fn); };
  },
  onDetail(fn: (e: SessionDetailNotice) => void) {
    listeners.detail.add(fn);
    return () => { listeners.detail.delete(fn); };
  },
  onSurface(fn: (e: { session: string; id: string }) => void) {
    listeners.surface.add(fn);
    return () => { listeners.surface.delete(fn); };
  },
  onSessionAsset(fn: (e: { key?: string; type?: string }) => void) {
    listeners.sessionAsset.add(fn);
    return () => { listeners.sessionAsset.delete(fn); };
  },
  /** A slot of a Project's or Workspace's panel changed (global `scoped-surface` event, IDs only). */
  onScopedSurface(fn: (e: ScopedSurfaceEvent) => void) {
    listeners.scopedSurface.add(fn);
    return () => { listeners.scopedSurface.delete(fn); };
  },
  /** A generated form started or stopped waiting in some session (global `surface-forms` event). */
  onSurfaceForms(fn: () => void) {
    listeners.surfaceForms.add(fn);
    return () => { listeners.surfaceForms.delete(fn); };
  },
  onWorkspaceChanged(fn: (e: WorkspaceChangedEvent) => void) {
    listeners.workspaceChanged.add(fn);
    return () => { listeners.workspaceChanged.delete(fn); };
  },
  /** A Provider's MCP server changed its status or resources (global `mcp` event). */
  onMcp(fn: (e: McpChangedEvent) => void) {
    listeners.mcp.add(fn);
    return () => { listeners.mcp.delete(fn); };
  },
  /** A pin or a draft the user's browsers share changed on the Daemon (global `shared` event). */
  onBudgetChange(fn: (scope: string) => void) {
    listeners.budget.add(fn);
    return () => { listeners.budget.delete(fn); };
  },
  onUpdateMode(fn: () => void) {
    listeners.updateMode.add(fn);
    return () => { listeners.updateMode.delete(fn); };
  },
  onGuideChange(fn: () => void) {
    listeners.guide.add(fn);
    return () => { listeners.guide.delete(fn); };
  },
  onShared(fn: (e: SharedChange | undefined) => void) {
    listeners.shared.add(fn);
    return () => { listeners.shared.delete(fn); };
  },
  onBoundary(fn: (e: BoundaryChangedEvent) => void) {
    listeners.boundary.add(fn);
    return () => { listeners.boundary.delete(fn); };
  },
  /** A schedule's target went or came back (global `schedules` event, schedule-attention-v1). */
  onSchedules(fn: () => void) {
    listeners.schedules.add(fn);
    return () => { listeners.schedules.delete(fn); };
  },
  /** The tasks or notes of a Project changed; "" when it may be any (global `work` event). */
  onWork(fn: (project: string) => void) {
    listeners.work.add(fn);
    return () => { listeners.work.delete(fn); };
  },
  /** A preparation or a check began, went on or ended (global `command` event). */
  onCommandRun(fn: (run: CommandRun) => void) {
    listeners.commandRun.add(fn);
    return () => { listeners.commandRun.delete(fn); };
  },
  /** The registered commands of a Project changed (global `commands` event). */
  onCommands(fn: (project: string) => void) {
    listeners.commands.add(fn);
    return () => { listeners.commands.delete(fn); };
  },
  /** Something else becomes of a failed check in a Workspace (global `flow` event). */
  onFlow(fn: (workspace: string) => void) {
    listeners.flow.add(fn);
    return () => { listeners.flow.delete(fn); };
  },
  /** The role presets changed (global `presets` event). */
  onPresets(fn: () => void) {
    listeners.presets.add(fn);
    return () => { listeners.presets.delete(fn); };
  },
  /** The prompt snippets changed (global `snippets` event). */
  onSnippets(fn: () => void) {
    listeners.snippets.add(fn);
    return () => { listeners.snippets.delete(fn); };
  },
  onGitHubHosts(fn: (removed?: string) => void) {
    listeners.githubHosts.add(fn);
    return () => { listeners.githubHosts.delete(fn); };
  },
  /** GitHub was asked about branches of a repository (global `pulls` event). */
  onPulls(fn: (update: PullUpdate) => void) {
    listeners.pulls.add(fn);
    return () => { listeners.pulls.delete(fn); };
  },
  /** The prompts that wait in one session changed (global `queue` event). */
  onQueue(fn: (session: string) => void) {
    listeners.queue.add(fn);
    return () => { listeners.queue.delete(fn); };
  },
  onResync(fn: () => void) {
    listeners.resync.add(fn);
    return () => { listeners.resync.delete(fn); };
  },
  /**
   * A Project that waited for the answer about its repository config has it
   * now, given in this browser or in another one. What its Provider refused
   * for want of it can be asked again.
   */
  onTrustAnswered(fn: (project: string) => void) {
    listeners.trustAnswered.add(fn);
    return () => { listeners.trustAnswered.delete(fn); };
  },
};

function retainEditorWorkspaces(projects: Project[]) {
  editorBuffers.retain(projects.flatMap((p) => (p.workspaces ?? []).map((w) => w.id)));
}

// What the stream and the page's own actions changed while a state read was
// out (see state-order.ts).
const stateJournal = createStateJournal();

const attentionRequests = latestRequests();
/** The request number of the attention answer the list shows now. */
let attentionApplied = 0;
// A read of the attention list that failed is tried again by itself: the
// stream can be healthy while one request fails, and then nothing else would
// ask until the next request or reply, with the list and its badge left as
// they were. A refusal is not asked again (a 401 is the sign-in check's to
// settle).
const attentionRead = retryingRead(readAttention, {
  again: (err) => useAppStore.getState().authState === "authenticated" && transient(err),
});

async function readAttention() {
  // Called from the snapshot, a resync, an attention event and every reply:
  // an older answer that lands after a newer one was applied would bring an
  // answered request back, so it is dropped. An older answer that lands
  // while the newer read is still out (or after it failed) is still newer
  // than what the list shows, so it is applied.
  const request = attentionRequests.begin();
  const res = await api<{ items?: AttentionItem[]; transfers?: TransferApproval[] }>("/api/attention");
  if (request < attentionApplied) return;
  attentionApplied = request;
  const items = res.items ?? [];
  const transfers = res.transfers ?? [];
  const current = useAppStore.getState();
  if (items.length || current.attention.length || transfers.length || current.transfers.length) {
    useAppStore.setState({ attention: items, transfers });
  }
  // Answer drafts are not pruned by this list. Right after a Daemon
  // restart it is empty until the Providers have reported, and the
  // request a half-typed answer belongs to comes back a moment later.
}

const scheduleNoticeRequests = latestRequests();
/** The request number of the schedule notices the page shows now. */
let scheduleNoticesApplied = 0;
// Like the attention list: tried again by itself while the failure is one
// another try can get past.
const scheduleNoticeRead = retryingRead(readScheduleNotices, {
  again: (err) => useAppStore.getState().authState === "authenticated" && transient(err),
});

async function readScheduleNotices() {
  // A Daemon from before schedule-attention-v1 marks nothing: not read.
  if (!hasScheduleNotices(useAppStore.getState().features)) {
    if (useAppStore.getState().scheduleNotices.length > 0) useAppStore.setState({ scheduleNotices: [] });
    return;
  }
  // Called from the snapshot, a resync and a schedules event: an older
  // answer that lands after a newer one was applied is dropped.
  const request = scheduleNoticeRequests.begin();
  const res = await api<unknown>("/api/schedules");
  if (request < scheduleNoticesApplied) return;
  scheduleNoticesApplied = request;
  const notices = scheduleNoticesOf(res);
  if (notices.length || useAppStore.getState().scheduleNotices.length) useAppStore.setState({ scheduleNotices: notices });
}

function normalizeSession(row: Session, prev?: Session): Session {
  if (prev?.storageScope !== row.storageScope) prev = undefined;
  // The Daemon leaves these out of a row when they are false or empty
  // (`omitempty`, `omitzero`), so a row that lacks one means it no longer
  // applies. Taking the previous row's value would keep a restored session in
  // the archive, a retry and a compaction on screen after they ended, or the
  // notice of a cut answer under a reply the user stopped later.
  const {
    archived: _archived,
    readOnlyReview: _readOnly,
    variant: _variant,
    parentNative: _parent,
    retry: _retry,
    compaction: _compaction,
    cut: _cut,
    ...rest
  } = prev ?? ({} as Session);
  return {
    ...rest,
    ...row,
    attention: row.attention ?? prev?.attention ?? { known: true, permissions: 0, questions: 0 },
  };
}

// REST and the opening SSE frame often carry the same snapshot. Reuse
// unchanged JSON lists so trees and virtual lists keep their measurements.
// Compare full wire values: a request, model or store can change while the
// session ID, count and updated time all stay the same.
function stableList<T>(previous: T[], incoming: T[]): T[] {
  if (incoming === previous || (incoming.length === previous.length &&
      (!incoming.length || JSON.stringify(incoming) === JSON.stringify(previous)))) return previous;
  return incoming;
}

function indexSessions(sessions: Session[]): Record<string, Session> {
  const byKey: Record<string, Session> = {};
  for (const s of sessions) byKey[s.key] = s;
  return byKey;
}

function compareSessions(a: Session, b: Session): number {
  return (b.updated ?? 0) - (a.updated ?? 0) || a.key.localeCompare(b.key);
}

interface AppState {
  authState: "checking" | "unauthenticated" | "authenticated";
  bootstrapError: string;
  /** The live stream's real state; "open" means open and delivering. */
  stream: StreamView;
  generation: string;
  projects: Project[];
  providers: Provider[];
  /** Capability names the Daemon announced ("terminal-cwd", ...); empty until the first state. */
  features: string[];
  /** Every change of a session makes a new array: for what looks at all of them at one moment. */
  sessions: Session[];
  sessionsByKey: Record<string, Session>;
  /** What a list of sessions is made of. It stays the same array while sessions only work. */
  listed: ListedSession[];
  attention: AttentionItem[];
  transfers: TransferApproval[];
  /** Schedules whose target is gone; they count with `attention` (see attentionCount). */
  scheduleNotices: ScheduleNoticeItem[];
  bootstrap: () => Promise<void>;
  refreshState: () => Promise<void>;
  refreshAttention: () => Promise<void>;
  refreshScheduleNotices: () => Promise<void>;
  applySnapshot: (snap: StateSnapshot) => void;
  upsertSession: (row: Session) => void;
  removeSessionLocal: (key: string) => void;
  setAuthState: (authState: AppState["authState"]) => void;
}

let activeES: EventSource | null = null;
let activeClientId = "";
let watchedKeys: string[] = [];
let subscriptionUpdate: AbortController | null = null;
let hasReceivedSnapshot = false;

function generateStreamClientId(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return `sse-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

export const useAppStore = create<AppState>((set, get) => ({
  authState: "checking",
  bootstrapError: "",
  stream: { status: "idle", attempt: 0, retryAt: 0 },
  generation: "",
  projects: [],
  providers: [],
  features: [],
  sessions: [],
  sessionsByKey: {},
  listed: [],
  attention: [],
  transfers: [],
  scheduleNotices: [],

  setAuthState: (authState) => set({ authState }),

  applySnapshot: (snap) => {
    if (!snap || typeof snap !== "object") return;
    stateJournal.snapshot();
    applyState(snap);
  },

  upsertSession: (rawRow) =>
    set((s) => {
      stateJournal.upserted(rawRow.key);
      const prev = s.sessionsByKey[rawRow.key];
      const row = normalizeSession(rawRow, prev);
      // A replay still belongs to the journal above. Only skip publishing
      // after comparing the normalized row, including every optional field.
      if (prev && prev.updated === row.updated && prev.title === row.title && prev.status === row.status &&
          JSON.stringify(prev) === JSON.stringify(row)) return s;
      const sessionsByKey = { ...s.sessionsByKey, [row.key]: row };
      const listed = listOne(s.listed, row, prev);
      const idx = s.sessions.findIndex((x) => x.key === row.key);
      if (idx >= 0) {
        const orderUnchanged =
          prev &&
          (prev.updated ?? 0) === (row.updated ?? 0) &&
          (idx === 0 || compareSessions(s.sessions[idx - 1], row) <= 0) &&
          (idx === s.sessions.length - 1 || compareSessions(row, s.sessions[idx + 1]) <= 0);
        const next = s.sessions.slice();
        next[idx] = row;
        if (!orderUnchanged) {
          next.sort(compareSessions);
        }
        return { sessions: next, sessionsByKey, listed };
      }
      const next = [row, ...s.sessions];
      next.sort(compareSessions);
      return { sessions: next, sessionsByKey, listed };
    }),

  removeSessionLocal: (key) =>
    set((s) => {
      stateJournal.removed(key);
      sessionRemoved(key);
      if (!(key in s.sessionsByKey)) return s;
      const sessionsByKey = { ...s.sessionsByKey };
      delete sessionsByKey[key];
      return {
        sessions: s.sessions.filter((x) => x.key !== key),
        sessionsByKey,
        listed: s.listed.filter((x) => x.key !== key),
      };
    }),

  refreshState: async () => {
    await readState();
  },

  refreshAttention: () => attentionRead.run(),

  refreshScheduleNotices: () => scheduleNoticeRead.run(),

  bootstrap: async () => {
    set({ bootstrapError: "" });
    try {
      await fetchState();
      set({ authState: "authenticated", bootstrapError: "" });
      void get().refreshAttention();
      void get().refreshScheduleNotices();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        set({ authState: "unauthenticated", bootstrapError: "" });
      } else {
        set({
          bootstrapError: err instanceof ApiError ? err.message : "서버에 연결할 수 없습니다. Daemon·Gateway 상태를 확인하세요.",
        });
      }
    }
  },
}));

/** How many of the questions about a Project are answered. One carried over from before the question is not. */
function answers(project: Project): number {
  return Number(project.configTrusted === true && project.configTrustCarried !== true) + Number(project.configTrustClaude === true);
}

// Whichever way the Projects changed (the stream, a state read, this page's
// own PATCH), one that now has an answer it lacked is told to its listeners.
useAppStore.subscribe((state, prev) => {
  if (state.projects === prev.projects) return;
  const before = new Map(prev.projects.map((project) => [project.id, project]));
  for (const project of state.projects) {
    const was = before.get(project.id);
    if (!was || answers(project) <= answers(was)) continue;
    for (const fn of listeners.trustAnswered) {
      try {
        fn(project.id);
      } catch (err) {
        console.error("A listener of the event stream failed", err);
      }
    }
  }
});

/** Applies a whole state: the stream's snapshot, or a read's answer already put in its place. */
// A public session key in a remove frame has no storage scope. REST can
// announce a store change before the stream delivers that frame. Remember
// just the latest switch per provider, not a revision for every session.
const switchedAt = new Map<string, number>();
let lastSwitch = 0;

function predatesSwitch(id: string, provider?: string) {
  if (!id || !switchedAt.size) return false;
  const colon = id.lastIndexOf(":");
  if (colon < 0) return false;
  const generation = useAppStore.getState().generation;
  if (id.slice(0, colon) !== generation) return true;
  const limit = provider === undefined ? lastSwitch : switchedAt.get(provider);
  return limit !== undefined && Number(id.slice(colon + 1)) <= limit;
}

function applyState(snap: StateSnapshot) {
  const get = useAppStore.getState;
  const generation = snap.epoch ?? snap.generation ?? get().generation;
  if (generation !== get().generation) {
    switchedAt.clear();
    lastSwitch = 0;
  } else if (snap.revision !== undefined && snap.revision < lastSwitch) {
    return;
  }
  if (Array.isArray(snap.providers)) {
    const changed = selectSessionStores(snap.providers);
    if (changed.size && snap.revision !== undefined) {
      lastSwitch = snap.revision;
      for (const id of changed) switchedAt.set(id, lastSwitch);
    }
  }
  const previous = get();
  const sessions = Array.isArray(snap.sessions)
    ? stableList(previous.sessions, snap.sessions.map((s) => normalizeSession(s)))
    : previous.sessions;
  if (Array.isArray(snap.sessions)) {
    // A key missing from the snapshot is not proof of removal: a provider
    // whose list has not loaded has no rows. Pending bubbles and unsettled
    // queue adds hold the only copy of what the user sent, so what is kept
    // per session goes only when the session is provably gone (the rule
    // ui-store prunes tabs by).
    const providers = Array.isArray(snap.providers) ? snap.providers : get().providers;
    sessionsListed(sessions.map((s) => s.key), providers.map((p) => p.id));
  }
  if (Array.isArray(snap.projects)) retainEditorWorkspaces(snap.projects);
  if (typeof snap.now === "number") daemonTimeIs(snap.now);
  if (snap.progress) progressReplaced(snap.progress);
  useAppStore.setState({
    generation,
    projects: Array.isArray(snap.projects) ? stableList(previous.projects, snap.projects) : previous.projects,
    providers: Array.isArray(snap.providers) ? stableList(previous.providers, snap.providers) : previous.providers,
    features: Array.isArray(snap.features) ? stableList(previous.features, snap.features) : previous.features,
    sessions,
    sessionsByKey: sessions === previous.sessions ? previous.sessionsByKey : indexSessions(sessions),
    listed: sessions === previous.sessions ? previous.listed : listAll(previous.listed, sessions, previous.sessionsByKey),
  });
}

/**
 * Reads the state. Its answer is a picture taken while the stream went on
 * reporting, so what the stream (or the page) changed since the request left
 * stays as it is, and an answer overtaken by a whole newer state is not
 * applied at all. Throws what the request threw.
 */
async function fetchState(): Promise<void> {
  const read = stateJournal.begin();
  let answer: StateSnapshot;
  try {
    answer = await api<StateSnapshot>("/api/state", { unauthorized: "caller" });
  } catch (err) {
    stateJournal.fail(read);
    throw err;
  }
  const changes = stateJournal.land(read);
  const { sessions, providers, projects } = useAppStore.getState();
  const progress = useProgressStore.getState().summaries;
  const state = mergeStateAnswer(answer, { sessions, providers, projects, progress }, changes, compareSessions);
  if (state && typeof state === "object") applyState(state);
}

/**
 * Reads the state and applies it. A 401 here is the browser session itself
 * (the Gateway answers it before anything is proxied): the stream is closed
 * and the pairing screen shown.
 */
async function readState(): Promise<"ok" | "unauthorized" | "failed"> {
  try {
    await fetchState();
    return "ok";
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      disconnectEventStream();
      useAppStore.setState({ authState: "unauthenticated" });
      return "unauthorized";
    }
    return "failed";
  }
}

// A 401 on any other REST call while signed in. The EventSource can stay open
// after the browser session ended, so nothing else would notice. Not every
// 401 is the browser session's (a Provider's own 401 is passed through), so
// one state read decides, shared by every call that failed meanwhile; a
// read that answered is trusted for a moment.
const AUTH_TRUST_MS = 10_000;
let authCheck: Promise<void> | null = null;
let authConfirmedAt = -Infinity;

function checkSignedIn() {
  if (authCheck || useAppStore.getState().authState !== "authenticated") return;
  if (Date.now() - authConfirmedAt < AUTH_TRUST_MS) return;
  authCheck = readState()
    .then((result) => {
      if (result === "ok") authConfirmedAt = Date.now();
    })
    .finally(() => {
      authCheck = null;
    });
}

onUnauthorized(checkSignedIn);

/**
 * Calls every listener of one stream event. One that throws is reported and
 * does not keep the event from the others: they belong to different panes.
 */
function emit<T>(to: Set<(event: T) => void>, event: T) {
  for (const fn of to) {
    try {
      fn(event);
    } catch (err) {
      console.error("A listener of the event stream failed", err);
    }
  }
}

function notifyResyncListeners() {
  for (const fn of listeners.resync) {
    try {
      fn();
    } catch (err) {
      console.error("A listener of the event stream failed", err);
    }
  }
}

/** A frame's payload; `undefined` for a frame that is not JSON. */
function payload(ev: MessageEvent): unknown {
  try {
    return JSON.parse(ev.data);
  } catch {
    return undefined;
  }
}

// A frame about sessions, Providers or Projects that cannot be read leaves
// the page behind the Daemon with nothing to say so: the next frame may be
// about something else. One state read catches up, shared by a burst.
let catchingUp: Promise<void> | null = null;

function catchUpAfterUnreadable(name: string) {
  console.error(`An unreadable "${name}" frame arrived on the event stream; reading the state again`);
  catchingUp ??= useAppStore
    .getState()
    .refreshState()
    .finally(() => {
      catchingUp = null;
    });
}

const supervisor = createStreamSupervisor({
  now: () => Date.now(),
  random: () => Math.random(),
  setTimer: (fn, ms) => window.setTimeout(fn, ms),
  clearTimer: (id) => window.clearTimeout(id),
  connect: () => openStream(),
  close: () => closeStream(),
  probe: async () => {
    try {
      // A hung probe (half-open connection) would leave the retry dead.
      await api<StateSnapshot>("/api/state", { signal: AbortSignal.timeout(10_000), unauthorized: "caller" });
      return "ok";
    } catch (err) {
      return err instanceof ApiError && err.status === 401 ? "unauthorized" : "down";
    }
  },
  onStatus: (stream) => useAppStore.setState({ stream }),
  onUnauthorized: () => useAppStore.getState().setAuthState("unauthenticated"),
});

/** Skips the remaining reconnect backoff. */
export function reconnectEventStreamNow() {
  supervisor.retryNow();
}

// Fast mobile Wi-Fi <-> 5G handoff & wake-from-sleep recovery: skip remaining
// backoff when the OS reports a route change or tab foreground return.
if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
  const onNetworkChange = () => {
    if (useAppStore.getState().authState === "authenticated") {
      supervisor.nudge();
    }
  };
  window.addEventListener("online", onNetworkChange);
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", () => {
      if (document.visibilityState === "visible") onNetworkChange();
    });
  }
  const navConn = (navigator as Navigator & { connection?: EventTarget }).connection;
  navConn?.addEventListener?.("change", onNetworkChange);
}

// Keep the current selection even while a PUT is waiting for a reply.
// A retry, a new EventSource and the next PUT all use these same keys.
function sameSelection(keys: string[]) {
  return keys.length === watchedKeys.length && keys.every((key, i) => key === watchedKeys[i]);
}

export function connectEventStream(sessionKeys: string[]) {
  const next = Array.from(new Set(sessionKeys.filter(Boolean))).slice(0, 2);
  if (activeES && sameSelection(next)) return;
  watchedKeys = next;
  if (!activeES && supervisor.status === "reconnecting") return;
  if (activeES && activeES.readyState === EventSource.CONNECTING) return;
  if (activeES && activeES.readyState === EventSource.OPEN && activeClientId) {
    if (!subscriptionUpdate) updateSubscription(activeES);
    return;
  }
  supervisor.start();
}

// A changed selection and a request to recover missing text both use the
// same endpoint. Only one request may change the stream at a time.
function updateSubscription(stream: EventSource, recoverText = false) {
  const keys = watchedKeys;
  const request = new AbortController();
  subscriptionUpdate = request;
  void api("/api/events/subscription", {
    method: "PUT",
    body: { clientId: activeClientId, sessions: keys },
    signal: request.signal,
    // A local subscription change makes no Native calls. Bound the time
    // the next selection waits behind it like the reconnect probe.
    timeoutMs: 10_000,
  }).catch(() => {
    if (activeES !== stream) return;
    // The Daemon may no longer know the stream's client ID.
    if (!recoverText) supervisor.start();
    notifyResyncListeners();
  }).finally(() => {
    if (subscriptionUpdate !== request) return;
    subscriptionUpdate = null;
    if (activeES === stream && stream.readyState === EventSource.OPEN && !sameSelection(keys)) {
      updateSubscription(stream);
    }
  });
}

function closeStream() {
  if (activeES) {
    activeES.close();
    activeES = null;
  }
  activeClientId = "";
  subscriptionUpdate?.abort();
  subscriptionUpdate = null;
  hasReceivedSnapshot = false;
}

// Creates the EventSource for `watchedKeys`. Only the supervisor calls
// this, so there is never more than one stream.
function openStream() {
  closeStream();
  const initial = watchedKeys;
  activeClientId = generateStreamClientId();

  const params = new URLSearchParams({
    multiplex: "1",
    textDelta: "1",
    clientId: activeClientId,
  });
  for (const key of initial) {
    params.append("session", key);
  }
  const url = `/api/events?${params.toString()}`;
  const es = new EventSource(url);
  activeES = es;

  // Every frame proves the stream is alive; the first one after a loss
  // (applied first) makes open panes refetch what they missed.
  const on = (name: string, handle: (data: unknown, id: string) => void) => {
    es.addEventListener(name, (ev) => {
      if (activeES !== es) return;
      const resync = supervisor.received(name);
      try {
        handle(payload(ev as MessageEvent), (ev as MessageEvent).lastEventId);
      } finally {
        if (resync) notifyResyncListeners();
      }
    });
  };
  const record = (data: unknown): data is Record<string, unknown> => typeof data === "object" && data !== null;

  es.onopen = () => {
    if (activeES !== es) return;
    supervisor.opened();
    if (!sameSelection(initial) && !subscriptionUpdate) updateSubscription(es);
  };

  on("heartbeat", () => {});

  on("snapshot", (data) => {
    const snap = data as StateSnapshot | null | undefined;
    if (snap && typeof snap === "object" && Array.isArray(snap.projects)) {
      useAppStore.getState().applySnapshot(snap);
      void useAppStore.getState().refreshAttention();
      void useAppStore.getState().refreshScheduleNotices();
    } else if (snap === undefined) {
      catchUpAfterUnreadable("snapshot");
    }
    // On reconnects (after initial snapshot), notify open ChatPanes to reconcile canonical history.
    if (hasReceivedSnapshot) {
      notifyResyncListeners();
    }
    hasReceivedSnapshot = true;
  });

  on("resync", (data) => {
    // Backend emits `resync` with `data: null` (global resync) or `{ key, revision }`.
    if (record(data) && Array.isArray(data.projects)) {
      useAppStore.getState().applySnapshot(data as unknown as StateSnapshot);
    } else {
      void useAppStore.getState().refreshState();
    }
    void useAppStore.getState().refreshAttention();
    void useAppStore.getState().refreshScheduleNotices();
    notifyResyncListeners();
  });

  on("providers", (data, id) => {
    if (!Array.isArray(data)) return catchUpAfterUnreadable("providers");
    if (predatesSwitch(id)) return;
    const providers = data as Provider[];
    const changed = selectSessionStores(providers);
    if (changed.size) {
      // Detach the old rows immediately, without reporting deletions or
      // clearing partitioned input. A resync follows the store change.
      stateJournal.snapshot();
      const { sessions: rows, listed } = useAppStore.getState();
      const sessions = rows.filter((row) => !changed.has(row.provider));
      useAppStore.setState({
        providers,
        sessions,
        sessionsByKey: indexSessions(sessions),
        listed: listed.filter((row) => !changed.has(row.provider)),
      });
    } else {
      stateJournal.providers();
      useAppStore.setState({ providers });
    }
  });

  on("projects", (data) => {
    if (!Array.isArray(data)) return catchUpAfterUnreadable("projects");
    stateJournal.projects();
    useAppStore.setState({ projects: data as Project[] });
    retainEditorWorkspaces(data as Project[]);
  });

  on("session", (data, id) => {
    if (!record(data) || typeof data.key !== "string" || !data.key) return catchUpAfterUnreadable("session");
    if (predatesSwitch(id, providerOfSessionKey(data.key))) return;
    useAppStore.getState().upsertSession(data as unknown as Session);
  });

  on("remove", (data, id) => {
    if (typeof data !== "string") return catchUpAfterUnreadable("remove");
    if (predatesSwitch(id, providerOfSessionKey(data))) return;
    useAppStore.getState().removeSessionLocal(data);
  });

  on("progress", (data, id) => {
    if (!record(data) || typeof data.key !== "string" || !record(data.summary) || typeof data.summary.state !== "string") {
      return catchUpAfterUnreadable("progress");
    }
    if (predatesSwitch(id, providerOfSessionKey(data.key))) return;
    stateJournal.progressed(data.key);
    progressArrived(data.key, data.summary as unknown as ProgressSummary);
  });

  on("queue", (data) => {
    if (record(data) && typeof data.session === "string") emit(listeners.queue, data.session);
  });

  on("attention", () => {
    void useAppStore.getState().refreshAttention();
  });

  // The rest carry what a pane shows live. One that cannot be read is left
  // out: the pane's own gap handling and the next resync make up for it.
  on("text", (data) => {
    const event = data as StreamSnapshotPayload | null | undefined;
    if (event && event.key && event.id) emit(listeners.textSnapshot, event);
  });

  on("text-delta", (data) => {
    if (data !== undefined) emit(listeners.textDelta, data as StreamDeltaPayload);
  });

  on("reasoning-delta", (data) => {
    if (data !== undefined) emit(listeners.reasoningDelta, data as StreamDeltaPayload);
  });

  on("tool-update", (data) => {
    if (data !== undefined) emit(listeners.toolUpdate, data as LiveToolUpdate);
  });

  on("detail", (data) => {
    if (data !== undefined) emit(listeners.detail, data as SessionDetailNotice);
  });

  // The mark is kept with the conversation, so reading that again shows it.
  on("auto-answer", (data) => {
    if (record(data) && typeof data.session === "string") emit(listeners.detail, { key: data.session });
  });

  on("surface", (data) => {
    if (data !== undefined) emit(listeners.surface, data as { session: string; id: string });
  });

  on("session-asset", (data) => {
    if (data !== undefined) emit(listeners.sessionAsset, data as { key?: string; type?: string });
  });

  // Which panel changed is in the frame; the panels are read whole (store/scoped-surfaces.ts).
  on("scoped-surface", (data) => {
    if (!record(data) || typeof data.project !== "string" || !data.project) return;
    emit(listeners.scopedSurface, {
      id: typeof data.id === "string" ? data.id : "",
      scope: data.scope === "project" ? "project" : "workspace",
      project: data.project,
      workspace: typeof data.workspace === "string" ? data.workspace : "",
    });
  });

  on("surface-forms", () => emit(listeners.surfaceForms, undefined));

  on("workspace-changed", (data) => {
    const event = data as WorkspaceChangedEvent | null | undefined;
    if (event && event.workspace) emit(listeners.workspaceChanged, event);
  });

  on("mcp", (data) => {
    if (!record(data) || typeof data.provider !== "string" || !data.provider) return;
    emit(listeners.mcp, { provider: data.provider, server: typeof data.server === "string" ? data.server : "" });
  });

  // Which row changed is in the frame, and with shared-state-v2 a pin or a
  // cleared draft itself (shared-state.ts).
  on("budget-changed", (data) => {
    const { scope } = data as { scope?: string };
    if (typeof scope === "string") for (const fn of listeners.budget) fn(scope);
  });
  on("update-mode", () => { for (const fn of listeners.updateMode) fn(); });
  on("ui-guide", () => { for (const fn of listeners.guide) fn(); });
  on("shared", (data) => emit(listeners.shared, parseSharedChange(data)));

  on("boundary", (data) => {
    if (!record(data)) return;
    const { attention, refreshAttention } = useAppStore.getState();
    if (data.transfer === true || attention.some((item) => item.boundary && item.project === data.project)) {
      void refreshAttention();
    }
    emit(listeners.boundary, {
      project: typeof data.project === "string" ? data.project : undefined,
      session: typeof data.session === "string" ? data.session : undefined,
      provider: typeof data.provider === "string" ? data.provider : undefined,
    });
  });

  // The schedules whose target is gone changed: read them again, and so
  // does an open 예약 screen.
  on("schedules", () => {
    void useAppStore.getState().refreshScheduleNotices();
    emit(listeners.schedules, undefined);
  });

  on("command", (data) => {
    if (record(data) && typeof data.id === "string" && typeof data.workspace === "string") emit(listeners.commandRun, data as unknown as CommandRun);
  });
  on("commands", (data) => {
    if (record(data) && typeof data.project === "string") emit(listeners.commands, data.project);
  });
  on("flow", (data) => {
    if (record(data) && typeof data.workspace === "string") emit(listeners.flow, data.workspace);
  });
  on("presets", () => emit(listeners.presets, undefined));
  on("snippets", () => emit(listeners.snippets, undefined));
  on("github-hosts", (data) => {
    if (record(data) && typeof data.host === "string") emit(listeners.githubHosts, data.removed ? data.host : undefined);
  });
  on("pulls", (data) => {
    if (record(data) && record(data.repository) && Array.isArray(data.pulls)) emit(listeners.pulls, data as unknown as PullUpdate);
  });
  on("work", (data) => emit(listeners.work, record(data) && typeof data.project === "string" ? data.project : ""));

  es.onerror = () => {
    if (activeES !== es) return;
    // A Gateway 502 closes a native EventSource for good, and native retries
    // reuse the original URL: close it and let the supervisor retry.
    supervisor.fail();
  };
}

/**
 * Asks the Gateway to push the current live text of the watched sessions
 * again (it does so on every subscription update). Used to re-anchor a text
 * stream after a delta gap. Returns false when no stream can be updated.
 */
export function requestStreamSnapshot(): boolean {
  if (!activeES || activeES.readyState !== EventSource.OPEN || !activeClientId || subscriptionUpdate) return false;
  updateSubscription(activeES, true);
  return true;
}

export function disconnectEventStream() {
  supervisor.stop();
  watchedKeys = [];
}

/** How many things wait for the user: requests to answer and schedules whose target is gone. */
export function attentionCount(s: Pick<AppState, "attention" | "scheduleNotices"> & Partial<Pick<AppState, "transfers">>): number {
  return s.attention.length + s.scheduleNotices.length + (s.transfers?.length ?? 0);
}
