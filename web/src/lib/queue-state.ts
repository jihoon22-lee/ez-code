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
      reason: item.state === "checking" ? "전달 여부를 확인하고 있습니다" : undefined,
      canResume: false,
      canEdit: false,
      canRemove: false,
      canMove: false,
    };
  }
  if (item.state === "blocked") {
    return {
      phase: "stopped",
      label: "중단됨",
      reason: "전달하지 못했습니다. 편집해서 다시 보내거나 삭제하세요.",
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

/** True while the Daemon may change the queue without a session status change. */
export function queueNeedsPolling(views: QueueItemView[], running: boolean): boolean {
  return views.some((v) => v.phase === "sending" || (v.phase === "waiting" && !running));
}

/**
 * Request ID for adding `text` to the queue. The Daemon dedupes an add per
 * ID (and answers a lost add that was already delivered from its receipt), so
 * resending the same text after an ambiguous failure must reuse the ID.
 */
export function queueAddId(previous: { text: string; id: string } | null, text: string, mint: () => string): string {
  return previous && previous.text === text ? previous.id : mint();
}
