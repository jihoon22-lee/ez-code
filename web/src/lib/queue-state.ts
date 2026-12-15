import { ApiError } from "./api";
import { receiptOutcome } from "./conversation-state";
import type { QueueItem } from "./types";

// What a queued follow-up prompt is doing, derived from the row the Daemon
// returns. The Daemon only sends a waiting row bound to its current process
// generation and the Provider's current epoch, so after either restarts the
// row is stuck until the user re-confirms it (resume rebinds it). Nothing is
// re-sent automatically after a restart.

export type QueuePhase = "waiting" | "sending" | "stopped";

export interface QueueItemView {
  phase: QueuePhase;
  label: string;
  reason?: string;
  /** "다시 보내기": rebind to the current Daemon/Provider (resume). */
  canResume: boolean;
  /** "편집": take the text back into the composer (remove). */
  canEdit: boolean;
  canRemove: boolean;
  canMove: boolean;
  /** Waiting, but held back by a stopped row ahead of it. */
  heldBack?: boolean;
}

export interface QueueContext {
  generation: string;
  providerEpoch?: string;
  providerOnline: boolean;
}

export function queueItemView(item: QueueItem, ctx: QueueContext): QueueItemView {
  if (item.state === "sending" || item.state === "checking") {
    return {
      phase: "sending",
      label: "보내는 중",
      reason:
        item.state === "checking"
          ? "전달 여부를 확인하고 있습니다. 지금 삭제해도 이미 전달된 프롬프트는 취소되지 않습니다."
          : undefined,
      canResume: false,
      // Never taken back into the composer: it may already have been sent.
      canEdit: false,
      // The Daemon refuses only the row it is dispatching at this moment, so
      // a row left in either state can always be cleared by the user.
      canRemove: true,
      canMove: false,
    };
  }
  if (item.state === "blocked") {
    return {
      phase: "stopped",
      label: "중단됨",
      reason:
        item.reason === "choices"
          ? "이 세션의 모델이나 Agent 모드를 더 이상 사용할 수 없어 보내지 못했습니다. 모드를 바꾼 뒤 편집해서 다시 보내거나 삭제하세요."
          : item.reason === "workspace"
            ? "이 세션의 작업 경로를 확인할 수 없어 보내지 못했습니다. 작업 경로 등록을 확인한 뒤 편집해서 다시 보내거나 삭제하세요."
            : item.reason === "scope"
              ? "이 세션에 Project 경계 규칙을 적용했는지 확인하지 못해 보내지 않았습니다. Provider 상태를 확인한 뒤 편집해서 다시 보내거나 삭제하세요."
              : "전달하지 못했습니다. 편집해서 다시 보내거나 삭제하세요.",
      canResume: false,
      canEdit: true,
      canRemove: true,
      canMove: false,
    };
  }
  if (item.state !== "waiting") {
    return { phase: "stopped", label: "중단됨", canResume: false, canEdit: false, canRemove: true, canMove: false };
  }
  const daemonRestarted = Boolean(ctx.generation) && item.generation !== ctx.generation;
  const providerRestarted = Boolean(ctx.providerEpoch) && item.epoch !== ctx.providerEpoch;
  if (daemonRestarted || providerRestarted) {
    return {
      phase: "stopped",
      label: "중단됨",
      reason: daemonRestarted
        ? "Daemon이 다시 시작되어 자동 전송을 멈췄습니다."
        : "Provider가 다시 시작되어 자동 전송을 멈췄습니다.",
      canResume: ctx.providerOnline,
      canEdit: true,
      canRemove: true,
      canMove: true,
    };
  }
  return {
    phase: "waiting",
    label: "대기 중",
    reason: ctx.providerOnline ? undefined : "Provider 연결을 기다리고 있습니다",
    canResume: false,
    canEdit: true,
    canRemove: true,
    canMove: true,
  };
}

/**
 * Views for a session's queue in Daemon order. The Daemon only ever drains
 * the first row, so a stopped first row holds back every row behind it:
 * those say so instead of a plain "대기 중".
 */
export function queueViews(items: readonly QueueItem[], ctx: QueueContext): QueueItemView[] {
  const views = items.map((item) => queueItemView(item, ctx));
  if (views.length > 1 && views[0].phase === "stopped") {
    for (let i = 1; i < views.length; i++) {
      if (views[i].phase !== "waiting") continue;
      views[i] = {
        ...views[i],
        heldBack: true,
        reason: "앞 항목이 중단되어 기다리고 있습니다. 앞 항목을 다시 보내거나 편집·삭제하세요.",
      };
    }
  }
  return views;
}

/**
 * True only while the Daemon can change the queue without a session status
 * change: a row is being sent, or the first row is bound, waiting and can be
 * drained now (idle session, Provider online). A stuck first row, a held-back
 * row or an offline Provider never changes on its own.
 */
