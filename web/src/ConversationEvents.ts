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

  start() {
    this.started = true;
    this.schedule();
  }

  stop() {
    this.started = false;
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

    const query = new URLSearchParams({ multiplex: "1" });
    for (const [session] of owners) query.append("session", session);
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
    source.addEventListener("text", (event) => {
      if (!current()) return;
      const { key, providerEpoch, id, role, text } = JSON.parse(
        event.data,
      ) as DetailPayload & Message;
      for (const interest of this.interests) {
        if (interest.session === key && interest.epoch === providerEpoch)
          interest.text({ id, role, text }, revisionOf(event.lastEventId));
      }
    });
  }
}
