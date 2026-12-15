// Pins and composer drafts shared between this user's devices.
//
// Each browser keeps rendering from its own storage, as before. The Daemon
// holds one more copy, and a browser treats it the way it treats another
// tab: it sends the edits the user made here, and takes over what changed
// elsewhere unless an edit made here is still on its way.
//
// The Daemon numbers every change (a revision that only grows) and keeps a
// cleared draft or a removed pin as a row of its own. So an answer read
// before a change and applied after it cannot bring the old value back: its
// rows are older than what this browser has already seen for those keys.
//
// This file is the rules, without storage, timers or the network.

/** One key's value on the Daemon. `value` is the cleared value ("" or false) for a removed one. */
export interface SharedRow<V> {
  session: string;
  value: V;
  revision: number;
}

/** What this browser remembers about one kind of shared value (drafts, or pins). */
export interface SyncBook {
  /** Per key, the Daemon revision this browser's value is as new as. */
  seen: Record<string, number>;
  /** Keys edited here whose edit the Daemon has not confirmed. */
  dirty: Record<string, true>;
}

export const EMPTY_BOOK: SyncBook = { seen: {}, dirty: {} };

export interface SyncPlan<V> {
  book: SyncBook;
  /** Values to take over here, as they are on the Daemon (the cleared value removes). */
  adopt: Map<string, V>;
  /** Keys whose value here goes to the Daemon. */
  upload: string[];
  /** Keys whose value here goes to the Daemon only if it holds nothing for them. */
  offer: string[];
}

/**
 * What to do with the Daemon's rows, given what is held here.
 *
 * - A key edited here and not yet confirmed keeps its value and is uploaded:
 *   the user's latest word wins.
 * - A row newer than what was seen for its key is taken over.
 * - The first time a key is met with a value already held here, the value
 *   here stays: text nobody sent from this browser is never replaced by, or
 *   removed for, something this browser has not seen before. It is not
 *   uploaded over the Daemon's either; the next edit on either side decides.
 * - A value held here that the Daemon has no row for is offered to it.
 *
 * `withheld` names keys that must not leave this browser now (a draft that
 * is the text of a prompt whose delivery is unsettled).
 */
export function planSync<V>(
  book: SyncBook,
  local: ReadonlyMap<string, V>,
  rows: readonly SharedRow<V>[],
  empty: V,
  withheld: (session: string) => boolean = () => false,
): SyncPlan<V> {
  const seen: Record<string, number> = {};
  const dirty: Record<string, true> = {};
  const adopt = new Map<string, V>();
  const upload: string[] = [];
  const offer: string[] = [];
  const listed = new Set<string>();

  for (const row of rows) {
    if (listed.has(row.session)) continue;
    listed.add(row.session);
    settleRow(book, row, local, empty, withheld, { seen, dirty, adopt, upload });
  }

  for (const key of Object.keys(book.dirty)) {
    if (listed.has(key)) continue;
    dirty[key] = true;
    if (!withheld(key)) upload.push(key);
  }
  for (const [key, value] of local) {
    if (listed.has(key) || dirty[key] || value === empty || withheld(key)) continue;
    offer.push(key);
  }
  return { book: { seen, dirty }, adopt, upload, offer };
}

/** One row of the Daemon's against what is held here, by the rules of `planSync`. */
function settleRow<V>(
  book: SyncBook,
  row: SharedRow<V>,
  local: ReadonlyMap<string, V>,
  empty: V,
  withheld: (session: string) => boolean,
  out: { seen: Record<string, number>; dirty: Record<string, true>; adopt: Map<string, V>; upload: string[] },
) {
  const key = row.session;
  if (book.dirty[key]) {
    out.dirty[key] = true;
    if (book.seen[key] !== undefined) out.seen[key] = book.seen[key];
    if (!withheld(key)) out.upload.push(key);
    return;
  }
  const known = book.seen[key];
  if (known !== undefined && row.revision <= known) {
    out.seen[key] = known;
    return;
  }
  out.seen[key] = row.revision;
  const here = local.get(key) ?? empty;
  if (known === undefined && here !== empty) return;
  if (here !== row.value) out.adopt.set(key, row.value);
}

/**
 * What to do with some of the Daemon's rows (shared-state-v2: the rows a
 * `shared` event named), by the rules of `planSync` for those keys. Unlike
 * `planSync` it does not read the rows as the whole list: every other key
 * keeps its place in the book, and nothing is offered.
 */
export function planRows<V>(
  book: SyncBook,
  local: ReadonlyMap<string, V>,
  rows: readonly SharedRow<V>[],
  empty: V,
  withheld: (session: string) => boolean = () => false,
): SyncPlan<V> {
  const seen = { ...book.seen };
  const dirty = { ...book.dirty };
  const adopt = new Map<string, V>();
  const upload: string[] = [];
  const listed = new Set<string>();
  for (const row of rows) {
    if (listed.has(row.session)) continue;
    listed.add(row.session);
    delete seen[row.session];
    delete dirty[row.session];
    settleRow(book, row, local, empty, withheld, { seen, dirty, adopt, upload });
  }
  return { book: { seen, dirty }, adopt, upload, offer: [] };
}

/** The book after an edit made here: the key is the user's until the Daemon confirms it. */
export function noteEdit(book: SyncBook, session: string): SyncBook {
  if (book.dirty[session]) return book;
  return { seen: book.seen, dirty: { ...book.dirty, [session]: true } };
}

/**
 * The book after the Daemon confirmed an upload at `revision`. `unchanged`
 * says the value here is still the one that was sent; if the user went on
 * editing, the key stays theirs and is sent again.
 */
export function noteUploaded(book: SyncBook, session: string, revision: number, unchanged: boolean): SyncBook {
  const seen = { ...book.seen, [session]: Math.max(revision, book.seen[session] ?? 0) };
  if (!unchanged) return { seen, dirty: book.dirty };
  const { [session]: _done, ...dirty } = book.dirty;
  return { seen, dirty };
}

/**
 * The book after an offer the Daemon did not take, because it holds a row
 * for the key already: that row is now seen, and the value here stays (see
 * `planSync`).
 */
export function noteOfferDeclined(book: SyncBook, session: string, revision: number): SyncBook {
  return { seen: { ...book.seen, [session]: Math.max(revision, book.seen[session] ?? 0) }, dirty: book.dirty };
}

/** Reads a stored book; anything unreadable is an empty one. */
export function parseBook(raw: unknown): SyncBook {
  if (!raw || typeof raw !== "object") return EMPTY_BOOK;
  const { seen, dirty } = raw as { seen?: unknown; dirty?: unknown };
  const out: SyncBook = { seen: {}, dirty: {} };
  if (seen && typeof seen === "object") {
    for (const [key, revision] of Object.entries(seen as Record<string, unknown>)) {
      if (typeof revision === "number" && Number.isFinite(revision) && revision > 0) out.seen[key] = revision;
    }
  }
  if (dirty && typeof dirty === "object") {
    for (const [key, flag] of Object.entries(dirty as Record<string, unknown>)) if (flag === true) out.dirty[key] = true;
  }
  return out;
}
