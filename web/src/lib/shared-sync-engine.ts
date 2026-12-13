// Runs the rules of shared-sync.ts for one browser: reads the Daemon's copy
// of the pins and drafts, takes over what changed elsewhere, and sends what
// was edited here. Storage, the network and the values themselves come in as
// dependencies, so two browsers and a Daemon can be stood up in a test.
import { ApiError } from "./api";
import { transient } from "./retrying-read";
import {
  noteEdit,
  noteOfferDeclined,
  noteUploaded,
  parseBook,
  planSync,
  type SharedRow,
  type SyncBook,
} from "./shared-sync";

export type SharedKind = "drafts" | "pins";

/** The Daemon's copy, as GET /api/shared answers. */
export interface SharedAnswer {
  drafts?: { session: string; text: string; revision: number }[];
  pins?: { session: string; pinned: boolean; revision: number }[];
}

/** What the Daemon answers to a write: the row's revision, and for an offer whether it was taken. */
export interface SharedWriteAnswer {
  revision: number;
  taken?: boolean;
}

export interface SharedSyncDeps {
  /** False while there is nothing to talk to (signed out, or a Daemon without the feature). */
  enabled(): boolean;
  read(): Promise<SharedAnswer>;
  /** `leaving`: the page is going away, and the request should outlive it if it can. */
  writeDraft(session: string, text: string, ifAbsent: boolean, leaving: boolean): Promise<SharedWriteAnswer>;
  writePin(session: string, pinned: boolean, ifAbsent: boolean, leaving: boolean): Promise<SharedWriteAnswer>;
  /** The drafts and pins held here now. */
  drafts(): Record<string, string>;
  pins(): Record<string, boolean>;
  /** Takes over values from the Daemon ("" and false remove), without counting as an edit made here. */
  adoptDrafts(changes: ReadonlyMap<string, string>): void;
  adoptPins(changes: ReadonlyMap<string, boolean>): void;
  /**
   * A draft that must not reach another device now: the text of a prompt
   * whose send failed, put back into the composer under its request ID.
   * Another device would send it under a new one.
   */
  withheld(session: string, draft: string): boolean;
  /** A session the page lists. Nothing is sent for another: the Daemon would refuse it. */
  known(session: string): boolean;
  /** The remembered books, shared by this browser's tabs. */
  loadBooks(): unknown;
  saveBooks(books: Record<SharedKind, SyncBook>): void;
  setTimer(fn: () => void, ms: number): unknown;
  clearTimer(id: unknown): void;
}

/** How long a draft rests before it is sent: once per pause in typing, not per key press. */
export const DRAFT_UPLOAD_MS = 1_500;
/** Waits before an upload that got no answer is tried again; after the last, the next sync tries. */
export const UPLOAD_RETRY_MS: readonly number[] = [5_000, 15_000, 60_000];
/**
 * How long an edit found unsent in the books rests before this page sends
 * it. The page that made it (another tab of this browser) goes first; this
 * one sends only what is still unsent then, for a tab that was closed.
 */
export const UNSENT_UPLOAD_MS = 4_000;

/**
 * Answers that say the Daemon will not take this value however often it is
 * sent: a request it cannot read, a session it does not know, no room for a
 * new row, a text over its limit. Any other refusal (a sign-in that ran out)
 * leaves the edit unsent, for the next sync.
 */
const REFUSED_FOR_GOOD: readonly number[] = [400, 404, 409, 413];

/** Only sessions are shared: a session key is provider~native. The new-session draft of a Project stays here. */
export function shareable(key: string): boolean {
  return key.includes("~") && !key.startsWith("new-session:");
}

