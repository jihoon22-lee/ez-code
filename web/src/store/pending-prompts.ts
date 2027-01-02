import { useCallback, useSyncExternalStore } from "react";
import { api, ApiError } from "../lib/api";
import { buildNativePromptBody } from "../lib/contracts";
import {
  expireUnmatchedCommands,
  markStalePending,
  nextTailSeq,
  reconcilePending,
  receiptOutcome,
  type PendingPrompt,
} from "../lib/conversation-state";
import type { ConversationPart, Message, Session } from "../lib/types";
import { newRequestID, resendRequestID } from "../request-id";
import { toast } from "./toast-store";
import { answeredBody, type SendConsent, type WaitingTransfer } from "./boundary-transfers";
import { transferApprovalOf } from "../lib/project-boundary";
import { sessionScope } from "./session-storage";
import { keepsSessionState } from "./session-lifecycle";

// Prompts sent from this browser that are not in canonical history yet, per
// session key. Kept outside React so the draft flow can register the first
// prompt before the session's ChatPane mounts and a remount keeps the bubble.
//
// Delivery is idempotent per request ID on the Daemon (a repeated POST with
// the same ID and body replays the stored receipt). So a lost response is
// resolved by reading the receipt, and a retry reuses the request ID unless
// the Daemon definitely rejected it or never stored it. The ID it then takes
// is derived from the previous one (resendRequestID): two tabs that hold the
// same lost first prompt (store/held-requests.ts) send it again under the
// same ID, and it is delivered once.

export interface PromptPayload {
  text: string;
  attachments: { name: string; mime: string; data: string }[];
  /**
   * `workspace` is set for a reference outside the session's own Workspace
   * (and for a session's result), `label` is how the bubble names it; both
   * only with `project-scope-v1`.
   */
  references: { kind: "file" | "agent" | "skill" | "command" | "session"; value: string; workspace?: string; label?: string }[];
  delivery?: "steer";
  /** The user wrote the command among the references in the input (store/typed-command.ts). */
  typed?: boolean;
}

export interface PendingEntry extends PendingPrompt {
  payload: PromptPayload;
  /** Body of the first POST of the current request ID; resends reuse it verbatim. */
  sentBody?: Record<string, unknown>;
  /** POSTs made with the current request ID. */
  posts?: number;
  /**
   * The current request ID was derived from the previous one: another tab
   * that held the same request may send under it too, so a refusal of this
   * tab's first POST does not prove that nothing was stored under it.
   */
  chained?: boolean;
}

export interface SessionPending {
  pending: readonly PendingEntry[];
  waiting?: readonly WaitingTransfer[];
  aliases: ReadonlyMap<string, string>;
}

export interface SubmitTarget {
  session: Pick<Session, "key" | "project" | "workspace">;
  epoch: string;
  generation: string;
}

export interface PendingDeps {
  request<T>(url: string, options?: { method?: string; body?: unknown }): Promise<T>;
  sleep(ms: number): Promise<void>;
  newId(): string;
  /** The ID a request is sent under again once its previous ID was fenced or refused (resendRequestID). */
  resendId(previous: string): string;
  nextSeq(): number;
  partialResults?(session: string, count: number): void;
}

export interface BeginInit {
  text: string;
  payload: PromptPayload;
  parts: ConversationPart[];
  steer: boolean;
  command: boolean;
  baselineUserIds: string[];
}

const EMPTY: SessionPending = { pending: [], aliases: new Map() };
const ALIAS_LIMIT = 500;
const RECEIPT_POLL_MS = [800, 1600, 3200, 6400, 12800];

/**
 * A Daemon answer that proves nothing was stored — but only for the first
 * POST of a request ID: the Daemon checks epoch/generation/owner/model before
 * it looks up a stored receipt, so a 4xx on a resend says nothing about the
 * earlier attempt. Timeouts and rate limits never prove anything.
 */
function definiteFailure(err: unknown) {
  return err instanceof ApiError && err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429;
}

