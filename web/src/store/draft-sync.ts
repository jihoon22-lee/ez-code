// Composer drafts are stored as one object for every browser tab. A tab that
// wrote its whole in-memory copy would drop a draft typed in another tab, and
// bring back one that another tab cleared by sending it. So a tab keeps the
// edits it made since its last save, and a save applies only those to what is
// stored at that moment.

export const DRAFT_LIMIT = 40;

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

export function sameDrafts(a: Record<string, string>, b: Record<string, string>): boolean {
  const keys = Object.keys(a);
  const other = Object.keys(b);
  return keys.length === other.length && keys.every((k, i) => k === other[i] && a[k] === b[k]);
}
