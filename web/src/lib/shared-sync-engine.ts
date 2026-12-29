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
  planRows,
  planSync,
  type SharedRow,
  type SyncBook,
} from "./shared-sync";

export type SharedKind = "drafts" | "pins";

/** The Daemon's copy, as GET /api/shared answers. */
export interface SharedAnswer {
  drafts?: { session: string; text: string; hasReferences?: boolean; revision: number }[];
  pins?: { session: string; pinned: boolean; revision: number }[];
}

/**
 * What a `shared` event says. From a Daemon with shared-state-v2 it carries
 * the value where that holds no unsent text: `pinned` for a pin, `cleared`
 * for a draft that was emptied. A draft with text is read by its session.
 */
export interface SharedChange {
  kind: string;
  session: string;
  revision: number;
  pinned?: boolean;
  cleared?: boolean;
}

/** Reads a `shared` event's frame; undefined when it does not name a row. */
export function parseSharedChange(data: unknown): SharedChange | undefined {
  if (!data || typeof data !== "object") return undefined;
  const { kind, session, revision, pinned, cleared } = data as Record<string, unknown>;
  if (typeof kind !== "string" || typeof session !== "string" || typeof revision !== "number" || !Number.isFinite(revision)) return undefined;
  return {
    kind,
    session,
    revision,
    ...(typeof pinned === "boolean" ? { pinned } : {}),
    ...(cleared === true ? { cleared } : {}),
  };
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
  /**
   * A Daemon with shared-state-v2: its `shared` events carry pins and
   * cleared drafts, it reads one session's rows, and a prompt can clear its
   * session's draft. Without it every event reads the whole list (v1).
   */
  rows?(): boolean;
  /** One session's rows (GET /api/shared?session=), shared-state-v2 only. */
  readSession?(session: string): Promise<SharedAnswer>;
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
  let generation = 0;
  // Something was held back for a session the page did not list.
  let waiting = false;
  // True while flush() sends: the page is going away.
  let leaving = false;
  // Sessions whose draft is being cleared by the prompt sent from it: the
  // Daemon empties the row when it takes the prompt (shared-state-v2).
  const riding = new Set<string>();
  const v2 = () => Boolean(deps.rows?.()) && deps.readSession !== undefined;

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
    const started = generation;
    try {
      const answer =
        kind === "drafts" ? await deps.writeDraft(session, text, offer, leaving) : await deps.writePin(session, pinned, offer, leaving);
      if (started !== generation) return;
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
      if (started !== generation) return;
      if (transient(err)) {
        // No answer, an update holding the Daemon, a store that cannot be
        // written: the value stays here and is sent later.
        const wait = UPLOAD_RETRY_MS[failures.get(key) ?? 0];
        failures.set(key, (failures.get(key) ?? 0) + 1);
        if (wait !== undefined && !offer) plan(kind, session, wait, mode === "edit" ? "edit" : "unsent");
      } else if (err instanceof ApiError && err.code === "session-store-changed") {
        // Keep this store's dirty mark. Reconnect will upload it when the
        // original store is selected again, even after a page reload.
        return;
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
      if (started === generation) {
        inFlight.delete(key);
        if (again.delete(key)) void send(kind, session, "edit");
      }
    }
  }

  /** `whole`: the rows are the Daemon's whole list (GET /api/shared); otherwise some named rows. */
  function apply<V>(
    kind: SharedKind,
    rows: SharedRow<V>[],
    local: Map<string, V>,
    empty: V,
    withheld: (session: string) => boolean,
    adopt: (changes: ReadonlyMap<string, V>) => void,
    whole = true,
  ) {
    const all = books();
    const result = (whole ? planSync : planRows)(all[kind], local, rows, empty, withheld);
    deps.saveBooks({ ...all, [kind]: result.book });
    if (result.adopt.size > 0) adopt(result.adopt);
    for (const session of result.upload) {
      // An edit waiting for its pause, or already on its way, is not sent a
      // second time because the Daemon's news of it arrived before its answer;
      // nor is a clear that rides on its prompt.
      const key = id(kind, session);
      if (kind === "drafts" && riding.has(session)) continue;
      if (!timers.has(key) && !inFlight.has(key)) plan(kind, session, UNSENT_UPLOAD_MS, "unsent");
    }
    for (const session of result.offer) void send(kind, session, "offer");
  }

  function applyDrafts(answer: SharedAnswer, whole: boolean) {
    const drafts = deps.drafts();
    apply(
      "drafts",
      (answer.drafts ?? []).filter((r) => shareable(r.session)).map((r) => ({ session: r.session, value: r.text, revision: r.revision })),
      new Map(Object.entries(drafts).filter(([key, text]) => shareable(key) && text)),
      "",
      (session) => Boolean(drafts[session]) && deps.withheld(session, drafts[session]),
      deps.adoptDrafts,
      whole,
    );
  }

  function applyPins(answer: SharedAnswer, whole: boolean) {
    apply(
      "pins",
      (answer.pins ?? []).filter((r) => shareable(r.session)).map((r) => ({ session: r.session, value: Boolean(r.pinned), revision: r.revision })),
      new Map(Object.entries(deps.pins()).filter(([key, on]) => shareable(key) && on).map(([key]) => [key, true as boolean])),
      false,
      () => false,
      deps.adoptPins,
      whole,
    );
  }

  async function readOnce() {
    const started = generation;
    const answer = await deps.read();
    if (started !== generation || !deps.enabled()) return;
    waiting = false;
    applyDrafts(answer, true);
    applyPins(answer, true);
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
      if (kind === "drafts" && atOnce && riding.has(session)) {
        // The prompt carries the clear; a text still resting would be older.
        const planned = timers.get(id(kind, session));
        if (planned !== undefined) deps.clearTimer(planned);
        timers.delete(id(kind, session));
        return;
      }
      if (deps.enabled()) plan(kind, session, kind === "drafts" && !atOnce ? DRAFT_UPLOAD_MS : 0);
    },
    /**
     * A prompt is about to be sent from the session's draft. True when the
     * prompt may ask the Daemon to clear the draft as it takes it
     * (shared-state-v2), so the clear needs no request of its own; then
     * `promptSettled` must follow. False when it goes the plain way: an old
     * Daemon, or a write of the draft still on its way, which could land
     * after the prompt's clear and bring the sent text back.
     */
    rideClear(session: string): boolean {
      if (!deps.enabled() || !v2() || !shareable(session) || !deps.known(session)) return false;
      if (inFlight.has(id("drafts", session))) return false;
      riding.add(session);
      return true;
    },
    /**
     * The prompt `rideClear` was asked for is answered: `revision` is the
     * draft row the Daemon cleared, or undefined when it cleared nothing (the
     * prompt failed, or its answer was lost); the clear is then sent as before.
     */
    promptSettled(session: string, revision: number | undefined) {
      if (!riding.delete(session)) return;
      const key = id("drafts", session);
      const empty = (deps.drafts()[session] ?? "") === "";
      if (revision !== undefined && revision > 0) {
        update("drafts", (book) => noteUploaded(book, session, revision, empty));
        if (empty || timers.has(key) || inFlight.has(key)) return;
        plan("drafts", session, DRAFT_UPLOAD_MS);
        return;
      }
      if (books().drafts.dirty[session] && !timers.has(key) && !inFlight.has(key)) plan("drafts", session, 0);
    },
    /**
     * A `shared` event. From a v2 Daemon a pin or a cleared draft is taken
     * over as it comes, and a draft with text is read by its session; any
     * other event reads the whole list.
     */
    async changed(change?: SharedChange): Promise<void> {
      if (!deps.enabled()) return;
      if (!change || !v2() || (change.kind !== "pin" && change.kind !== "draft")) return this.sync();
      const { session, revision } = change;
      if (!shareable(session)) return;
      if (change.kind === "pin") {
        if (change.pinned === undefined) return this.sync();
        applyPins({ pins: [{ session, pinned: change.pinned, revision }] }, false);
        return;
      }
      if (change.cleared) {
        applyDrafts({ drafts: [{ session, text: "", revision }] }, false);
        return;
      }
      // Already as new here, or edited here and not confirmed (this page's
      // own write, whose event may come before its answer): a read would
      // change nothing, since an unconfirmed edit here is never replaced.
      const book = books().drafts;
      if ((book.seen[session] ?? 0) >= revision || book.dirty[session] || inFlight.has(id("drafts", session))) return;
      const started = generation;
      let answer: SharedAnswer;
      try {
        answer = await deps.readSession!(session);
      } catch {
        // Nothing was applied; the next event or reconnect reads again.
        return;
      }
      if (started !== generation || !deps.enabled()) return;
      applyDrafts({ drafts: (answer.drafts ?? []).filter((r) => r.session === session) }, false);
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
        if (kind === "drafts") riding.delete(session);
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
      generation++;
      failures.clear();
      inFlight.clear();
      for (const timer of timers.values()) deps.clearTimer(timer);
      timers.clear();
      again.clear();
      riding.clear();
    },
  };
}

export type SharedSync = ReturnType<typeof createSharedSync>;
