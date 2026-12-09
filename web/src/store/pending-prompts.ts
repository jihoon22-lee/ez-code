import { useCallback, useSyncExternalStore } from "react";
import { api, ApiError } from "../lib/api";
import { buildNativePromptBody } from "../lib/contracts";
import {
  expireUnmatchedCommands,
  nextTailSeq,
  reconcilePending,
  receiptOutcome,
  type PendingPrompt,
} from "../lib/conversation-state";
import type { ConversationPart, Message, Session } from "../lib/types";
import { newRequestID } from "../request-id";

// Prompts sent from this browser that are not in canonical history yet, per
// session key. Kept outside React so the draft flow can register the first
// prompt before the session's ChatPane mounts and a remount keeps the bubble.

export interface PromptPayload {
  text: string;
  attachments: { name: string; mime: string; data: string }[];
  references: { kind: "file" | "agent" | "skill" | "command"; value: string }[];
  delivery?: "steer";
}

export interface PendingEntry extends PendingPrompt {
  payload: PromptPayload;
}

export interface SessionPending {
  pending: readonly PendingEntry[];
  aliases: ReadonlyMap<string, string>;
}

const EMPTY: SessionPending = { pending: [], aliases: new Map() };
const ALIAS_LIMIT = 500;
const sessions = new Map<string, SessionPending>();
const listeners = new Map<string, Set<() => void>>();

function read(key: string): SessionPending {
  return sessions.get(key) ?? EMPTY;
}

function write(key: string, next: SessionPending) {
  if (next.pending.length === 0 && next.aliases.size === 0) sessions.delete(key);
  else sessions.set(key, next);
  for (const fn of listeners.get(key) ?? []) fn();
}

function subscribe(key: string, fn: () => void) {
  let set = listeners.get(key);
  if (!set) {
    set = new Set();
    listeners.set(key, set);
  }
  set.add(fn);
  return () => {
    set.delete(fn);
    if (set.size === 0) listeners.delete(key);
  };
}

export function usePendingPrompts(sessionKey: string): SessionPending {
  const sub = useCallback((fn: () => void) => subscribe(sessionKey, fn), [sessionKey]);
  return useSyncExternalStore(sub, () => read(sessionKey));
}

export function getPendingPrompts(sessionKey: string): SessionPending {
  return read(sessionKey);
}

export function onPendingChange(sessionKey: string, fn: () => void) {
  return subscribe(sessionKey, fn);
}

function update(sessionKey: string, key: string, patch: Partial<PendingEntry>) {
  const cur = read(sessionKey);
  if (!cur.pending.some((p) => p.key === key)) return;
  write(sessionKey, { ...cur, pending: cur.pending.map((p) => (p.key === key ? { ...p, ...patch } : p)) });
}

export function discardPending(sessionKey: string, key: string) {
  const cur = read(sessionKey);
  write(sessionKey, { ...cur, pending: cur.pending.filter((p) => p.key !== key) });
}

/** Resolves pending prompts against canonical history (head page). */
export function reconcileSessionPending(sessionKey: string, canonical: Message[], expireBeforeSeq?: number) {
  const cur = read(sessionKey);
  if (cur.pending.length === 0) return;
  const { remaining, aliases } = reconcilePending(cur.pending, canonical);
  let pending = remaining;
  if (expireBeforeSeq !== undefined) pending = expireUnmatchedCommands(pending, expireBeforeSeq);
  if (aliases.length === 0 && pending.length === cur.pending.length) return;
  let nextAliases = cur.aliases;
  if (aliases.length > 0) {
    const merged = new Map(cur.aliases);
    for (const [id, key] of aliases) merged.set(id, key);
    while (merged.size > ALIAS_LIMIT) merged.delete(merged.keys().next().value!);
    nextAliases = merged;
  }
  write(sessionKey, { pending, aliases: nextAliases });
}

export function promptParts(payload: PromptPayload, attachmentPreview?: (index: number) => string | undefined): ConversationPart[] {
  const parts: ConversationPart[] = payload.attachments.map((a, i) => ({
    id: `attachment-${i}`,
    kind: "file",
    name: a.name,
    detail: attachmentPreview?.(i),
  }));
  for (const r of payload.references) {
    if (r.kind === "command") continue;
    parts.push({ id: `reference-${r.kind}-${r.value}`, kind: r.kind, name: r.value });
  }
  return parts;
}

