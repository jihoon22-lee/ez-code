import { useEffect, useRef, useState } from "react";
import type { ConversationEvents } from "./ConversationEvents";
import {
  api,
  running,
  sessionConnection,
  useStore,
  type Message,
} from "./state";

type Page = {
  messages: Message[];
  epoch: string;
  revision: number;
  older?: string;
  offline?: boolean;
};
type MessageResult = Pick<Page, "epoch" | "revision"> & { message: Message };

type HistoryState = {
  messages: Message[];
  native: Set<string>;
  older?: string;
  preceding: boolean;
  revision: number;
  loaded: boolean;
};

function blank(): HistoryState {
  return {
    messages: [],
    native: new Set(),
    preceding: false,
    revision: 0,
    loaded: false,
  };
}

const historyCache = new Map<string, HistoryState>();
function remember(scope: string, state: HistoryState) {
  historyCache.delete(scope);
  historyCache.set(scope, state);
  if (historyCache.size > 12) {
    const oldest = historyCache.keys().next().value;
    if (oldest) historyCache.delete(oldest);
  }
}

function upsertMessage(messages: Message[], next: Message) {
  const index = messages.findIndex((message) => message.id === next.id);
  if (index === -1) return [...messages, next];
  const updated = [...messages];
  updated[index] = next;
  return updated;
}