function errorMessage(err: unknown) {
  return err instanceof ApiError ? err.message : "전송하지 못했습니다.";
}

function withClear<T extends object>(clearDraft: boolean | undefined, body: T): T {
  return clearDraft ? { ...body, clearDraft: true } : body;
}

export function createPendingStore(deps: PendingDeps) {
  const sessions = new Map<string, SessionPending>();
  const listeners = new Map<string, Set<() => void>>();
  const background = new Set<Promise<void>>();
  // Request IDs whose receipt is being read again (recheckReceipts).
  const rereading = new Set<string>();

  function read(key: string): SessionPending {
    return sessions.get(key) ?? EMPTY;
  }

  function write(key: string, next: SessionPending) {
    if (next.pending.length === 0 && !next.waiting?.length && next.aliases.size === 0) sessions.delete(key);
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

  function find(sessionKey: string, key: string) {
    return read(sessionKey).pending.find((p) => p.key === key);
  }

  function update(sessionKey: string, key: string, patch: Partial<PendingEntry>) {
    const cur = read(sessionKey);
    if (!cur.pending.some((p) => p.key === key)) return;
    write(sessionKey, { ...cur, pending: cur.pending.map((p) => (p.key === key ? { ...p, ...patch } : p)) });
  }

  function discardPending(sessionKey: string, key: string) {
    const cur = read(sessionKey);
    if (!cur.pending.some((p) => p.key === key)) return;
    write(sessionKey, { ...cur, pending: cur.pending.filter((p) => p.key !== key) });
  }

  /** True when the bubble was replaced by its canonical message (not discarded). */
  function wasResolved(sessionKey: string, key: string) {
    for (const value of read(sessionKey).aliases.values()) if (value === key) return true;
    return false;
  }

  function dropSession(sessionKey: string) {
    if (!sessions.has(sessionKey)) return;
    write(sessionKey, EMPTY);
  }

  /**
   * The sessions with pending state. Which of them are gone is not decided
   * here: a session missing from a snapshot is not gone for that alone (see
   * `sessionSurvival`), and its bubbles are the only copy of what was typed.
   */
  function heldSessions(): string[] {
    return [...sessions.keys()];
  }

  /**
   * Resolves pending prompts against canonical history (head page). After a
   * run, `commandsBeforeSeq` expires unmatched commands and `idleSeq` marks
   * accepted prompts that are still missing as stale.
   */
  function reconcileSessionPending(
    sessionKey: string,
    canonical: Message[],
    after?: { commandsBeforeSeq?: number; idleSeq?: number },
  ) {
    const cur = read(sessionKey);
    if (cur.pending.length === 0) return;
    const { remaining, aliases } = reconcilePending(cur.pending, canonical);
    let pending = remaining;
    if (after?.commandsBeforeSeq !== undefined) pending = expireUnmatchedCommands(pending, after.commandsBeforeSeq);
    if (after?.idleSeq !== undefined) pending = markStalePending(pending, after.idleSeq);
    if (aliases.length === 0 && pending === cur.pending) return;
    let nextAliases = cur.aliases;
    if (aliases.length > 0) {
      const merged = new Map(cur.aliases);
      for (const [id, key] of aliases) merged.set(id, key);
      while (merged.size > ALIAS_LIMIT) merged.delete(merged.keys().next().value!);
      nextAliases = merged;
    }
    write(sessionKey, { ...cur, pending, aliases: nextAliases });
  }

  /** Registers an instant bubble. Returns its render key. */
  function beginPrompt(sessionKey: string, init: BeginInit): string {
    const requestId = deps.newId();
    const key = `pending:${requestId}`;
    const entry: PendingEntry = {
      key,
      requestId,
      text: init.text,
      parts: init.parts,
      state: "sending",
      matchById: !init.command,
      baselineUserIds: init.baselineUserIds,
      seq: deps.nextSeq(),
      steer: init.steer,
      ...(init.command ? { command: true } : {}),
      payload: init.payload,
    };
    const cur = read(sessionKey);
    write(sessionKey, { ...cur, pending: [...cur.pending, entry] });
    return key;
  }

  /**
   * Puts back the bubble of a prompt whose send was left open before a reload
   * (see store/held-requests.ts). It is failed with an unknown outcome, so a
   * retry asks the Daemon under the same request ID before anything is sent.
   * Returns the render key; an existing bubble of that request is kept.
   */
  function restoreFailed(sessionKey: string, requestId: string, text: string): string {
    const cur = read(sessionKey);
    const known = cur.pending.find((p) => p.requestId === requestId);
    if (known) return known.key;
    const key = `pending:${requestId}`;
    const entry: PendingEntry = {
      key,
      requestId,
      text,
      parts: [],
      state: "failed",
      failure: "indeterminate",
      error: "전송 결과를 확인하지 못했습니다.",
      matchById: true,
      baselineUserIds: [],
      seq: deps.nextSeq(),
      steer: false,
      payload: { text, attachments: [], references: [] },
      // One POST was made before the reload: an answer to the next one says
      // nothing certain about that first one.
      posts: 1,
    };
    write(sessionKey, { ...cur, pending: [...cur.pending, entry] });
    return key;
  }

  async function lookupReceipt(sessionKey: string, requestId: string) {
    try {
      return receiptOutcome(
        await deps.request<unknown>(
          `/api/sessions/${encodeURIComponent(sessionKey)}/prompt-receipts/${encodeURIComponent(requestId)}`,
        ),
      );
    } catch {
      return null;
    }
  }

  /**
   * Fences a request ID on the Daemon before its prompt may go out under a
   * new ID or into the queue. `fenced`: the ID can never be dispatched (fence
   * created, or the receipt was rejected); `stored`: the original reached the
   * Daemon first; `unsupported`: an older Daemon without the endpoint; null:
   * the call failed, nothing may change.
   */
  async function fenceReceipt(sessionKey: string, requestId: string) {
    try {
      const outcome = receiptOutcome(
        await deps.request<unknown>(
          `/api/sessions/${encodeURIComponent(sessionKey)}/prompt-receipts/${encodeURIComponent(requestId)}/abandon`,
          { method: "POST", body: {} },
        ),
      );
      if (outcome.state === "accepted" || outcome.state === "uncertain") return { kind: "stored" as const, outcome };
      if (outcome.state === "failed" && !outcome.unseen) return { kind: "fenced" as const };
      return null;
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 405)) return { kind: "unsupported" as const };
      return null;
    }
  }

  /**
   * Whether the failed request ID may be replaced: "stored" (adopt the
   * receipt), "absent" (provably never dispatched) or "unknown". Uses the
   * fence; an older Daemon falls back to reading the receipt.
   */
  async function resolveIndeterminate(sessionKey: string, requestId: string) {
    const fence = await fenceReceipt(sessionKey, requestId);
    if (fence?.kind === "stored") return { kind: "stored" as const, outcome: fence.outcome };
    if (fence?.kind === "fenced") return { kind: "absent" as const };
    if (fence?.kind !== "unsupported") return { kind: "unknown" as const };
    const stored = await lookupReceipt(sessionKey, requestId);
    if (!stored) return { kind: "unknown" as const };
    if (stored.state === "accepted" || stored.state === "uncertain") return { kind: "stored" as const, outcome: stored };
    return { kind: "absent" as const };
  }

  function adopt(sessionKey: string, key: string, requestId: string, outcome: { state: PendingPrompt["state"]; messageId?: string; unresolved?: boolean }) {
    const entry = find(sessionKey, key);
    if (!entry) return;
    update(sessionKey, key, {
      state: outcome.state,
      messageId: outcome.messageId ?? entry.messageId,
      matchById: entry.matchById && Boolean(outcome.messageId ?? entry.messageId),
      failure: undefined,
      error: undefined,
      unresolved: outcome.unresolved || undefined,
    });
    // One the Daemon no longer follows is read again when its session changes.
    if (outcome.state === "uncertain" && !outcome.unresolved) track(pollReceipt(sessionKey, key, requestId));
  }

  function track(task: Promise<void>) {
    background.add(task);
    void task.finally(() => background.delete(task));
  }

  /**
   * Applies a re-read receipt to an uncertain bubble. Returns false while it
   * stays uncertain: a failed read or an unchanged receipt keeps the bubble,
   * and history reconciliation or the Daemon's settlement decides later.
   */
  function settleUncertain(
    sessionKey: string,
    key: string,
    requestId: string,
    outcome: ReturnType<typeof receiptOutcome> | null,
  ): boolean {
    const entry = find(sessionKey, key);
    if (!entry || entry.requestId !== requestId || entry.state !== "uncertain") return true;
    if (!outcome || outcome.unseen) return false;
    if (outcome.state === "uncertain") {
      // The Daemon no longer follows it: the bubble says so, and polling
      // stops; the session's events still bring a read (recheckReceipts).
      if (!outcome.unresolved) return false;
      if (!entry.unresolved) update(sessionKey, key, { unresolved: true });
      return true;
    }
    if (outcome.state === "failed") {
      // Closed by the Daemon: Native never took it, so a retry under a new
      // ID cannot deliver it twice. "Missing from history" no longer applies.
      update(sessionKey, key, { state: "failed", failure: "definite", error: outcome.error, stale: undefined, unresolved: undefined });
    } else {
      update(sessionKey, key, { state: outcome.state, messageId: outcome.messageId ?? entry.messageId, unresolved: undefined });
    }
    return true;
  }

  async function pollReceipt(sessionKey: string, key: string, requestId: string) {
    for (const delay of RECEIPT_POLL_MS) {
      await deps.sleep(delay);
      const entry = find(sessionKey, key);
      if (!entry || entry.requestId !== requestId || entry.state !== "uncertain") return;
      if (settleUncertain(sessionKey, key, requestId, await lookupReceipt(sessionKey, requestId))) return;
    }
  }

  /**
   * Reads the receipts of a session's uncertain bubbles again. The Daemon
   * settles an uncertain send on its own schedule (its follow-up, or a sweep
   * after a Native restart), long after the polling above may have stopped;
   * the session's events say when something changed. One read per request
   * ID at a time.
   */
  async function recheckReceipts(sessionKey: string) {
    const due = read(sessionKey).pending.filter((p) => p.state === "uncertain" && !rereading.has(p.requestId));
    await Promise.all(
      due.map(async (p) => {
        rereading.add(p.requestId);
        try {
          settleUncertain(sessionKey, p.key, p.requestId, await lookupReceipt(sessionKey, p.requestId));
        } finally {
          rereading.delete(p.requestId);
        }
      }),
    );
  }

  /**
   * POSTs the prompt of a registered bubble and records the receipt. A lost
   * response is checked against the stored receipt before the bubble fails.
   * Throws after marking the bubble failed, so callers can restore drafts.
   */
  async function submitPrompt(
    key: string,
    target: SubmitTarget,
    options: { clearDraft?: boolean; answered?: WaitingTransfer } = {},
  ): Promise<number | undefined> {
    const sessionKey = target.session.key;
    const entry = find(sessionKey, key);
    if (!entry) return undefined;
    const requestId = entry.requestId;
    // A resend of the same request ID repeats the first body exactly (the
    // Daemon replays the stored receipt); only a new ID takes the current
    // epoch/generation.
    // Only the first body asks that the draft be cleared (shared-state-v2).
    // A resend under the same ID repeats it, and the Daemon clears only for
    // the request that stored the receipt; one under a new ID does not ask.
    const body =
      entry.sentBody ??
      withClear(options.clearDraft, buildNativePromptBody({
        text: entry.payload.text,
        requestId,
        session: target.session,
        epoch: target.epoch,
        generation: target.generation,
        attachments: entry.payload.attachments,
        references: entry.payload.references,
        delivery: entry.payload.delivery,
        typed: entry.payload.typed,
      }));
    const posts = (entry.posts ?? 0) + 1;
    update(sessionKey, key, { sentBody: body, posts });
    let outcome: ReturnType<typeof receiptOutcome>;
    let draftRevision: number | undefined;
    try {
      const answer = await deps.request<unknown>(`/api/sessions/${encodeURIComponent(sessionKey)}/prompt`, { method: "POST", body });
      outcome = receiptOutcome(answer);
      const partial = (answer as { partialResults?: unknown } | undefined)?.partialResults;
      if (outcome.state === "accepted" && typeof partial === "number" && partial > 0) deps.partialResults?.(sessionKey, partial);
      const revision = answer && typeof answer === "object" ? (answer as { draftRevision?: unknown }).draftRevision : undefined;
      if (typeof revision === "number" && Number.isFinite(revision) && revision > 0) draftRevision = revision;
    } catch (err) {
      const approval = transferApprovalOf(err);
      const answered = options.answered;
      // The Daemon could not keep the user's answer. The question is still open.
      const unsaved = answered && err instanceof ApiError && err.code === "access-unsaved";
      if (approval || unsaved) {
        // The refusal precedes receipt creation. Keep the complete input
        // off the timeline until the author chooses to send it.
        const cur = read(sessionKey);
        const held = find(sessionKey, key);
        if (held?.requestId === requestId) {
          const open = unsaved ? answered : { id: approval, again: Boolean(answered) };
          write(sessionKey, {
            ...cur, pending: cur.pending.filter((p) => p.key !== key),
            waiting: [...(cur.waiting ?? []), { ...open, entry: held }],
          });
        }
        if (unsaved) throw err;
        return undefined;
      }
      if (posts === 1 && definiteFailure(err) && !entry.chained) {
        update(sessionKey, key, { state: "failed", failure: "definite", error: errorMessage(err) });
        throw err;
      }
      const stored = await lookupReceipt(sessionKey, requestId);
      if (stored && (stored.state === "accepted" || stored.state === "uncertain")) {
        adopt(sessionKey, key, requestId, stored);
        return undefined;
      }
      const definite = stored?.state === "failed" && !stored.unseen;
      update(sessionKey, key, { state: "failed", failure: definite ? "definite" : "indeterminate", error: errorMessage(err) });
      throw err;
    }
    if (outcome.state === "failed") {
      update(sessionKey, key, { state: "failed", failure: "definite", error: outcome.error });
      throw new ApiError(409, outcome.error ?? "전송하지 못했습니다.");
    }
    adopt(sessionKey, key, requestId, outcome);
    // The session's shared draft the Daemon emptied with this prompt.
    return draftRevision;
  }

  /**
   * Before a failed prompt's text may be sent another way (queue): `stored`
   * = it reached the Daemon (bubble adopts the receipt), `absent` = provably
   * not stored, `unknown` = the receipt could not be read.
   */
  async function checkFailed(sessionKey: string, key: string): Promise<"stored" | "absent" | "unknown"> {
    const entry = find(sessionKey, key);
    if (!entry || entry.state !== "failed") return "absent";
    if (entry.failure !== "indeterminate") return "absent";
    const result = await resolveIndeterminate(sessionKey, entry.requestId);
    if (result.kind === "stored") adopt(sessionKey, key, entry.requestId, result.outcome);
    return result.kind;
  }

  /**
   * Re-sends a failed bubble in place (same render key). The same request ID
   * and body are reused unless the Daemon definitely rejected the request or
   * never stored it (then a steer that can no longer be delivered as a steer
   * becomes a plain prompt).
   */
  async function retryPrompt(key: string, target: SubmitTarget, running: boolean) {
    const sessionKey = target.session.key;
    const entry = find(sessionKey, key);
    if (!entry || entry.state !== "failed") return;
    // In flight from here on, before anything is awaited: a second click (or
    // the composer re-sending the restored draft) finds no failed bubble, so
    // the prompt cannot go out twice under two request IDs.
    update(sessionKey, key, { state: "sending" });
    try {
      // A new request ID only when nothing can ever be dispatched under the old
      // one: a definite failure, or the Daemon's fence (a plain "unseen" read
      // is not enough: the original POST may still be on its way to the
      // receipt INSERT). Otherwise the same ID and body are sent again.
      let fresh = entry.failure !== "indeterminate";
      if (!fresh) {
        const result = await resolveIndeterminate(sessionKey, entry.requestId);
        if (result.kind === "stored") {
          update(sessionKey, key, { seq: deps.nextSeq(), steer: running });
          adopt(sessionKey, key, entry.requestId, result.outcome);
          return;
        }
        fresh = result.kind === "absent";
      }
      const delivery = fresh ? (running && entry.payload.delivery === "steer" ? "steer" : undefined) : entry.payload.delivery;
      update(sessionKey, key, {
        requestId: fresh ? deps.resendId(entry.requestId) : entry.requestId,
        chained: fresh || entry.chained,
        sentBody: fresh ? undefined : entry.sentBody,
        posts: fresh ? 0 : entry.posts,
        state: "sending",
        failure: undefined,
        error: undefined,
        stale: undefined,
        messageId: fresh ? undefined : entry.messageId,
        seq: deps.nextSeq(),
        steer: running,
        payload: { ...entry.payload, delivery },
      });
    } catch (err) {
      // Nothing was sent: the bubble is failed again, as it was, and can be retried.
      update(sessionKey, key, { state: "failed", failure: entry.failure, error: entry.error });
      throw err;
    }
    await submitPrompt(key, target);
  }

  /**
   * The ID a failed bubble's prompt goes out under when it leaves another
   * way (the queue) after checkFailed found it absent: the one a resend from
   * another tab that held the same request uses, so the Daemon delivers it
   * once whichever way arrives first.
   */
  function nextRequestId(sessionKey: string, key: string): string | undefined {
    const entry = find(sessionKey, key);
    return entry ? deps.resendId(entry.requestId) : undefined;
  }

  function forgetTransfer(sessionKey: string, id: string) {
    const cur = read(sessionKey);
    write(sessionKey, { ...cur, waiting: cur.waiting?.filter((t) => t.id !== id) });
  }

  /**
   * Sends a message that waits, with the user's answer. Without one the Daemon
   * asks about it anew. Reports whether it went out: it waits again when
   * something has changed since the question.
   */
  async function sendWaiting(id: string, target: SubmitTarget, consent?: SendConsent): Promise<boolean> {
    const session = target.session.key;
    const cur = read(session);
    const held = cur.waiting?.find((t) => t.id === id);
    if (!held) return false;
    const entry = { ...held.entry, sentBody: answeredBody(held, target, consent), posts: 0, seq: deps.nextSeq() };
    // Claim synchronously so two panes cannot submit a second copy.
    write(session, { ...cur, waiting: cur.waiting?.filter((t) => t !== held), pending: [...cur.pending, entry] });
    await submitPrompt(entry.key, target, { answered: consent && held });
    return !read(session).waiting?.some((t) => t.entry.key === entry.key);
  }

  /** Resolves when background receipt polling has finished (tests). */
  async function settled() {
    while (background.size > 0) await Promise.all([...background]);
  }

  return {
    read,
    subscribe,
    update,
    beginPrompt,
    restoreFailed,
    submitPrompt,
    sendWaiting,
    forgetTransfer,
    retryPrompt,
    checkFailed,
    nextRequestId,
    recheckReceipts,
    discardPending,
    wasResolved,
    dropSession,
    heldSessions,
    reconcileSessionPending,
    settled,
  };
}

