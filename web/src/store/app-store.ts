import { create } from "zustand";
import { api, ApiError } from "../lib/api";
import { onUnauthorized } from "../lib/auth-events";
import { latestRequests } from "../lib/latest-request";
import { createStreamSupervisor, type StreamView } from "../lib/stream-supervisor";
import { editorBuffers } from "./editor-buffers";
import { unsettledAdds } from "./unsettled-queue";
import { forgetComposerMemory } from "./composer-memory";
import { noteSessionRemoved, sessionSurvival } from "./removed-sessions";
import { createStateJournal, mergeStateAnswer } from "./state-order";
import { dropSession as dropPendingPrompts, pruneSessions as prunePendingPrompts } from "./pending-prompts";
import type {
  AttentionItem,
  GeneratedSurfaceEntry,
  LiveToolUpdate,
  McpChangedEvent,
  Message,
  Project,
  Provider,
  Session,
  StateSnapshot,
} from "../lib/types";

export interface StreamDeltaPayload {
  key: string;
  providerEpoch?: string;
  id: string;
  offset: number;
  delta: string;
  truncated?: boolean;
  unverified?: boolean;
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
}

const SESSION_CACHE_LIMIT = 32;
const sessionDetailCache = new Map<string, CachedSessionDetail>();

export function getCachedSessionDetail(key: string): CachedSessionDetail | undefined {
  const hit = sessionDetailCache.get(key);
  if (!hit) return undefined;
  // Refresh LRU order
  sessionDetailCache.delete(key);
  sessionDetailCache.set(key, hit);
  return hit;
}

export function setCachedSessionDetail(key: string, patch: Partial<CachedSessionDetail>) {
  const prev = sessionDetailCache.get(key) ?? {
    messages: [],
    olderCursor: "",
    surfaces: [],
    plan: null,
    updatedAt: 0,
  };
  const next: CachedSessionDetail = { ...prev, ...patch, updatedAt: Date.now() };
  sessionDetailCache.delete(key);
  sessionDetailCache.set(key, next);
  if (sessionDetailCache.size > SESSION_CACHE_LIMIT) {
    const oldest = sessionDetailCache.keys().next().value;
    if (oldest) sessionDetailCache.delete(oldest);
  }
}

export function deleteCachedSessionDetail(key: string) {
  sessionDetailCache.delete(key);
}

type StreamListeners = {
  textSnapshot: Set<(e: StreamSnapshotPayload) => void>;
  textDelta: Set<(e: StreamDeltaPayload) => void>;
  reasoningDelta: Set<(e: StreamDeltaPayload) => void>;
  toolUpdate: Set<(e: LiveToolUpdate) => void>;
  detail: Set<(e: SessionDetailNotice) => void>;
  surface: Set<(e: { session: string; id: string }) => void>;
  workspaceChanged: Set<(e: WorkspaceChangedEvent) => void>;
  mcp: Set<(e: McpChangedEvent) => void>;
  resync: Set<() => void>;
};

