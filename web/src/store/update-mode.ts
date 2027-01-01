import { useCallback, useSyncExternalStore } from "react";
import { api } from "../lib/api";
import { createKeyedQuery } from "../lib/keyed-query";
import { streamBus, useAppStore } from "./app-store";

const MODES = ["open", "paused", "draining", "switching", "unavailable"] as const;
export type UpdateMode = (typeof MODES)[number];

export const UPDATE_MODE_TEXT = {
  open: "새 실행을 받고 있습니다.",
  paused: "새 실행을 받지 않습니다. 자동으로 업데이트되지 않습니다.",
  draining: "버전을 교체하려고 실행 중인 세션이 끝나기를 기다립니다.",
  switching: "버전을 교체하고 있습니다. 완료될 때까지 기다려 주세요.",
  unavailable: "새 실행을 받을 수 있는지 확인하지 못했습니다.",
};

// A change can come from another browser or the local release command.
// Never send a release token to a browser. Read only the admission state.
const modes = createKeyedQuery<UpdateMode>(async (_, signal) => {
  const { mode } = await api<{ mode: UpdateMode }>("/api/system/updates/state", { signal });
  if (!MODES.includes(mode)) throw new Error(UPDATE_MODE_TEXT.unavailable);
  return mode;
}, 0);
streamBus.onUpdateMode(() => modes.invalidateAll());
streamBus.onResync(() => modes.invalidateAll());

export function useUpdateMode() {
  const owner = useAppStore((s) => s.features.includes("update-mode-v1") ? s.generation : "");
  const subscribe = useCallback((notify: () => void) => modes.subscribe(owner, notify), [owner]);
  const get = () => modes.get(owner);
  const { data, loading, error } = useSyncExternalStore(subscribe, get, get);
  return {
    mode: error ? "unavailable" as const : data,
    supported: !!owner,
    loading,
    refresh: () => modes.reload(owner),
  };
}