// A POST, its receipt checks and any retry must all see the same store.
// Keep one set of closures per Native store so even a late response settles
// the original bubble. Public session and request IDs stay unchanged.
type PendingStore = ReturnType<typeof createPendingStore>;
const stores = new Map<string, PendingStore>();

function storeFor(sessionKey: string, scope = sessionScope(sessionKey)) {
  let store = stores.get(scope);
  if (!store) {
    store = createPendingStore({
      request: (url, options) => api(url, { ...options, sessionStore: scope }),
      sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
      newId: newRequestID,
      resendId: resendRequestID,
      nextSeq: nextTailSeq,
      partialResults: (session, count) => {
        if (sessionScope(session) === scope) toast(`세션 결과 ${count}개는 앞부분만 전달했습니다.`, "info", "256 KiB 한도에 따라 생략 표시를 함께 보냈습니다.");
      },
    });
    stores.set(scope, store);
  }
  return store;
}

export const beginPrompt: PendingStore["beginPrompt"] = (s, init) => storeFor(s).beginPrompt(s, init);
export const restoreFailed: PendingStore["restoreFailed"] = (s, id, text) => storeFor(s).restoreFailed(s, id, text);
export const submitPrompt: PendingStore["submitPrompt"] = (key, target, options) =>
  storeFor(target.session.key).submitPrompt(key, target, options);
