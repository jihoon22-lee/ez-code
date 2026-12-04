import { useCallback, useEffect, useRef, useState } from "react";
import { z } from "zod";
import { api } from "./state";
import { boundedJSON } from "./bounded-json";
import type { ConversationEvents } from "./ConversationEvents";
const id = z.string().min(1).max(240);
export const generatedEntry = z
  .object({
    id,
    session: id,
    message: id,
    call: z.string().max(240).optional(),
    kind: z.enum(["table", "review", "form", "panel"]),
    title: z.string().min(1).max(240),
    fallback: z.string().min(1).max(4096),
    created: z.number(),
    state: z.enum(["ready", "pending", "retired"]),
    messages: z.unknown(),
    version: z.string().min(1).max(240).optional(),
  })
  .strict();
export type GeneratedEntry = z.infer<typeof generatedEntry>;
const wait = 20_000;

export function useRefresh(
  scope: string,
  load: (signal: AbortSignal) => Promise<void>,
  events?: ConversationEvents,
  key?: string,
) {
  const [error, setError] = useState("");
  const retry = useRef<() => void>(() => {});
  useEffect(() => {
    let request: AbortController | undefined;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = () => {
      clearTimeout(timer);
      request?.abort();
      if (document.hidden || !scope) return;
      const controller = new AbortController();
      request = controller;
      void load(controller.signal)
        .then(
          () => {
            if (!controller.signal.aborted) setError("");
          },
          () => {
            if (!controller.signal.aborted)
              setError("화면을 불러오지 못했습니다.");
          },
        )
        .finally(() => {
          if (!controller.signal.aborted) timer = setTimeout(refresh, wait);
        });
    };
    const onSurface = (event: Event) => {
      if ((event as CustomEvent<string>).detail === key) refresh();
    };
    retry.current = refresh;
    refresh();
    document.addEventListener("visibilitychange", refresh);
    events?.addEventListener("open", refresh);
    events?.addEventListener("summary:snapshot", refresh);
    events?.addEventListener("summary:resync", refresh);
    events?.addEventListener("scoped:surface", onSurface);
    return () => {
      clearTimeout(timer);
      request?.abort();
      retry.current = () => {};
      document.removeEventListener("visibilitychange", refresh);
      events?.removeEventListener("open", refresh);
      events?.removeEventListener("summary:snapshot", refresh);
      events?.removeEventListener("summary:resync", refresh);
      events?.removeEventListener("scoped:surface", onSurface);
    };
  }, [scope, load, events, key]);
  return { error, refresh: useCallback(() => retry.current(), []) };
}

export function useGeneratedEntries({
  session,
  scope,
  events,
}: {
  session: string;
  scope: string;
  events: ConversationEvents;
}) {
  const [entries, setEntries] = useState<z.infer<typeof generatedEntry>[]>();
  const base = "/api/sessions/" + encodeURIComponent(session) + "/surfaces";
  const load = useCallback(
    async (signal: AbortSignal) => {
      const response = await api<{ surfaces?: unknown }>(
        base,
        undefined,
        signal,
      );
      if (!Array.isArray(response?.surfaces) || response.surfaces.length > 128)
        throw Error("화면 목록이 올바르지 않습니다.");
      const result = z
        .object({ surfaces: z.array(z.unknown()).max(128) })
        .strict()
        .parse(response);
      const entries = new Map<string, GeneratedEntry>();
      for (const input of result.surfaces) {
        const parsed = generatedEntry.safeParse(input);
        if (!parsed.success || parsed.data.session !== session) continue;
        const entry = parsed.data;
        // Bound model data before comparing cached entries as well as before rendering.
        try {
          boundedJSON(entry.messages, { values: 4096, depth: 12 });
        } catch {
          entry.messages = null;
        }
        entries.set(entry.id, entry);
      }
      if (!signal.aborted)
        setEntries((before) => {
          const old = new Map(before?.map((item) => [item.id, item]));
          return [...entries.values()].map((entry) => {
            const previous = old.get(entry.id);
            return previous &&
              JSON.stringify(previous) === JSON.stringify(entry)
              ? previous
              : entry;
          });
        });
    },
    [base, session],
  );
  const { error, refresh } = useRefresh(scope, load, events, session);
  return { entries, refresh, error, base };
}

export type SessionSurfaces = ReturnType<typeof useGeneratedEntries>;
