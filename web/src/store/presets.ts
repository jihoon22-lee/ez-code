import { useCallback, useSyncExternalStore } from "react";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { fetchPresets, type AgentPreset } from "../lib/presets";
import { streamBus } from "./app-store";

/** They belong to the app, not to a Project: one list. */
const ALL = "all";
const presets = createKeyedQuery<AgentPreset[]>((_, signal) => fetchPresets(signal));

streamBus.onPresets(() => presets.invalidate(ALL));
streamBus.onResync(() => presets.invalidateAll());

export const reloadPresets = () => presets.reload(ALL);

export function usePresets(): QueryState<AgentPreset[]> {
  const subscribe = useCallback((listener: () => void) => presets.subscribe(ALL, listener), []);
  const get = () => presets.get(ALL);
  return useSyncExternalStore(subscribe, get, get);
}