export const retryPrompt: PendingStore["retryPrompt"] = (key, target, running) =>
  storeFor(target.session.key).retryPrompt(key, target, running);
export const sendWaiting: PendingStore["sendWaiting"] = (id, target, consent) =>
  storeFor(target.session.key).sendWaiting(id, target, consent);
export const forgetTransfer: PendingStore["forgetTransfer"] = (key, id) => storeFor(key).forgetTransfer(key, id);
export const checkFailed: PendingStore["checkFailed"] = (s, key) => storeFor(s).checkFailed(s, key);
export const nextRequestId: PendingStore["nextRequestId"] = (s, key) => storeFor(s).nextRequestId(s, key);
export const recheckReceipts: PendingStore["recheckReceipts"] = (s) => storeFor(s).recheckReceipts(s);
export const discardPending: PendingStore["discardPending"] = (s, key) => storeFor(s).discardPending(s, key);
export const wasResolved = (s: string, key: string, scope?: string) => storeFor(s, scope).wasResolved(s, key);
export const reconcileSessionPending: PendingStore["reconcileSessionPending"] = (s, rows, after) =>
  storeFor(s).reconcileSessionPending(s, rows, after);

keepsSessionState({
  name: "pending prompts", partitioned: true,
  drop: (key) => stores.get(sessionScope(key))?.dropSession(key),
  sessions: () => [...stores].flatMap(([scope, store]) => store.heldSessions().filter((s) => sessionScope(s) === scope)),
});

