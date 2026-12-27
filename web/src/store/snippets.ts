import { useCallback, useSyncExternalStore } from "react";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { fetchSnippets, type PromptSnippet } from "../lib/snippets";
import { streamBus } from "./app-store";

const ALL = "all";
const snippets = createKeyedQuery<PromptSnippet[]>((_, signal) => fetchSnippets(signal));

streamBus.onSnippets(() => snippets.invalidate(ALL));
streamBus.onResync(() => snippets.invalidateAll());

export const reloadSnippets = () => snippets.reload(ALL);

export function useSnippets(): QueryState<PromptSnippet[]> {
  const subscribe = useCallback((listener: () => void) => snippets.subscribe(ALL, listener), []);
  const get = () => snippets.get(ALL);
  return useSyncExternalStore(subscribe, get, get);
}
