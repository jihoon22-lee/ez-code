// The composer's plain send, apart from the component so it can be tested
// without a DOM: the text leaves the composer when the send starts and comes
// back when the Daemon refuses it (a 409 while the session runs, or while an
// earlier prompt is still on its way), with the Daemon's sentence shown.
import { ApiError } from "../lib/api";
import { useAppStore } from "./app-store";
import { toast } from "./toast-store";
import { sessionScope } from "./session-storage";
import { restoreInactiveDraft } from "./ui/drafts";
import { useUI } from "./ui-store";
import { withheldQueueTexts } from "./withheld-queue-texts";

/**
 * Runs `submit` for a prompt whose text `sent` was already taken out of the
 * session's composer. On failure the text goes back, unless the user has
 * typed something new meanwhile; `onRestore` puts back what else was taken
 * (attachments, references). The failure is rethrown for the caller.
 *
 * A plain prompt is sent only while the page shows the session idle. When the
 * Daemon refuses it because the session runs, the page is behind: `catchUp`
 * reads the state, which brings the row and with it the composer's choice
 * between the queue and immediate delivery. Only the Daemon's code says so;
 * the sentence is the user's.
 */
export async function sendTakenDraft(
  sessionKey: string,
  sent: string,
  submit: () => Promise<void>,
  onRestore: () => void,
  catchUp: () => void = () => void useAppStore.getState().refreshState(),
): Promise<void> {
  const scope = sessionScope(sessionKey);
  try {
    await submit();
  } catch (err) {
    if (restoreInactiveDraft(sessionKey, scope, sent)) {
      // The caller's saved attachments and receipt link also target scope.
      onRestore();
      throw err;
    }
    const ui = useUI.getState();
    if (!ui.drafts[sessionKey]) ui.setDraft(sessionKey, sent);
    onRestore();
    if (err instanceof ApiError && err.code === "session-running") catchUp();
    throw err;
  }
}

/**
 * After a plain send failed: whether the same text goes to the queue by
 * itself. Only when the Daemon names the refusal as a running session, the
 * page showed that session idle, and the user's choice for a running session
 * is the queue. Immediate delivery is not done on the user's behalf: it puts
 * the text into a turn the user did not know was under way. Any other 409,
 * and the same sentence without the code, is shown and nothing more.
 *
 * `untouched` says the composer holds exactly what was refused. What the
 * user typed or attached while the request was out is not what was sent, and
 * queueing would take it out of the composer with it.
 */
export function queuesAfterRefusal(err: unknown, shownRunning: boolean, runningSendMode: "queue" | "steer", untouched: boolean): boolean {
  return untouched && !shownRunning && runningSendMode === "queue" && err instanceof ApiError && err.code === "session-running";
}

/** The toast for a send that failed: the Daemon's own sentence when it gave one. */
export function toastSendFailure(err: unknown) {
  toast("전송 실패", "error", err instanceof ApiError ? err.message : undefined);
}

/**
 * After a queue add whose outcome is unknown that could not be kept for
 * settling (too many are kept already): the text goes back into the
 * composer, unless the user has typed something new meanwhile. The Daemon
 * may have queued it, so it is held back from the drafts shared with this
 * user's other devices until the user changes or sends it
 * (store/withheld-queue-texts.ts).
 */
export function putBackUnfollowedQueueText(sessionKey: string, text: string) {
  const ui = useUI.getState();
  if (ui.drafts[sessionKey]) return;
  // Before the draft is written: the sync it starts finds the text held back.
  withheldQueueTexts.hold(sessionKey, text);
  ui.setDraft(sessionKey, text);
}