// The writer alone has the original draft and attachment bytes. Do not
// silently reload a stale bundle while it still owns an unsent transfer.
export function hasUnsentTransfers(): boolean {
  return Array.from(stores.values()).some((store) => store.heldSessions().some((key) => store.read(key).waiting?.length));
}

export function getPendingPrompts(sessionKey: string, scope?: string): SessionPending {
  return storeFor(sessionKey, scope).read(sessionKey);
}

export function onPendingChange(sessionKey: string, fn: () => void) {
  const scope = sessionScope(sessionKey);
  return storeFor(sessionKey).subscribe(sessionKey, () => {
    if (sessionScope(sessionKey) === scope) fn();
  });
}

export function usePendingPrompts(sessionKey: string): SessionPending {
  const store = storeFor(sessionKey);
  const sub = useCallback((fn: () => void) => store.subscribe(sessionKey, fn), [sessionKey, store]);
  return useSyncExternalStore(sub, () => store.read(sessionKey));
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
    // A session's result goes to Native as a file, and shows as one.
    const id = r.workspace ? `reference-${r.kind}-${r.workspace}-${r.value}` : `reference-${r.kind}-${r.value}`;
    parts.push({ id, kind: r.kind === "session" ? "file" : r.kind, name: r.label ?? r.value });
  }
  return parts;
}
