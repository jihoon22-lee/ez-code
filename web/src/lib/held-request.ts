// A first prompt whose send failed is put into the session's composer, and
// drafts are stored across reloads. The failed bubble and its link to the
// composer are not. When the answer to the send was lost, the Daemon may hold
// the prompt already, so the stored draft alone would send it a second time
// after a reload or from another tab. The request ID is therefore stored next
// to the draft, for exactly as long as the draft is that prompt.

export interface HeldRequest {
  requestId: string;
  text: string;
}

/** The bubble the composer is linked to, as far as this decision needs it. */
export interface HeldBubble {
  requestId: string;
  state: "sending" | "accepted" | "uncertain" | "failed";
  failure?: "definite" | "indeterminate";
}

/**
 * What to store for a session whose composer holds `draft`, linked to
 * `bubble` (the failed first prompt, with the text `held`).
 *
 * Nothing once the draft is no longer that prompt, once the Daemon rejected
 * it for certain (a new send is safe), or once it was accepted. While the
 * outcome is open, the request ID the bubble has now.
 */
export function heldRequestFor(draft: string, held: string, bubble: HeldBubble): HeldRequest | null {
  if (draft !== held) return null;
  if (bubble.state === "accepted") return null;
  if (bubble.state === "failed" && bubble.failure !== "indeterminate") return null;
  return { requestId: bubble.requestId, text: held };
}

export const HELD_REQUEST_LIMIT = 16;

/** Reads the stored map; anything malformed counts as nothing stored. */
export function parseHeldRequests(raw: string | null): Record<string, HeldRequest> {
  if (!raw) return {};
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return {};
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
  const out: Record<string, HeldRequest> = {};
  for (const [key, value] of Object.entries(parsed as Record<string, unknown>)) {
    const item = value as Partial<HeldRequest> | null;
    if (item && typeof item.requestId === "string" && item.requestId && typeof item.text === "string" && item.text) {
      out[key] = { requestId: item.requestId, text: item.text };
    }
  }
  return out;
}

/** Sets or removes one session's entry; the oldest go when there are too many. */
export function withHeldRequest(
  all: Record<string, HeldRequest>,
  sessionKey: string,
  held: HeldRequest | null,
): Record<string, HeldRequest> {
  const next = { ...all };
  delete next[sessionKey];
  if (held) next[sessionKey] = held;
  const keys = Object.keys(next);
  for (const key of keys.slice(0, Math.max(0, keys.length - HELD_REQUEST_LIMIT))) delete next[key];
  return next;
}
