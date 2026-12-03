import { lazy, Suspense, useEffect, useLayoutEffect, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { MessageSquare, Terminal } from "lucide-react";
import type { ConversationEvents } from "./ConversationEvents";
import {
  api,
  running,
  sessionConnection,
  useStore,
  type Message,
} from "./state";

const LocalMarkdown = lazy(() =>
  import("./LocalMarkdown").then(({ LocalMarkdown }) => ({ default: LocalMarkdown })),
);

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
        return previous;
      }
      if (
        activeNow() &&
        previous.role === "assistant" &&
        previous.text.length > message.text.length &&
        previous.text.startsWith(message.text)
      )
        return previous;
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
            path + "?limit=60",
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
                path + "/" + encodeURIComponent(id),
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
        const query = new URLSearchParams({ limit: "60", cursor });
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
        state = { ...state, messages: upsertMessage(state.messages, message) };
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

type Anchor = { id?: string; within?: number };
const savedAnchors = new Map<string, Anchor>();

function readAnchor(session: string): Anchor {
  const saved = savedAnchors.get(session);
  if (saved) return saved;
  try {
    const value = JSON.parse(
      localStorage.getItem("ez.scroll:" + session) ?? "null",
    );
    if (value && typeof value.id === "string" && Number.isFinite(value.within))
      return value;
  } catch {
    // The view can still follow the bottom when storage is unavailable.
  }
  return {};
}

function saveAnchor(session: string, anchor: Anchor) {
  savedAnchors.set(session, anchor);
  try {
    if (anchor.id)
      localStorage.setItem("ez.scroll:" + session, JSON.stringify(anchor));
    else localStorage.removeItem("ez.scroll:" + session);
  } catch {
    // The in-memory anchor is still available on tab switches.
  }
}

export function ConversationHistory({
  messages,
  assistant,
  session,
}: {
  messages: Message[];
  assistant: string;
  session: string;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const initial = useRef(readAnchor(session));
  const initialized = useRef(false);
  const v = useVirtualizer({
    count: messages.length,
    getScrollElement: () => ref.current,
    estimateSize: () => 110,
    overscan: 5,
    getItemKey: (i) => messages[i].id,
    anchorTo: "end",
    followOnAppend: true,
    scrollEndThreshold: 120,
  });
  useLayoutEffect(() => {
    if (initialized.current || !messages.length) return;
    initialized.current = true;
    const index = messages.findIndex(
      (message) => message.id === initial.current.id,
    );
    if (index >= 0) {
      v.scrollToIndex(index, { align: "start" });
      if (initial.current.within) v.scrollBy(initial.current.within);
    } else {
      v.scrollToIndex(messages.length - 1, { align: "end" });
    }
  }, [messages, v]);

  return (
    <div
      className="history"
      ref={ref}
      onScroll={() => {
        const scroll = ref.current;
        if (!scroll || !initialized.current) return;
        if (
          scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight <
          120
        ) {
          saveAnchor(session, {});
          return;
        }
        const item = v
          .getVirtualItems()
          .find((item) => item.end > scroll.scrollTop);
        if (item)
          saveAnchor(session, {
            id: String(item.key),
            within: scroll.scrollTop - item.start,
          });
      }}
    >
      {messages.length === 0 ? (
        <div className="empty">
          <MessageSquare />
          <h3>대화를 시작하세요</h3>
          <p>아래에서 메시지를 보낼 수 있어요.</p>
        </div>
      ) : (
        <div style={{ height: v.getTotalSize(), position: "relative" }}>
          {v.getVirtualItems().map((item) => {
            const message = messages[item.index];
            return (
              <article
                key={message.id}
                ref={v.measureElement}
                data-index={item.index}
                style={{
                  position: "absolute",
                  width: "100%",
                  transform: `translateY(${item.start}px)`,
                }}
              >
                <div className={"avatar " + message.role}>
                  {message.role === "user" ? "나" : <Terminal size={16} />}
                </div>
                <div>
                  <strong>
                    {message.role === "user" ? "사용자" : assistant}
                  </strong>
                  {message.truncated && <p role="status">긴 답변의 앞부분을 표시합니다. 완료 후 전체 기록을 동기화합니다.</p>}
                  {message.unverified && <p role="status">실시간 연결이 끊긴 동안 일부 내용이 빠졌을 수 있습니다. 완료 후 기록을 확인합니다.</p>}
                  {message.role === "assistant" && message.text ? (
                    <Suspense fallback={<p>{message.text}</p>}>
                      <LocalMarkdown text={message.text} mode="conversation" />
                    </Suspense>
                  ) : <p>{message.text || "…"}</p>}
                </div>
              </article>
            );
          })}
        </div>
      )}
    </div>
  );
}
