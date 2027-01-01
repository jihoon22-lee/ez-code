import { useCallback, useState, useSyncExternalStore } from "react";
import { api, ApiError, assertSessionStore } from "../lib/api";
import { createKeyedQuery } from "../lib/keyed-query";
import { streamBus, useAppStore } from "./app-store";
import { sessionScope, storedSession } from "./session-storage";
import { toast } from "./toast-store";

interface GuideState {
  enabled: boolean;
  sessions: Record<string, boolean>;
}

function validGuide(res: GuideState): boolean {
  return typeof res?.enabled === "boolean" && !!res.sessions && typeof res.sessions === "object" &&
    !Array.isArray(res.sessions) && Object.values(res.sessions).every((v) => typeof v === "boolean");
}

const guides = createKeyedQuery<GuideState>(async (_, signal) => {
  const value = await api<GuideState>("/api/ui-guide", { signal });
  if (!validGuide(value)) throw new Error("가이드 상태를 확인하지 못했습니다.");
  return value;
});
streamBus.onGuideChange(() => guides.invalidateAll());
streamBus.onResync(() => guides.invalidateAll());

// All controls show the last confirmed state of this Daemon, including
// changes made in another browser. A failed write never flips a local bit.
export function useUIGuide(session = "", visible = true) {
  const supported = useAppStore((s) => s.features.includes("a2ui-rich-v2"));
  const generation = useAppStore((s) => s.generation);
  const key = supported && visible ? generation : "";
  const owner = sessionScope(session);
  const stored = storedSession(session, owner);
  const subscribe = useCallback((fn: () => void) => guides.subscribe(key, fn), [key]);
  const get = () => guides.get(key);
  const { data, error, loading } = useSyncExternalStore(subscribe, get, get);
  const enabled = data?.sessions[stored] ?? data?.enabled ?? false;
  const [saving, setSaving] = useState(false);
  const busy = saving || loading;
  const ready = !!data && !error;
  const retry = () => void guides.reload(key);

  async function set(next: boolean) {
    if (!ready || busy || !key) return;
    setSaving(true);
    try {
      if (session) assertSessionStore(session, owner);
      const result = await api<GuideState>("/api/ui-guide", {
        method: "PUT",
        ...(session ? { sessionStore: owner } : {}),
        body: { enabled: next, ...(session ? { sessionKey: session } : {}) },
      });
      if (session) assertSessionStore(session, owner);
      if (!validGuide(result) || (session ? result.sessions[stored] : result.enabled) !== next) {
        throw new Error("가이드 상태를 확인하지 못했습니다.");
      }
      await guides.reload(key);
      if (useAppStore.getState().generation !== key) return;
      const state = guides.get(key);
      if (state.error || !state.data || (session ? state.data.sessions[stored] : state.data.enabled) !== next) {
        toast("A2UI 카드 설정이 반영됐는지 다시 확인하세요.", "error");
        return;
      }
      toast(`${session ? "이 세션의 " : "기본값으로 "}A2UI 카드를 ${next ? "켰습니다" : "껐습니다"}`, "success");
    } catch (err) {
      // A network error may have lost just the response.
      await guides.reload(key);
      toast("A2UI 카드 설정을 바꿨는지 확인하지 못했습니다", "error", err instanceof ApiError ? err.message : "Daemon 상태를 다시 확인하세요.");
    } finally {
      setSaving(false);
    }
  }

  return { enabled, set, retry, busy, ready, supported, failed: Boolean(error) };
}
