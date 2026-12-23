// An end the user is looking at is no news. While a conversation is on screen
// in a window that is visible and has the focus, the end of its work counts as
// looked at. The Daemon is told, and tells the other browsers.
import { api } from "../lib/api";
import { endsAreSeenWhen, progressOf, progressSeen } from "./progress";
import { keepsSessionState } from "./session-lifecycle";

let shown: readonly string[] = [];
/** The newest end the Daemon was told of, per session. */
const told = new Map<string, number>();

keepsSessionState({ name: "seen ends", drop: (key) => void told.delete(key), sessions: () => told.keys() });

function attended(): boolean {
  return document.visibilityState === "visible" && document.hasFocus();
}

function tell(key: string, ended: number) {
  if ((told.get(key) ?? 0) >= ended) return;
  told.set(key, ended);
  api(`/api/sessions/${encodeURIComponent(key)}/seen`, { method: "POST", body: { ended } }).catch(() => {
    // The next state shows it as news again, and it is told again.
    if (told.get(key) === ended) told.delete(key);
  });
}

endsAreSeenWhen((key, ended) => {
  if (!shown.includes(key) || !attended()) return false;
  tell(key, ended);
  return true;
});

/** The user has looked at how these sessions ended. */
export function seeEnds(keys: readonly string[]) {
  for (const key of keys) {
    const { state, ended } = progressOf(key);
    if ((state === "done" || state === "failed") && ended) tell(key, ended);
  }
  progressSeen(keys);
}

/** Says which conversations are on screen, until the returned function is called. */
export function conversationsShown(keys: readonly string[]): () => void {
  const look = () => {
    if (attended()) seeEnds(shown);
  };
  shown = keys;
  look();
  window.addEventListener("focus", look);
  document.addEventListener("visibilitychange", look);
  return () => {
    window.removeEventListener("focus", look);
    document.removeEventListener("visibilitychange", look);
    shown = [];
  };
}
