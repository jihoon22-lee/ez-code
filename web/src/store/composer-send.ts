// The composer's plain send, apart from the component so it can be tested
// without a DOM: the text leaves the composer when the send starts and comes
// back when the Daemon refuses it (a 409 while the session runs, or while an
// earlier prompt is still on its way), with the Daemon's sentence shown.
import { ApiError } from "../lib/api";
import { toast } from "./toast-store";
import { useUI } from "./ui-store";

/**
 * Runs `submit` for a prompt whose text `sent` was already taken out of the
 * session's composer. On failure the text goes back, unless the user has
 * typed something new meanwhile; `onRestore` puts back what else was taken
 * (attachments, references). The failure is rethrown for the caller.
 */
export async function sendTakenDraft(sessionKey: string, sent: string, submit: () => Promise<void>, onRestore: () => void): Promise<void> {
  try {
    await submit();
  } catch (err) {
    const ui = useUI.getState();
    if (!ui.drafts[sessionKey]) ui.setDraft(sessionKey, sent);
    onRestore();
    throw err;
  }
}

/** The toast for a send that failed: the Daemon's own sentence when it gave one. */
export function toastSendFailure(err: unknown) {
  toast("전송 실패", "error", err instanceof ApiError ? err.message : undefined);
}