export interface SubmitTarget {
  session: Pick<Session, "key" | "project" | "workspace">;
  epoch: string;
  generation: string;
}

/** Registers an instant bubble. Returns its render key. */
export function beginPrompt(
  sessionKey: string,
  init: { text: string; payload: PromptPayload; parts: ConversationPart[]; steer: boolean; command: boolean; baselineUserIds: string[] },
): string {
  const requestId = newRequestID();
  const key = `pending:${requestId}`;
  const entry: PendingEntry = {
    key,
    requestId,
    text: init.text,
    parts: init.parts,
    state: "sending",
    matchById: !init.command,
    baselineUserIds: init.baselineUserIds,
    seq: nextTailSeq(),
    steer: init.steer,
    payload: init.payload,
  };
  const cur = read(sessionKey);
  write(sessionKey, { ...cur, pending: [...cur.pending, entry] });
  return key;
}

const RECEIPT_POLL_MS = [800, 1600, 3200, 6400, 12800];

async function pollReceipt(sessionKey: string, key: string, requestId: string) {
  for (const delay of RECEIPT_POLL_MS) {
    await new Promise((resolve) => setTimeout(resolve, delay));
    const entry = read(sessionKey).pending.find((p) => p.key === key);
    if (!entry || entry.requestId !== requestId || entry.state !== "uncertain") return;
    try {
      const body = await api<unknown>(
        `/api/sessions/${encodeURIComponent(sessionKey)}/prompt-receipts/${encodeURIComponent(requestId)}`,
      );
      const outcome = receiptOutcome(body);
      if (outcome.state === "uncertain") continue;
      update(sessionKey, key, { state: outcome.state, messageId: outcome.messageId ?? entry.messageId, error: outcome.error });
      return;
    } catch {
      // Keep the bubble pending; the next poll or history refresh decides.
    }
  }
}

/**
 * POSTs the prompt for a registered bubble and records the receipt. Throws
 * on failure after marking the bubble failed, so callers can restore drafts.
 */
export async function submitPrompt(key: string, target: SubmitTarget): Promise<void> {
  const sessionKey = target.session.key;
  const entry = read(sessionKey).pending.find((p) => p.key === key);
  if (!entry) return;
  const body = buildNativePromptBody({
    text: entry.payload.text,
    requestId: entry.requestId,
    session: target.session,
    epoch: target.epoch,
    generation: target.generation,
    attachments: entry.payload.attachments,
    references: entry.payload.references,
    delivery: entry.payload.delivery,
  });
  let outcome: ReturnType<typeof receiptOutcome>;
  try {
    outcome = receiptOutcome(
      await api<unknown>(`/api/sessions/${encodeURIComponent(sessionKey)}/prompt`, { method: "POST", body }),
    );
  } catch (err) {
    const message = err instanceof ApiError ? err.message : "전송하지 못했습니다.";
    update(sessionKey, key, { state: "failed", error: message });
    throw err;
  }
  if (outcome.state === "failed") {
    update(sessionKey, key, { state: "failed", error: outcome.error });
    throw new ApiError(409, outcome.error ?? "전송하지 못했습니다.");
  }
  update(sessionKey, key, {
    state: outcome.state,
    messageId: outcome.messageId,
    matchById: entry.matchById && Boolean(outcome.messageId),
  });
  if (outcome.state === "uncertain") void pollReceipt(sessionKey, key, entry.requestId);
}

/** Re-sends a failed bubble in place (same render key, new request ID). */
export async function retryPrompt(key: string, target: SubmitTarget, delivery: "steer" | undefined) {
  const sessionKey = target.session.key;
  const entry = read(sessionKey).pending.find((p) => p.key === key);
  if (!entry || entry.state !== "failed") return;
  update(sessionKey, key, {
    requestId: newRequestID(),
    state: "sending",
    error: undefined,
    messageId: undefined,
    steer: delivery === "steer",
    payload: { ...entry.payload, delivery },
  });
  await submitPrompt(key, target);
}