export function useConversationHistory(
  session: string,
  scope: string,
  epoch: string,
  active: boolean,
  events: ConversationEvents,
) {
  const [view, setView] = useState(() => ({
    scope,
    data: historyCache.get(scope) ?? blank(),
    error: "",
    loadingOlder: false,
  }));
  const controller = useRef<{ older: () => void; retry: () => void } | null>(
    null,
  );
  const wasActive = useRef(active);

  useEffect(() => {
    if (wasActive.current && !active) controller.current?.retry();
    wasActive.current = active;
  }, [active]);

  useEffect(() => {
    if (!scope) return;
    const abort = new AbortController();
    const alive = () =>
      !abort.signal.aborted &&
      sessionConnection(useStore.getState(), session) === scope;
    const activeNow = () =>
      running(
        useStore.getState().sessions.find((row) => row.key === session)
          ?.status ?? "",
      );
    const path = "/api/sessions/" + encodeURIComponent(session) + "/messages";
    const stamps = new Map<string, { sequence: number; revision?: number }>();
    let state = historyCache.get(scope) ?? blank();
    let error = "";
    let loadingOlder = false;
    let sequence = 0;
    let refreshHead = true;
    const detail = new Set<string>();
    let refreshing = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let workingCursor = "";
    let renderFrame = 0;
    let retryDelay = 0;

    const publish = () => {
      if (!alive()) return;
      remember(scope, state);
      setView({ scope, data: state, error, loadingOlder });
    };

    function preserveStream(
      message: Message,
      requested: number,
      revision: number,
      known: Map<string, Message>,
    ) {
      const live = stamps.get(message.id);
      const previous = known.get(message.id);
      if (!previous) return message;
      if (
        live &&
        (live.sequence > requested || (live.revision ?? 0) > revision)
      ) {
        // A replayed preview can land while the final Native read is in
        // progress. Read once more after the newer event before marking it final.
        if (live.sequence > requested && !activeNow()) refreshHead = true;
        return message.parts ? { ...previous, parts: message.parts } : previous;
      }
      if (
        activeNow() &&
        previous.role === "assistant" &&
        previous.text.length > message.text.length &&
        previous.text.startsWith(message.text)
      )
        return message.parts ? { ...previous, parts: message.parts } : previous;
      return message;
    }

    function head(page: Page, requested: number) {
      if (!page.messages.length && page.older && state.native.size) {
        // A V2 page can consist entirely of filtered Native messages.
        state = { ...state, revision: page.revision };
        return;
      }
      const incoming = new Set(page.messages.map((message) => message.id));
      const old = new Map(
        state.messages.map((message) => [message.id, message]),
      );
      const first = state.messages.findIndex(
        (message) => incoming.has(message.id) && state.native.has(message.id),
      );
      const continuing = first !== -1;
      const prefix = continuing
        ? state.messages
            .slice(0, first)
            .filter((message) => !incoming.has(message.id))
        : [];
      const liveSuffix = state.messages.filter((message) => {
        const live = stamps.get(message.id);
        return (
          !incoming.has(message.id) &&
          ((activeNow() &&
            !state.native.has(message.id) &&
            message.role === "assistant") ||
            (!!live &&
              (live.sequence > requested ||
                (live.revision ?? 0) > page.revision)))
        );
      });
      const combined = new Map<string, Message>();
      for (const message of [
        ...prefix,
        ...page.messages.map((item) =>
          preserveStream(item, requested, page.revision, old),
        ),
        ...liveSuffix,
      ]) {
        combined.set(message.id, message);
      }
      const preceding = continuing && (state.preceding || prefix.length > 0);
      state = {
        messages: [...combined.values()],
        native: new Set([
          ...prefix
            .filter((item) => state.native.has(item.id))
            .map((item) => item.id),
          ...incoming,
        ]),
        older: preceding ? state.older : page.older,
        preceding,
        revision: page.revision,
        loaded: true,
      };
      for (const id of stamps.keys()) if (!combined.has(id)) stamps.delete(id);
    }

    function schedule() {
      if (!alive() || refreshing || timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        void refresh();
      }, retryDelay || 85);
    }

    async function refresh() {
      if (!alive() || refreshing) return;
      refreshing = true;
      const loadHead = refreshHead;
      const ids = [...detail];
      refreshHead = false;
      detail.clear();
      const requested = sequence;
      try {
        if (loadHead) {
          const page = await api<Page>(
            path + "?limit=60&timeline=1",
            undefined,
            abort.signal,
          );
          if (
            !alive() ||
            page.epoch !== epoch ||
            page.offline ||
            page.revision < state.revision
          )
            return;
          head(page, requested);
        } else if (ids.length) {
          const settled = await Promise.allSettled(
            ids.map((id) =>
              api<MessageResult>(
                path + "/" + encodeURIComponent(id) + "?timeline=1",
                undefined,
                abort.signal,
              ),
            ),
          );
          if (!alive()) return;
          for (const [index, response] of settled.entries()) {
            const id = ids[index];
            if (response.status === "fulfilled") {
              const result = response.value;
              if (result.epoch === epoch && result.revision >= state.revision) {
                const known = new Map(
                  state.messages.map((message) => [message.id, message]),
                );
                const message = preserveStream(
                  result.message,
                  requested,
                  result.revision,
                  known,
                );
                state = {
                  ...state,
                  messages: upsertMessage(state.messages, message),
                  native: new Set(state.native).add(id),
                };
              }
            } else if (
              (response.reason as { status?: number }).status === 404
            ) {
              if ((stamps.get(id)?.sequence ?? 0) <= requested) {
                state = {
                  ...state,
                  messages: state.messages.filter(
                    (message) => message.id !== id,
                  ),
                  native: new Set(
                    [...state.native].filter((value) => value !== id),
                  ),
                };
                stamps.delete(id);
              }
            } else {
              refreshHead = true;
            }
          }
        }
        retryDelay = 0;
        error = "";
        publish();
      } catch (reason) {
        if (alive()) {
          const status = (reason as { status?: number }).status;
          if (!status || status >= 500) {
            refreshHead = true;
            retryDelay = Math.min(8000, retryDelay ? retryDelay * 2 : 500);
          }
          error =
            reason instanceof Error
              ? reason.message
              : "대화를 불러오지 못했습니다.";
          publish();
        }
      } finally {
        refreshing = false;
        if (refreshHead || detail.size) schedule();
      }
    }

    function retry() {
      refreshHead = true;
      schedule();
    }

    async function older() {
      const cursor = state.older;
      if (!cursor || workingCursor || !alive()) return;
      workingCursor = cursor;
      loadingOlder = true;
      error = "";
      publish();
      try {
        const query = new URLSearchParams({ limit: "60", timeline: "1", cursor });
        const page = await api<Page>(
          path + "?" + query,
          undefined,
          abort.signal,
        );
        if (
          !alive() ||
          state.older !== cursor ||
          page.epoch !== epoch ||
          page.offline
        )
          return;
        const known = new Set(state.messages.map((message) => message.id));
        state = {
          ...state,
          messages: [
            ...page.messages.filter((message) => !known.has(message.id)),
            ...state.messages,
          ],
          native: new Set([
            ...state.native,
            ...page.messages.map((message) => message.id),
          ]),
          older: page.older,
          preceding: true,
        };
      } catch (reason) {
        if (!alive()) return;
        if ((reason as { status?: number }).status === 409) {
          state = blank();
          retry();
        } else {
          error =
            reason instanceof Error
              ? reason.message
              : "이전 대화를 불러오지 못했습니다.";
        }
      } finally {
        workingCursor = "";
        loadingOlder = false;
        publish();
      }
    }

    controller.current = { older: () => void older(), retry };
    const unsubscribe = events.subscribe({
      session,
      epoch,
      resync: retry,
      detail: (messageID) => {
        if (!alive()) return;
        if (!messageID || !state.native.has(messageID) || detail.size >= 12) {
          retry();
        } else {
          detail.add(messageID);
          schedule();
        }
      },
      text: (message, revision) => {
        if (!alive()) return;
        if (revision !== undefined && (
          revision < state.revision ||
          (revision === state.revision && !activeNow() && state.native.has(message.id))
        )) return;
        stamps.set(message.id, { sequence: ++sequence, revision });
        const previous = state.messages.find((item) => item.id === message.id);
        state = { ...state, messages: upsertMessage(state.messages, previous?.parts ? { ...message, parts: previous.parts } : message) };
        if (!renderFrame) renderFrame = requestAnimationFrame(() => {
          renderFrame = 0;
          publish();
        });
      },
    });
    publish();
    schedule();
    return () => {
      abort.abort();
      unsubscribe();
      cancelAnimationFrame(renderFrame);
      clearTimeout(timer);
      controller.current = null;
    };
  }, [session, scope, epoch, events]);

  return {
    ...(view.scope === scope && scope
      ? view
      : { data: blank(), error: "", loadingOlder: false }),
    loadOlder: () => controller.current?.older(),
    retry: () => controller.current?.retry(),
  };
}