export function createSharedSync(deps: SharedSyncDeps) {
  const timers = new Map<string, unknown>();
  const inFlight = new Set<string>();
  const again = new Set<string>();
  const failures = new Map<string, number>();
  let reading: Promise<void> | null = null;
  let readAgain = false;
  // Something was held back for a session the page did not list.
  let waiting = false;
  // True while flush() sends: the page is going away.
  let leaving = false;

  function books(): Record<SharedKind, SyncBook> {
    const raw = deps.loadBooks();
    const stored = (raw && typeof raw === "object" ? raw : {}) as Partial<Record<SharedKind, unknown>>;
    return { drafts: parseBook(stored.drafts), pins: parseBook(stored.pins) };
  }

  function update(kind: SharedKind, change: (book: SyncBook) => SyncBook) {
    // Read again each time: another tab may have written since.
    const all = books();
    const next = change(all[kind]);
    if (next !== all[kind]) deps.saveBooks({ ...all, [kind]: next });
  }

  const id = (kind: SharedKind, session: string) => `${kind} ${session}`;

  /** `mode`: "edit" for an edit made on this page, "unsent" for one found unsent in the books. */
  function plan(kind: SharedKind, session: string, ms: number, mode: "edit" | "unsent" = "edit") {
    const key = id(kind, session);
    const planned = timers.get(key);
    if (planned !== undefined) deps.clearTimer(planned);
    timers.set(
      key,
      deps.setTimer(() => {
        timers.delete(key);
        void send(kind, session, mode);
      }, ms),
    );
  }

  /**
   * Sends the value held here for one key. "offer": only if the Daemon holds
   * nothing for it. "unsent": only if the books still say it is unsent.
   */
  async function send(kind: SharedKind, session: string, mode: "edit" | "unsent" | "offer"): Promise<void> {
    if (!deps.enabled()) return;
    if (!deps.known(session)) {
      waiting = true;
      return;
    }
    const offer = mode === "offer";
    const key = id(kind, session);
    if (inFlight.has(key)) {
      // One write per key at a time: two answers out of order would leave the older value.
      if (mode === "edit") again.add(key);
      return;
    }
    if (mode === "unsent" && !books()[kind].dirty[session]) return;
    const draft = deps.drafts()[session] ?? "";
    const held = kind === "drafts" && draft !== "" && deps.withheld(session, draft);
    // A withheld draft is neither offered nor sent for another page. After
    // an edit made here the Daemon is told the draft is empty instead: it
    // may still hold the text as it was typed before it was sent.
    if (held && mode !== "edit") return;
    const text = held ? "" : draft;
    const pinned = Boolean(deps.pins()[session]);
    // An offer is of a value held here. Without one (it left this page since
    // the plan was made) there is nothing to offer, and an empty offer the
    // Daemon took would read as "cleared" everywhere.
    if (offer && (kind === "drafts" ? text === "" : !pinned)) return;
    inFlight.add(key);
    try {
      const answer =
        kind === "drafts" ? await deps.writeDraft(session, text, offer, leaving) : await deps.writePin(session, pinned, offer, leaving);
      failures.delete(key);
      const unchanged = kind === "drafts" ? (deps.drafts()[session] ?? "") === draft : Boolean(deps.pins()[session]) === pinned;
      if (offer && answer.taken === false) {
        update(kind, (book) => noteOfferDeclined(book, session, answer.revision));
      } else {
        // A withheld draft stays unsent: it goes out once it is held back no longer.
        update(kind, (book) => noteUploaded(book, session, answer.revision, unchanged && !held));
        if (!unchanged) again.add(key);
      }
    } catch (err) {
      if (transient(err)) {
        // No answer, an update holding the Daemon, a store that cannot be
        // written: the value stays here and is sent later.
        const wait = UPLOAD_RETRY_MS[failures.get(key) ?? 0];
        failures.set(key, (failures.get(key) ?? 0) + 1);
        if (wait !== undefined && !offer) plan(kind, session, wait, mode === "edit" ? "edit" : "unsent");
      } else if (!offer && err instanceof ApiError && REFUSED_FOR_GOOD.includes(err.status)) {
        // Refused for good: it stays here, and is not sent again until it changes.
        failures.delete(key);
        update(kind, (book) => {
          if (!book.dirty[session]) return book;
          const { [session]: _refused, ...dirty } = book.dirty;
          return { seen: book.seen, dirty };
        });
      }
    } finally {
      inFlight.delete(key);
      if (again.delete(key)) void send(kind, session, "edit");
    }
  }

  function apply<V>(
    kind: SharedKind,
    rows: SharedRow<V>[],
    local: Map<string, V>,
    empty: V,
    withheld: (session: string) => boolean,
    adopt: (changes: ReadonlyMap<string, V>) => void,
  ) {
    const all = books();
    const result = planSync(all[kind], local, rows, empty, withheld);
    deps.saveBooks({ ...all, [kind]: result.book });
    if (result.adopt.size > 0) adopt(result.adopt);
    for (const session of result.upload) {
      // An edit waiting for its pause, or already on its way, is not sent a
      // second time because the Daemon's news of it arrived before its answer.
      const key = id(kind, session);
      if (!timers.has(key) && !inFlight.has(key)) plan(kind, session, UNSENT_UPLOAD_MS, "unsent");
    }
    for (const session of result.offer) void send(kind, session, "offer");
  }

  async function readOnce() {
    const answer = await deps.read();
    if (!deps.enabled()) return;
    waiting = false;
    const drafts = deps.drafts();
    apply(
      "drafts",
      (answer.drafts ?? []).filter((r) => shareable(r.session)).map((r) => ({ session: r.session, value: r.text, revision: r.revision })),
      new Map(Object.entries(drafts).filter(([key, text]) => shareable(key) && text)),
      "",
      (session) => Boolean(drafts[session]) && deps.withheld(session, drafts[session]),
      deps.adoptDrafts,
    );
    apply(
      "pins",
      (answer.pins ?? []).filter((r) => shareable(r.session)).map((r) => ({ session: r.session, value: Boolean(r.pinned), revision: r.revision })),
      new Map(Object.entries(deps.pins()).filter(([key, on]) => shareable(key) && on).map(([key]) => [key, true as boolean])),
      false,
      () => false,
      deps.adoptPins,
    );
  }

  return {
    /**
     * The user changed a draft or a pin here. `atOnce`: the draft was
     * cleared (its prompt was sent), which another device should learn
     * before its user sends the same text.
     */
    edited(kind: SharedKind, session: string, atOnce = false) {
      if (!shareable(session)) return;
      // Noted even when there is nothing to talk to: the edit is sent once there is.
      update(kind, (book) => noteEdit(book, session));
      if (deps.enabled()) plan(kind, session, kind === "drafts" && !atOnce ? DRAFT_UPLOAD_MS : 0);
    },
    /**
     * Reads the Daemon's copy and settles both ways. Calls while a read is
     * out are gathered into one more read after it. A failed read changes
     * nothing; the next event or reconnect reads again.
     */
    sync(): Promise<void> {
      if (!deps.enabled()) return Promise.resolve();
      if (reading) {
        readAgain = true;
        return reading;
      }
      reading = (async () => {
        try {
          do {
            readAgain = false;
            await readOnce();
          } while (readAgain && deps.enabled());
        } catch {
          // Nothing was applied.
        } finally {
          reading = null;
        }
      })();
      return reading;
    },
    /** Sends now what is waiting for its pause: the page is hidden or going away. */
    flush() {
      leaving = true;
      try {
        for (const [key, timer] of [...timers]) {
          deps.clearTimer(timer);
          timers.delete(key);
          const at = key.indexOf(" ");
          // Each request is made before send() first waits, so it sees `leaving`.
          void send(key.slice(0, at) as SharedKind, key.slice(at + 1), "edit");
        }
      } finally {
        leaving = false;
      }
    },
    /** True once something was held back for a session the page did not list; a sync clears it. */
    waiting: () => waiting,
    /** The session is gone: nothing is remembered for it. */
    forget(session: string) {
      for (const kind of ["drafts", "pins"] as const) {
        const key = id(kind, session);
        const planned = timers.get(key);
        if (planned !== undefined) deps.clearTimer(planned);
        timers.delete(key);
        again.delete(key);
        failures.delete(key);
        update(kind, (book) => {
          if (book.seen[session] === undefined && !book.dirty[session]) return book;
          const { [session]: _seen, ...seen } = book.seen;
          const { [session]: _dirty, ...dirty } = book.dirty;
          return { seen, dirty };
        });
      }
    },
    /** The sessions something is remembered for. */
    sessions(): string[] {
      const all = books();
      return [...new Set([...Object.keys(all.drafts.seen), ...Object.keys(all.drafts.dirty), ...Object.keys(all.pins.seen), ...Object.keys(all.pins.dirty)])];
    },
    stop() {
      for (const timer of timers.values()) deps.clearTimer(timer);
      timers.clear();
      again.clear();
    },
  };
}

export type SharedSync = ReturnType<typeof createSharedSync>;
