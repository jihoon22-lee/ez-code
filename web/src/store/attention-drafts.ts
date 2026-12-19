import type { AttentionField, AttentionItem } from "../lib/types";
import { storedSession } from "./session-storage";
import { keepsSessionState } from "./session-lifecycle";

// Answers typed into an attention card that was not sent yet. The card
// remounts whenever it scrolls out of the list, the session changes, or the
// same request is opened from the dashboard or the inbox, so what was typed
// lives here, like composer drafts do. Memory only; it is cleared when the
// reply went through. A request that left the list keeps its draft until the
// limit pushes it out: the list is empty for a moment after a Daemon restart,
// and the request comes back.

export interface AttentionDraft {
  values: Record<string, unknown>;
  custom: Record<string, string>;
}

/** Drafts held at once; the least recently written one goes first. */
export const ATTENTION_DRAFT_LIMIT = 32;

// Insertion order is recency: a write moves the entry to the end.
const drafts = new Map<string, AttentionDraft>();

export function attentionDraftKey(item: Pick<AttentionItem, "session" | "kind" | "id">): string {
  return `${storedSession(item.session)}|${item.kind}|${item.id}`;
}

export function readAttentionDraft(key: string): AttentionDraft | null {
  return drafts.get(key) ?? null;
}

export function writeAttentionDraft(key: string, draft: AttentionDraft) {
  drafts.delete(key);
  drafts.set(key, draft);
  while (drafts.size > ATTENTION_DRAFT_LIMIT) {
    const oldest = drafts.keys().next().value;
    if (oldest === undefined) break;
    drafts.delete(oldest);
  }
}

export function clearAttentionDraft(key: string) {
  drafts.delete(key);
}

/** Drops the answers typed for one session's requests (the session is gone). */
export function dropAttentionDrafts(sessionKey: string) {
  for (const key of [...drafts.keys()]) if (key.startsWith(`${storedSession(sessionKey)}|`)) drafts.delete(key);
}

// No `sessions`: these are not pruned by a list. Right after a Daemon restart
// the request a half-typed answer belongs to is missing for a moment, and so
// may its session be; the bound above keeps them few.
keepsSessionState({ name: "attention answer drafts", drop: dropAttentionDrafts });

export function attentionDraftCount(): number {
  return drafts.size;
}

/** What each field starts with before the user touches it. */
export function initialValues(fields: AttentionField[] | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const field of fields ?? []) {
    if (field.hidden || field.type === "external") continue;
    if (field.default !== undefined) {
      out[field.key] = field.default;
    } else if (field.type === "boolean") {
      out[field.key] = false;
    } else if (field.type === "multiselect" || field.multiple) {
      out[field.key] = [];
    }
  }
  return out;
}

/**
 * The saved answers laid over the fields as they are now. A request can come
 * back with a new version (a Provider restart changes it) and different
 * options: a saved choice whose option is gone is dropped, free text stays.
 */
export function reconcileValues(fields: AttentionField[] | undefined, saved: Record<string, unknown> | undefined): Record<string, unknown> {
  const out = initialValues(fields);
  if (!saved) return out;
  for (const field of fields ?? []) {
    if (!(field.key in out) && (field.hidden || field.type === "external")) continue;
    if (!(field.key in saved)) continue;
    const value = saved[field.key];
    const options = field.options?.map((o) => o.value ?? o.label);
    if (options && options.length > 0) {
      if (Array.isArray(value)) {
        out[field.key] = value.filter((v) => options.includes(v as string));
      } else if (options.includes(value as string)) {
        out[field.key] = value;
      }
      continue;
    }
    out[field.key] = value;
  }
  return out;
}
