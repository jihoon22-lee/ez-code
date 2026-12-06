import { create } from "zustand";
import { api, ApiError } from "../lib/api";
import type {
  AttentionItem,
  LiveToolUpdate,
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
  role?: "assistant" | "user" | "event" | "workflow";
  text: string;
  truncated?: boolean;
  unverified?: boolean;
}

export interface SessionDetailNotice {
  key: string;
  messageID?: string;
  providerEpoch?: string;
}

type StreamListeners = {
  textSnapshot: Set<(e: StreamSnapshotPayload) => void>;
  textDelta: Set<(e: StreamDeltaPayload) => void>;
  reasoningDelta: Set<(e: StreamDeltaPayload) => void>;
  toolUpdate: Set<(e: LiveToolUpdate) => void>;
  detail: Set<(e: SessionDetailNotice) => void>;
  surface: Set<(e: { session: string; id: string }) => void>;
  workflow: Set<() => void>;
  resync: Set<() => void>;
};

const listeners: StreamListeners = {
  textSnapshot: new Set(),
  textDelta: new Set(),
  reasoningDelta: new Set(),
  toolUpdate: new Set(),
  detail: new Set(),
  surface: new Set(),
  workflow: new Set(),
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
  onWorkflow(fn: () => void) {
    listeners.workflow.add(fn);
    return () => { listeners.workflow.delete(fn); };
  },
  onResync(fn: () => void) {
    listeners.resync.add(fn);
    return () => { listeners.resync.delete(fn); };
  },
};

interface AppState {
  authState: "checking" | "unauthenticated" | "authenticated";
  bootstrapError: string;
  connected: boolean;
  generation: string;
  cloneRoot: string;
  projects: Project[];
  providers: Provider[];
  sessions: Session[];
  attention: AttentionItem[];
  attentionRevision: number;
  bootstrap: () => Promise<void>;
  refreshAttention: () => Promise<void>;
  applySnapshot: (snap: StateSnapshot) => void;
  setConnected: (connected: boolean) => void;
  setAuthState: (authState: AppState["authState"]) => void;
}

let activeES: EventSource | null = null;
let subscribedKeysSig = "";
let reconnectTimer: number | null = null;

export const useAppStore = create<AppState>((set, get) => ({
  authState: "checking",
  bootstrapError: "",
  connected: false,
  generation: "",
  cloneRoot: "",
  projects: [],
  providers: [],
  sessions: [],
  attention: [],
  attentionRevision: 0,

  setConnected: (connected) => set({ connected }),
  setAuthState: (authState) => set({ authState }),

  applySnapshot: (snap) =>
    set({
      generation: (snap as StateSnapshot & { epoch?: string }).epoch ?? snap.generation ?? "",
      cloneRoot: snap.cloneRoot ?? "",
      projects: snap.projects ?? [],
      providers: snap.providers ?? [],
      sessions: snap.sessions ?? [],
      connected: true,
    }),

  refreshAttention: async () => {
    try {
      const res = await api<{ items?: AttentionItem[]; revision?: number }>("/api/attention");
      set({
        attention: res.items ?? [],
        attentionRevision: res.revision ?? get().attentionRevision + 1,
      });
    } catch {
      // Ignore transient refresh failures; SSE will retry
    }
  },

  bootstrap: async () => {
    set({ bootstrapError: "" });
    try {
      const snap = await api<StateSnapshot>("/api/state");
      get().applySnapshot(snap);
      set({ authState: "authenticated", bootstrapError: "" });
      void get().refreshAttention();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        set({ authState: "unauthenticated", connected: false, bootstrapError: "" });
      } else {
        set({
          connected: false,
          bootstrapError: err instanceof ApiError ? err.message : "서버에 연결할 수 없습니다. Daemon·Gateway 상태를 확인하세요.",
        });
      }
    }
  },
}));