export function queueNeedsPolling(
  views: readonly QueueItemView[],
  { running, providerOnline }: { running: boolean; providerOnline: boolean },
): boolean {
  if (views.some((v) => v.phase === "sending")) return true;
  const head = views[0];
  return Boolean(head && head.phase === "waiting" && !running && providerOnline);
}

export interface QueueDeps {
  request<T>(url: string, options?: { method?: string; body?: unknown }): Promise<T>;
  newId(): string;
}

/**
 * Outcome of adding a prompt to the queue:
 * - queued: the row is in the queue (it will be sent from there);
 * - delivered: the row was already drained and sent;
 * - absent: provably never stored, and its ID is fenced so it never can be;
 * - rejected: the Daemon refused it (definite 4xx);
 * - unknown: could not be established (Daemon unreachable or too old).
 * Only absent and rejected may put the text back into the composer.
 */
export type QueueAddOutcome = "queued" | "delivered" | "absent" | "rejected" | "unknown";

function definiteRejection(err: unknown) {
  return err instanceof ApiError && err.status >= 400 && err.status < 500 && err.status !== 408 && err.status !== 429;
}

async function listIds(deps: QueueDeps, sessionKey: string): Promise<Set<string> | null> {
  try {
    const raw = await deps.request<unknown>(`/api/sessions/${encodeURIComponent(sessionKey)}/queue`);
    const rows = Array.isArray(raw) ? (raw as QueueItem[]) : [];
    return new Set(rows.map((r) => r.id));
  } catch {
    return null;
  }
}

/**
 * Establishes what became of an add whose answer was lost. Reads the queue
 * first; if the row is not there, fences the ID on the Daemon (after which no
 * add or send can use it) and reads the receipt and the queue once more, so
 * an add still in flight is either visible in the queue or refused.
 */
export async function resolveQueueAdd(deps: QueueDeps, sessionKey: string, id: string): Promise<QueueAddOutcome> {
  const before = await listIds(deps, sessionKey);
  // Fence only once the row is known not to be there: fencing a stored,
  // waiting row would make its drain fail (blocked).
  if (!before) return "unknown";
  if (before.has(id)) return "queued";
  let fence: ReturnType<typeof receiptOutcome>;
  try {
    fence = receiptOutcome(
      await deps.request<unknown>(
        `/api/sessions/${encodeURIComponent(sessionKey)}/prompt-receipts/${encodeURIComponent(id)}/abandon`,
        { method: "POST", body: {} },
      ),
    );
  } catch {
    return "unknown";
  }
  if (fence.state === "accepted") return "delivered";
  if (fence.state !== "uncertain" && (fence.state !== "failed" || fence.unseen)) return "unknown";
  // Abandoned/rejected: an add still in flight shows up in the queue.
  // Uncertain: a send is in progress, and its row stays listed until accepted.
  const after = await listIds(deps, sessionKey);
  if (!after) return "unknown";
  if (after.has(id)) return "queued";
  return fence.state === "uncertain" ? "delivered" : "absent";
}

/**
 * Adds `text` to the queue under a fresh request ID (never reused: the
 * outcome of every attempt is settled before the text can be added again)
 * and settles an ambiguous failure through resolveQueueAdd.
 */
export async function addToQueue(
  deps: QueueDeps,
  sessionKey: string,
  text: string,
  body: (id: string) => unknown,
  // The ID of a request this text already went out under once (see
  // nextRequestId in store/pending-prompts.ts); a new one otherwise.
  id: string = deps.newId(),
): Promise<{ outcome: QueueAddOutcome; id: string; error?: unknown }> {
  try {
    await deps.request(`/api/sessions/${encodeURIComponent(sessionKey)}/queue`, { method: "POST", body: body(id) });
    return { outcome: "queued", id };
  } catch (error) {
    if (definiteRejection(error)) return { outcome: "rejected", id, error };
    return { outcome: await resolveQueueAdd(deps, sessionKey, id), id, error };
  }
}

/**
 * After 편집's remove (`failure` null = it succeeded), whether its text goes
 * back into the composer:
 * - a definite answer (404/409: the Daemon claimed, sent or changed the row)
 *   never restores it;
 * - after a lost answer, only a row that is gone and has no receipt for its
 *   ID was removed by us (a drained row has a receipt before it disappears);
 *   an accepted or uncertain receipt means it was delivered.
 */
export async function settleEditRemove(
  deps: QueueDeps,
  sessionKey: string,
  id: string,
  failure: unknown | null,
): Promise<"restore" | "keep" | "delivered"> {
  if (failure === null) return "restore";
  if (definiteRejection(failure)) return "keep";
  const listed = await listIds(deps, sessionKey);
  if (!listed || listed.has(id)) return "keep";
  let receipt: ReturnType<typeof receiptOutcome>;
  try {
    receipt = receiptOutcome(
      await deps.request<unknown>(`/api/sessions/${encodeURIComponent(sessionKey)}/prompt-receipts/${encodeURIComponent(id)}`),
    );
  } catch {
    return "keep";
  }
  if (receipt.state === "accepted" || receipt.state === "uncertain") return "delivered";
  return "restore";
}
