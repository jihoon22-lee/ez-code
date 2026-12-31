import type { PendingEntry } from "./pending-prompts";

// Only the browser which held the original prompt can resume it. A paired
// browser can approve or reject the batch without inheriting that draft.
export interface WaitingTransfer {
  id: string;
  entry: PendingEntry;
  /** The user has answered before, about something that was different by then. */
  again?: boolean;
}

/** What the user answers with the message (internal/ade/boundary_transfers.go): for it alone, or for these Projects from now on. */
export type SendConsent = "once" | "remember";

/**
 * The body that was refused, now with the user's answer. Without one the Daemon
 * looks at the message anew. Nothing is stored under its request ID yet, so it
 * goes to the Provider as the page knows it now.
 */
export function answeredBody(
  { id, entry }: WaitingTransfer,
  now: { epoch: string; generation: string },
  consent?: SendConsent,
): Record<string, unknown> {
  const first = entry.sentBody;
  if (!first || first.requestId !== entry.requestId || !first.native) throw new Error("전달 요청 원문을 찾을 수 없습니다.");
  // The user may have written a new draft while the question was open.
  const { clearDraft: _clear, ...body } = first;
  const { grants: _grants, consent: _consent, ...native } = first.native as Record<string, unknown>;
  return { ...body, epoch: now.epoch, generation: now.generation, native: consent ? { ...native, grants: [id], consent } : native };
}