export function connectEventStream(sessionKeys: string[]) {
  const unique = Array.from(new Set(sessionKeys.filter(Boolean))).slice(0, 2);
  const sig = unique.join("|");
  if (activeES && sig === subscribedKeysSig) {
    return;
  }
  disconnectEventStream();
  subscribedKeysSig = sig;

  const params = new URLSearchParams({ multiplex: "1", textDelta: "1" });
  for (const key of unique) {
    params.append("session", key);
  }
  const url = `/api/events?${params.toString()}`;
  const es = new EventSource(url);
  activeES = es;

  es.onopen = () => {
    useAppStore.getState().setConnected(true);
  };

  es.addEventListener("snapshot", (ev) => {
    try {
      const snap = JSON.parse((ev as MessageEvent).data) as StateSnapshot;
      useAppStore.getState().applySnapshot(snap);
      void useAppStore.getState().refreshAttention();
    } catch { /* ignore malformed frame */ }
  });

  es.addEventListener("resync", (ev) => {
    try {
      const snap = JSON.parse((ev as MessageEvent).data) as StateSnapshot;
      useAppStore.getState().applySnapshot(snap);
      void useAppStore.getState().refreshAttention();
      for (const fn of listeners.resync) fn();
    } catch { /* ignore malformed frame */ }
  });

  es.addEventListener("providers", (ev) => {
    try {
      const providers = JSON.parse((ev as MessageEvent).data) as Provider[];
      useAppStore.setState({ providers });
    } catch { /* ignore */ }
  });

  es.addEventListener("projects", (ev) => {
    try {
      const projects = JSON.parse((ev as MessageEvent).data) as Project[];
      useAppStore.setState({ projects });
    } catch { /* ignore */ }
  });

  es.addEventListener("session", (ev) => {
    try {
      const row = JSON.parse((ev as MessageEvent).data) as Session;
      useAppStore.setState((s) => {
        const idx = s.sessions.findIndex((x) => x.key === row.key);
        const next = idx >= 0
          ? s.sessions.map((x, i) => (i === idx ? row : x))
          : [row, ...s.sessions];
        next.sort((a, b) => (b.updated ?? 0) - (a.updated ?? 0) || a.key.localeCompare(b.key));
        return { sessions: next };
      });
    } catch { /* ignore */ }
  });

  es.addEventListener("remove", (ev) => {
    try {
      const key = JSON.parse((ev as MessageEvent).data) as string;
      useAppStore.setState((s) => ({
        sessions: s.sessions.filter((x) => x.key !== key),
      }));
    } catch { /* ignore */ }
  });

  es.addEventListener("attention", () => {
    void useAppStore.getState().refreshAttention();
  });

  es.addEventListener("text", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as StreamSnapshotPayload;
      if (data && data.key && data.id) {
        for (const fn of listeners.textSnapshot) fn(data);
      }
    } catch { /* ignore */ }
  });

  es.addEventListener("text-delta", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as StreamDeltaPayload;
      for (const fn of listeners.textDelta) fn(data);
    } catch { /* ignore */ }
  });

  es.addEventListener("reasoning-delta", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as StreamDeltaPayload;
      for (const fn of listeners.reasoningDelta) fn(data);
    } catch { /* ignore */ }
  });

  es.addEventListener("tool-update", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as LiveToolUpdate;
      for (const fn of listeners.toolUpdate) fn(data);
    } catch { /* ignore */ }
  });

  es.addEventListener("detail", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as SessionDetailNotice;
      for (const fn of listeners.detail) fn(data);
    } catch { /* ignore */ }
  });

  es.addEventListener("surface", (ev) => {
    try {
      const data = JSON.parse((ev as MessageEvent).data) as { session: string; id: string };
      for (const fn of listeners.surface) fn(data);
    } catch { /* ignore */ }
  });

  es.addEventListener("workflow", () => {
    for (const fn of listeners.workflow) fn();
  });

  es.onerror = () => {
    useAppStore.getState().setConnected(false);
    if (reconnectTimer !== null) return;
    reconnectTimer = window.setTimeout(async () => {
      reconnectTimer = null;
      try {
        await api("/api/state");
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          disconnectEventStream();
          useAppStore.getState().setAuthState("unauthenticated");
        }
      }
    }, 3000);
  };
}

export function disconnectEventStream() {
  if (reconnectTimer !== null) {
    window.clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  if (activeES) {
    activeES.close();
    activeES = null;
  }
  subscribedKeysSig = "";
}
