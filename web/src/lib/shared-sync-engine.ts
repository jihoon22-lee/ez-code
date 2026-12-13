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
  writeDraft(session: string, text: string, ifAbsent: boolean): Promise<SharedWriteAnswer>;
  writePin(session: string, pinned: boolean, ifAbsent: boolean): Promise<SharedWriteAnswer>;
  /** The drafts and pins held here now. */
  drafts(): Record<string, string>;
  pins(): Record<string, boolean>;
  /** Takes over values from the Daemon ("" and false remove), without counting as an edit made here. */
  adoptDrafts(changes: ReadonlyMap<string, string>): void;
  adoptPins(changes: ReadonlyMap<string, boolean>): void;
  /** A draft that must not leave this browser now (see held-requests.ts). */
  withheld(session: string, draft: string): boolean;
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

/** Only sessions are shared: a session key is provider~native. The new-session draft of a Project stays here. */
export function shareable(key: string): boolean {
  return key.includes("~");
}

export function createSharedSync(deps: SharedSyncDeps) {
  const timers = new Map<string, unknown>();
  const inFlight = new Set<string>();
  const again = new Set<string>();
  const failures = new Map<string, number>();
  let reading: Promise<void> | null = null;
  let readAgain = false;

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

  function plan(kind: SharedKind, session: string, ms: number) {
    const key = id(kind, session);
    const planned = timers.get(key);
    if (planned !== undefined) deps.clearTimer(planned);
    timers.set(
      key,
      deps.setTimer(() => {
        timers.delete(key);
        void send(kind, session, false);
      }, ms),
    );
  }

  /** Sends the value held here for one key. `offer`: only if the Daemon holds nothing for it. */
  async function send(kind: SharedKind, session: string, offer: boolean): Promise<void> {
    if (!deps.enabled()) return;
    const key = id(kind, session);
    if (inFlight.has(key)) {
      // One write per key at a time: two answers out of order would leave the older value.
      if (!offer) again.add(key);
      return;
    }
    const draft = deps.drafts()[session] ?? "";
    if (kind === "drafts" && draft && deps.withheld(session, draft)) return;
    const pinned = Boolean(deps.pins()[session]);
    inFlight.add(key);
    try {
      const answer = kind === "drafts" ? await deps.writeDraft(session, draft, offer) : await deps.writePin(session, pinned, offer);
      failures.delete(key);
      const unchanged = kind === "drafts" ? (deps.drafts()[session] ?? "") === draft : Boolean(deps.pins()[session]) === pinned;
      if (offer && answer.taken === false) {
        update(kind, (book) => noteOfferDeclined(book, session, answer.revision));
      } else {
        update(kind, (book) => noteUploaded(book, session, answer.revision, unchanged));
        if (!unchanged) again.add(key);
      }
    } catch (err) {
      if (transient(err)) {
        // No answer, an update holding the Daemon, a store that cannot be
        // written: the value stays here and is sent later.
        const wait = UPLOAD_RETRY_MS[failures.get(key) ?? 0];
        failures.set(key, (failures.get(key) ?? 0) + 1);
        if (wait !== undefined && !offer) plan(kind, session, wait);
      } else if (!offer && err instanceof ApiError) {
        // Refused (a session the Daemon does not know, a text over its
        // limit): it stays here, and is not sent again until it changes.
        failures.delete(key);
        update(kind, (book) => {
          if (!book.dirty[session]) return book;
          const { [session]: _refused, ...dirty } = book.dirty;
          return { seen: book.seen, dirty };
        });
      }
    } finally {
      inFlight.delete(key);
      if (again.delete(key)) void send(kind, session, false);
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
      if (!timers.has(key) && !inFlight.has(key)) void send(kind, session, false);
    }
    for (const session of result.offer) void send(kind, session, true);
  }

  async function readOnce() {
    const answer = await deps.read();
    if (!deps.enabled()) return;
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
    /** The user changed a draft or a pin here. */
    edited(kind: SharedKind, session: string) {
      if (!shareable(session)) return;
      // Noted even when there is nothing to talk to: the edit is sent once there is.
      update(kind, (book) => noteEdit(book, session));
      if (deps.enabled()) plan(kind, session, kind === "drafts" ? DRAFT_UPLOAD_MS : 0);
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
    /** Sends now what is waiting for its pause (the page is going away). */
    flush() {
      for (const [key, timer] of [...timers]) {
        deps.clearTimer(timer);
        timers.delete(key);
        const at = key.indexOf(" ");
        void send(key.slice(0, at) as SharedKind, key.slice(at + 1), false);
      }
    },
    stop() {
      for (const timer of timers.values()) deps.clearTimer(timer);
      timers.clear();
      again.clear();
    },
  };
}

export type SharedSync = ReturnType<typeof createSharedSync>;
