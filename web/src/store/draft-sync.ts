// Composer drafts are stored as one object for every browser tab. A tab that
// wrote its whole in-memory copy would drop a draft typed in another tab, and
// bring back one that another tab cleared by sending it. So a tab keeps the
// edits it made since its last save, and a save applies only those to what is
// stored at that moment.

// The drafts are shared with the user's other devices through the Daemon
// (lib/shared-sync.ts), so one browser can hold the drafts of every device.
// Over the limit the drafts edited longest ago leave this browser; the
// Daemon and the other devices still hold them.
export const DRAFT_LIMIT = 200;

/** Edits of one tab since its last save, oldest first: text, or null for cleared. */
export type DraftChanges = ReadonlyMap<string, string | null>;

export function parseDrafts(raw: string | null): Record<string, string> {
  const out: Record<string, string> = {};
  if (!raw) return out;
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return out;
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return out;
  for (const [key, text] of Object.entries(parsed as Record<string, unknown>)) {
    if (typeof text === "string" && text) out[key] = text;
  }
  return out;
}

/**
 * The stored drafts with one tab's edits applied. An edited draft becomes the
 * newest; over the limit, the drafts stored longest ago go first.
 */
export function applyDraftChanges(
  stored: Record<string, string>,
  changes: DraftChanges,
  limit = DRAFT_LIMIT,
): Record<string, string> {
  const next = { ...stored };
  for (const [key, text] of changes) {
    delete next[key];
    if (text) next[key] = text;
  }
  const keys = Object.keys(next);
  for (const old of keys.slice(0, Math.max(0, keys.length - limit))) delete next[old];
  return next;
}

/**
 * The drafts with values taken over from the Daemon applied (null removes
 * one). No other draft is touched, whatever the limit: a draft that arrives
 * must not push out one that was typed here.
 */
export function adoptDraftValues(held: Record<string, string>, values: DraftChanges): Record<string, string> {
  return applyDraftChanges(held, values, Number.POSITIVE_INFINITY);
}

export function sameDrafts(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  const other = Object.keys(b);
  return keys.length === other.length && keys.every((k, i) => k === other[i] && a[k] === b[k]);
}
