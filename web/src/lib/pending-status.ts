/** Delivery state of a prompt the pane shows before history holds it. */
export type PendingState = "sending" | "accepted" | "uncertain" | "failed";

/** What else is known about a prompt whose delivery is uncertain. */
export interface PendingKnown {
  /** The Daemon no longer follows it (prompt-receipt-unresolved-v1): nothing will settle it by itself. */
  unresolved?: boolean;
  /** A Native command: it carries no message ID, so the Provider cannot be asked about it. */
  command?: boolean;
}

/** Text of a prompt's delivery state (bubble and the transcript's live region). */
export function pendingStatusLabel(state: PendingState, steer: boolean, stale: boolean, error?: string, known: PendingKnown = {}) {
  if (state === "failed") return `전송 실패${error ? ` · ${error}` : ""}`;
  // The Daemon asked as long as it could; whether it arrived is for the
  // user to see in the conversation.
  if (state === "uncertain" && known.unresolved) {
    return `${known.command ? "명령이 실행됐는지" : "Provider가 받았는지"} 확인할 수 없습니다 · 대화 기록을 확인하세요`;
  }
  // Before "missing from history": while the Daemon has not said whether the
  // prompt reached the Provider, it may still arrive.
  if (state === "uncertain") return stale ? "전달 확인 중… · 아직 대화 기록에 없습니다" : "전달 확인 중…";
  if (stale) return "대화 기록에 없습니다 · Provider가 처리하지 않았을 수 있습니다";
  if (state === "sending") return "보내는 중…";
  return steer ? "전달됨 · 현재 응답이 끝나면 반영됩니다" : "전달됨";
}

/**
 * Whether a prompt missing from history may be sent again. Not while its
 * delivery is unknown: the first copy can still land, and the second would
 * go out under a new request ID.
 */
export function pendingOffersResend(state: PendingState, stale: boolean): boolean {
  return stale && state === "accepted";
}
