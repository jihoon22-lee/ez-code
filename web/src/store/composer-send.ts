// The composer's plain send, apart from the component so it can be tested
// without a DOM: the text leaves the composer when the send starts and comes
// back when the Daemon refuses it (a 409 while the session runs, or while an
// earlier prompt is still on its way), with the Daemon's sentence shown.
import { ApiError } from "../lib/api";
import { useAppStore } from "./app-store";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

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
  try {
    await submit();
  } catch (err) {
    const ui = useUI.getState();
    if (!ui.drafts[sessionKey]) ui.setDraft(sessionKey, sent);
    onRestore();
    if (err instanceof ApiError && err.code === "session-running") catchUp();
    throw err;
  }
}

/** The toast for a send that failed: the Daemon's own sentence when it gave one. */
export function toastSendFailure(err: unknown) {
  toast("전송 실패", "error", err instanceof ApiError ? err.message : undefined);
}
