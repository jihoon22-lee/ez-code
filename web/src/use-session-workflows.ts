import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "./state";
import { boundedJSON } from "./bounded-json";
import { workflowList, type Workflow } from "./workflow-contract";
import type { ConversationEvents } from "./ConversationEvents";
export function useWorkflows(events: ConversationEvents, session?: string) {
  const [items, update] = useState<Workflow[]>();
  const [error, setError] = useState("");
  const refresh = useRef<() => void>(() => {});
  useEffect(() => {
    let timeout: ReturnType<typeof setTimeout>;
    let active: AbortController | undefined;
    const load = () => {
      clearTimeout(timeout);
      active?.abort();
      if (document.hidden) return;
      const request = new AbortController();
      active = request;
      const query = session ? "?" + new URLSearchParams({ session }) : "";
      void api("/api/workflows" + query, undefined, request.signal)
        .then((result) => {
          if (request.signal.aborted) return;
          const { workflows } = workflowList.parse(boundedJSON(result));
          const scoped = session
            ? workflows.filter(
                (workflow) =>
                  workflow.source.session === session ||
                  workflow.tasks.some((task) => task.session === session),
              )
            : workflows;
          update((previous) =>
            previous &&
            previous.length === scoped.length &&
            scoped.every(
              (w, i) => JSON.stringify(w) === JSON.stringify(previous[i]),
            )
              ? previous
              : scoped,
          );
          setError("");
        })
        .catch(() => {
          if (!request.signal.aborted)
            setError("위임 상태를 확인할 수 없습니다.");
        })
        .finally(() => {
          if (!request.signal.aborted) timeout = setTimeout(load, 12000);
        });
    };
    refresh.current = load;
    load();
    const kinds = ["open", "summary:snapshot", "summary:resync"];
    kinds.forEach((kind) => events.addEventListener(kind, load));
    const workflowChanged = (event: Event) => {
      if (!session) {
        load();
        return;
      }
      try {
        const row = JSON.parse((event as MessageEvent).data);
        if (row.source === session || row.session === session) load();
      } catch {
        // A later snapshot or refresh will reconcile invalidations.
      }
    };
    events.addEventListener("summary:workflow", workflowChanged);
    document.addEventListener("visibilitychange", load);
    return () => {
      document.removeEventListener("visibilitychange", load);
      kinds.forEach((kind) => events.removeEventListener(kind, load));
      events.removeEventListener("summary:workflow", workflowChanged);
      refresh.current = () => {};
      clearTimeout(timeout);
      active?.abort();
    };
  }, [events, session]);
  return { items, error, refresh: useCallback(() => refresh.current(), []) };
}

export type WorkflowData = ReturnType<typeof useWorkflows>;
