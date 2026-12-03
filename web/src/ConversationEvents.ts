import { StreamText, type TextDelta } from "./stream-text";
import type { Message } from "./state";

const summaries = [
  "snapshot",
  "projects",
  "providers",
  "session",
  "remove",
  "execution",
  "attention",
  "workflow",
  "resync",
];

type Interest = {
  session: string;
  epoch: string;
  resync: () => void;
  detail: (id?: string) => void;
  text: (message: Message, revision?: number) => void;
};

type DetailPayload = {
  key: string;
  providerEpoch: string;
  messageID?: string;
};

function revisionOf(cursor: string) {
  const divider = cursor.lastIndexOf(":");
  if (divider === -1 || divider === cursor.length - 1) return;
  const revision = Number(cursor.slice(divider + 1));
  if (Number.isSafeInteger(revision) && revision >= 0) return revision;
}

export class ConversationEvents extends EventTarget {
  private interests = new Set<Interest>();
  private source?: EventSource;
  private signature = "";
  private started = false;
  private queued = false;
  private gapTimer?: ReturnType<typeof setTimeout>;

  start() {
    this.started = true;
    this.schedule();
  }

  stop() {
    this.started = false;
    clearTimeout(this.gapTimer);
    this.source?.close();
    this.source = undefined;
    this.signature = "";
  }

  subscribe(interest: Interest) {
    this.interests.add(interest);
    this.schedule();
    return () => {
      this.interests.delete(interest);
      this.schedule();
    };
  }

  private schedule() {
    if (!this.started || this.queued) return;
    this.queued = true;
    queueMicrotask(() => {
      this.queued = false;
      if (this.started) this.connect();
    });
  }

  private connect() {
    const owners = [
      ...new Map(
        [...this.interests].map(({ session, epoch }) => [session, epoch]),
      ),
    ].sort(([a], [b]) => a.localeCompare(b));
    const signature = JSON.stringify(owners);
    if (this.source && signature === this.signature) return;
    this.source?.close();
    clearTimeout(this.gapTimer);

    const query = new URLSearchParams({ multiplex: "1" });
    for (const [session] of owners) query.append("session", session);
    if (owners.length) query.set("textDelta", "1");
    const source = new EventSource("/api/events?" + query);
    this.source = source;
    this.signature = signature;
    const current = () => this.source === source;
    const resetPanels = () => {
      for (const interest of this.interests) interest.resync();
    };

    source.onopen = () => {
      if (!current()) return;
      this.dispatchEvent(new Event("open"));
      resetPanels();
    };
    source.onerror = () => {
      if (current()) this.dispatchEvent(new Event("error"));
    };
    for (const type of summaries) {
      source.addEventListener(type, (event) => {
        if (!current()) return;
        this.dispatchEvent(
          new MessageEvent("summary:" + type, {
            data: event.data,
            lastEventId: event.lastEventId,
          }),
        );
        if (type === "snapshot" || type === "resync") resetPanels();
      });
    }
    source.addEventListener("surface", (event) => {
      if (!current()) return;
      try {
        const { key, providerEpoch } = JSON.parse(event.data) as DetailPayload;
        if ([...this.interests].some((interest) => interest.session === key && interest.epoch === providerEpoch)) {
          this.dispatchEvent(new CustomEvent("scoped:surface", { detail: key }));
        }
      } catch {
        // The next snapshot or reconnect will reconcile visible panels.
      }
    });
    source.addEventListener("detail", (event) => {
      if (!current()) return;
      const { key, providerEpoch, messageID } = JSON.parse(
        event.data,
      ) as DetailPayload;
      for (const interest of this.interests) {
        if (interest.session === key && interest.epoch === providerEpoch)
          interest.detail(messageID);
      }
    });
    const streams = new Map<string, StreamText>();
    const gaps = new Set<string>();
    const scoped = (key: string, epoch: string) => [...this.interests].filter(
      (interest) => interest.session === key && interest.epoch === epoch,
    );
    const stream = (key: string) => {
      let value = streams.get(key);
      if (!value) streams.set(key, value = new StreamText());
      return value;
    };
    source.addEventListener("text", (event) => {
      if (!current()) return;
      const { key, providerEpoch, id, role, text, truncated, unverified } = JSON.parse(event.data) as DetailPayload & Message;
      const listeners = scoped(key, providerEpoch);
      if (!listeners.length) return;
      const message = { id, role, text, truncated, unverified };
      stream(key).reset(message);
      gaps.delete(key);
      for (const interest of listeners) interest.text(message, revisionOf(event.lastEventId));
    });
    source.addEventListener("text-delta", (event) => {
      if (!current()) return;
      const update = JSON.parse(event.data) as DetailPayload & TextDelta;
      const listeners = scoped(update.key, update.providerEpoch);
      if (!listeners.length || gaps.has(update.key)) return;
      const message = stream(update.key).append(update);
      if (message === "gap") {
        gaps.add(update.key);
        clearTimeout(this.gapTimer);
        // An automatic reconnect can send replay then a full anchor in the
        // same batch. If no anchor arrives, a fresh subscription requests one.
        this.gapTimer = setTimeout(() => {
          if (current() && gaps.size) {
            this.signature = "";
            this.schedule();
          }
        }, 100);
      } else if (message) {
        for (const interest of listeners) interest.text(message, revisionOf(event.lastEventId));
      }
    });
  }
}