const listeners: StreamListeners = {
  textSnapshot: new Set(),
  textDelta: new Set(),
  reasoningDelta: new Set(),
  toolUpdate: new Set(),
  detail: new Set(),
  surface: new Set(),
  workspaceChanged: new Set(),
  mcp: new Set(),
  resync: new Set(),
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
  onWorkspaceChanged(fn: (e: WorkspaceChangedEvent) => void) {
    listeners.workspaceChanged.add(fn);
    return () => { listeners.workspaceChanged.delete(fn); };
  },
  /** A Provider's MCP server changed its status or resources (global `mcp` event). */
  onMcp(fn: (e: McpChangedEvent) => void) {
    listeners.mcp.add(fn);
    return () => { listeners.mcp.delete(fn); };
  },
  onResync(fn: () => void) {
    listeners.resync.add(fn);
    return () => { listeners.resync.delete(fn); };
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

function normalizeSession(row: Session, prev?: Session): Session {
  // The Daemon leaves these out of a row when they are false or empty
  // (`omitempty`, `omitzero`), so a row that lacks one means it no longer
  // applies. Taking the previous row's value would keep a restored session in
  // the archive, or a retry and a compaction on screen after they ended.
  const {
    archived: _archived,
    readOnlyReview: _readOnly,
    variant: _variant,
    parentNative: _parent,
    retry: _retry,
    compaction: _compaction,
    ...rest
  } = prev ?? ({} as Session);
  return {
    ...rest,
    ...row,
    attention: row.attention ?? prev?.attention ?? { known: true, permissions: 0, questions: 0 },
  };
}

function indexSessions(sessions: Session[]): Record<string, Session> {
  const byKey: Record<string, Session> = {};
  for (const s of sessions) byKey[s.key] = normalizeSession(s);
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
  sessions: Session[];
  sessionsByKey: Record<string, Session>;
  attention: AttentionItem[];
  bootstrap: () => Promise<void>;
  refreshState: () => Promise<void>;
  refreshAttention: () => Promise<void>;
  applySnapshot: (snap: StateSnapshot) => void;
  upsertSession: (row: Session) => void;
  removeSessionLocal: (key: string) => void;
  setAuthState: (authState: AppState["authState"]) => void;
}

let activeES: EventSource | null = null;
let activeClientId = "";
let subscribedKeys: string[] = [];
let updatingSubscription: EventSource | null = null;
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
  attention: [],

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
      const sessionsByKey = { ...s.sessionsByKey, [row.key]: row };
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
        return { sessions: next, sessionsByKey };
      }
      const next = [row, ...s.sessions];
      next.sort(compareSessions);
      return { sessions: next, sessionsByKey };
    }),

  removeSessionLocal: (key) =>
    set((s) => {
      stateJournal.removed(key);
      deleteCachedSessionDetail(key);
      dropPendingPrompts(key);
      noteSessionRemoved(key);
      forgetComposerMemory(key);
      if (!(key in s.sessionsByKey)) return s;
      const sessionsByKey = { ...s.sessionsByKey };
      delete sessionsByKey[key];
      return {
        sessions: s.sessions.filter((x) => x.key !== key),
        sessionsByKey,
      };
    }),

  refreshState: async () => {
    await readState();
  },

  refreshAttention: async () => {
    // Called from the snapshot, a resync, an attention event and every reply:
    // an older answer that lands after a newer one was applied would bring an
    // answered request back, so it is dropped. An older answer that lands
    // while the newer read is still out (or after it failed) is still newer
    // than what the list shows, so it is applied.
    const request = attentionRequests.begin();
    try {
      const res = await api<{ items?: AttentionItem[] }>("/api/attention");
      if (request < attentionApplied) return;
      attentionApplied = request;
      set({ attention: res.items ?? [] });
      // Answer drafts are not pruned by this list. Right after a Daemon
      // restart it is empty until the Providers have reported, and the
      // request a half-typed answer belongs to comes back a moment later.
    } catch {
      // Ignore transient refresh failures; SSE will retry
    }
  },

  bootstrap: async () => {
    set({ bootstrapError: "" });
    try {
      await fetchState();
      set({ authState: "authenticated", bootstrapError: "" });
      void get().refreshAttention();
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

/** Applies a whole state: the stream's snapshot, or a read's answer already put in its place. */
function applyState(snap: StateSnapshot) {
  const get = useAppStore.getState;
  const sessions = Array.isArray(snap.sessions) ? snap.sessions.map((s) => normalizeSession(s)) : get().sessions;
  if (Array.isArray(snap.sessions)) {
    // A key missing from the snapshot is not proof of removal: a provider
    // whose list has not loaded has no rows. Pending bubbles and unsettled
    // queue adds hold the only copy of what the user sent, so they go only
    // when the session is provably gone (the rule ui-store prunes tabs by).
    const keys = sessions.map((s) => s.key);
    const providers = Array.isArray(snap.providers) ? snap.providers : get().providers;
    const survives = sessionSurvival(keys, providers.map((p) => p.id));
    prunePendingPrompts(survives);
    unsettledAdds.retainSessions([...keys, ...unsettledAdds.sessions().filter(survives)]);
  }
  if (Array.isArray(snap.projects)) retainEditorWorkspaces(snap.projects);
  useAppStore.setState({
    generation: (snap as StateSnapshot & { epoch?: string }).epoch ?? snap.generation ?? get().generation,
    projects: Array.isArray(snap.projects) ? snap.projects : get().projects,
    providers: Array.isArray(snap.providers) ? snap.providers : get().providers,
    features: Array.isArray(snap.features) ? snap.features : get().features,
    sessions,
    sessionsByKey: indexSessions(sessions),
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
  const state = mergeStateAnswer(answer, { sessions, providers, projects }, changes, compareSessions);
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

function notifyResyncListeners() {
  for (const fn of listeners.resync) fn();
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

export function connectEventStream(sessionKeys: string[]) {
  const unique = Array.from(new Set(sessionKeys.filter(Boolean))).slice(0, 2);
  const sig = unique.join("|");
  // Waiting out a backoff: the next attempt uses the latest keys.
  if (!activeES && supervisor.status === "reconnecting") {
    subscribedKeys = unique;
    return;
  }
  if (activeES && sig === subscribedKeys.join("|")) {
    return;
  }

  // Keep the existing EventSource alive and update watched session keys dynamically
  // via PUT /api/events/subscription (zero teardown, zero redundant snapshot storm).
  if (activeES && activeES.readyState === EventSource.OPEN && !updatingSubscription && activeClientId) {
    const stream = activeES;
    updatingSubscription = stream;
    subscribedKeys = unique;
    void api("/api/events/subscription", {
      method: "PUT",
      body: { clientId: activeClientId, sessions: unique },
    }).catch(() => {
      // Fallback to clean reconnect if daemon restarted or stream wasn't registered.
      if (activeES === stream) {
        closeStream();
        subscribedKeys = unique;
        supervisor.start();
      }
    }).finally(() => {
      if (updatingSubscription === stream) updatingSubscription = null;
    });
    return;
  }

  subscribedKeys = unique;
  supervisor.start();
}

function closeStream() {
  if (activeES) {
    activeES.close();
    activeES = null;
  }
  activeClientId = "";
  updatingSubscription = null;
  hasReceivedSnapshot = false;
}

// Creates the EventSource for `subscribedKeys`. Only the supervisor calls
// this, so there is never more than one stream.
function openStream() {
  closeStream();
  const unique = subscribedKeys;
  const sig = unique.join("|");
  activeClientId = generateStreamClientId();

  const params = new URLSearchParams({
    multiplex: "1",
    textDelta: "1",
    clientId: activeClientId,
  });
  for (const key of unique) {
    params.append("session", key);
  }
  const url = `/api/events?${params.toString()}`;
  const es = new EventSource(url);
  activeES = es;

  // Every frame proves the stream is alive; the first one after a loss
  // (applied first) makes open panes refetch what they missed.
  const on = (name: string, handle: (ev: MessageEvent) => void) => {
    es.addEventListener(name, (ev) => {
      if (activeES !== es) return;
      const resync = supervisor.received(name);
      handle(ev as MessageEvent);
      if (resync) notifyResyncListeners();
    });
  };

  es.onopen = () => {
    if (activeES !== es) return;
    // Native EventSource reconnects to its original URL after a Gateway outage.
    if (subscribedKeys.join("|") !== sig) {
      supervisor.start();
      notifyResyncListeners();
      return;
    }
    supervisor.opened();
  };

  on("heartbeat", () => {});

  on("snapshot", (ev) => {
    try {
      const snap = JSON.parse(ev.data) as StateSnapshot | null;
      if (snap && typeof snap === "object" && Array.isArray(snap.projects)) {
        useAppStore.getState().applySnapshot(snap);
        void useAppStore.getState().refreshAttention();
      }
      // On reconnects (after initial snapshot), notify open ChatPanes to reconcile canonical history.
      if (hasReceivedSnapshot) {
        notifyResyncListeners();
      }
      hasReceivedSnapshot = true;
    } catch { /* ignore malformed frame */ }
  });

  on("resync", (ev) => {
    try {
      const payload = JSON.parse(ev.data) as StateSnapshot | { key?: string; revision?: number } | null;
      // Backend emits `resync` with `data: null` (global resync) or `{ key, revision }`.
      if (payload && typeof payload === "object" && Array.isArray((payload as StateSnapshot).projects)) {
        useAppStore.getState().applySnapshot(payload as StateSnapshot);
      } else {
        void useAppStore.getState().refreshState();
      }
      void useAppStore.getState().refreshAttention();
      notifyResyncListeners();
    } catch {
      void useAppStore.getState().refreshState();
      void useAppStore.getState().refreshAttention();
      notifyResyncListeners();
    }
  });

  on("providers", (ev) => {
    try {
      const providers = JSON.parse(ev.data) as Provider[];
      if (Array.isArray(providers)) {
        stateJournal.providers();
        useAppStore.setState({ providers });
      }
    } catch { /* ignore */ }
  });

  on("projects", (ev) => {
    try {
      const projects = JSON.parse(ev.data) as Project[];
      if (Array.isArray(projects)) {
        stateJournal.projects();
        useAppStore.setState({ projects });
        retainEditorWorkspaces(projects);
      }
    } catch { /* ignore */ }
  });

  on("session", (ev) => {
    try {
      const row = JSON.parse(ev.data) as Session;
      if (row && row.key) {
        useAppStore.getState().upsertSession(row);
      }
    } catch { /* ignore */ }
  });

  on("remove", (ev) => {
    try {
      const key = JSON.parse(ev.data) as string;
      if (typeof key === "string") {
        useAppStore.getState().removeSessionLocal(key);
      }
    } catch { /* ignore */ }
  });

  on("attention", () => {
    void useAppStore.getState().refreshAttention();
  });

  on("text", (ev) => {
    try {
      const data = JSON.parse(ev.data) as StreamSnapshotPayload;
      if (data && data.key && data.id) {
        for (const fn of listeners.textSnapshot) fn(data);
      }
    } catch { /* ignore */ }
  });

  on("text-delta", (ev) => {
    try {
      const data = JSON.parse(ev.data) as StreamDeltaPayload;
      for (const fn of listeners.textDelta) fn(data);
    } catch { /* ignore */ }
  });

  on("reasoning-delta", (ev) => {
    try {
      const data = JSON.parse(ev.data) as StreamDeltaPayload;
      for (const fn of listeners.reasoningDelta) fn(data);
    } catch { /* ignore */ }
  });

  on("tool-update", (ev) => {
    try {
      const data = JSON.parse(ev.data) as LiveToolUpdate;
      for (const fn of listeners.toolUpdate) fn(data);
    } catch { /* ignore */ }
  });

  on("detail", (ev) => {
    try {
      const data = JSON.parse(ev.data) as SessionDetailNotice;
      for (const fn of listeners.detail) fn(data);
    } catch { /* ignore */ }
  });

  on("surface", (ev) => {
    try {
      const data = JSON.parse(ev.data) as { session: string; id: string };
      for (const fn of listeners.surface) fn(data);
    } catch { /* ignore */ }
  });

  on("workspace-changed", (ev) => {
    try {
      const data = JSON.parse(ev.data) as WorkspaceChangedEvent;
      if (data && data.workspace) {
        for (const fn of listeners.workspaceChanged) fn(data);
      }
    } catch { /* ignore */ }
  });

  on("mcp", (ev) => {
    try {
      const data = JSON.parse(ev.data) as McpChangedEvent | null;
      if (data && typeof data.provider === "string" && data.provider) {
        const event: McpChangedEvent = { provider: data.provider, server: typeof data.server === "string" ? data.server : "" };
        for (const fn of listeners.mcp) fn(event);
      }
    } catch { /* ignore */ }
  });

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
  if (!activeES || activeES.readyState !== EventSource.OPEN || !activeClientId || updatingSubscription) return false;
  const stream = activeES;
  updatingSubscription = stream;
  void api("/api/events/subscription", {
    method: "PUT",
    body: { clientId: activeClientId, sessions: subscribedKeys },
  })
    .catch(() => {
      if (activeES === stream) notifyResyncListeners();
    })
    .finally(() => {
      if (updatingSubscription === stream) updatingSubscription = null;
    });
  return true;
}

export function disconnectEventStream() {
  supervisor.stop();
  subscribedKeys = [];
}
