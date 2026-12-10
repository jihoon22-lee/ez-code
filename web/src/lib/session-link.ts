// A push notification opens its session. With no ez-code window open, the
// service worker opens one at the payload's url, `/?session=<key>`; with one
// open, it focuses it and posts `{type: "ez-open-session", session}`
// (web/public/sw.js, notificationclick).
//
// The parameter is taken off the address as soon as the app starts, so a
// reload or a bookmark does not open the session again, and the session is
// opened once the first snapshot is in: sub-agent sessions open in their
// root's tab, which takes the session list.

/** The message type sw.js posts to an open window. */
export const OPEN_SESSION_MESSAGE = "ez-open-session";
const PARAM = "session";

/**
 * Takes `?session=<key>` off the address (history.replaceState; the other
 * parameters and the hash stay) and returns the key, "" when there is none.
 */
export function takeSessionParam(location: { readonly href: string }, history: Pick<History, "replaceState" | "state">): string {
  let url: URL;
  try {
    url = new URL(location.href);
  } catch {
    return "";
  }
  if (!url.searchParams.has(PARAM)) return "";
  const key = (url.searchParams.get(PARAM) ?? "").trim();
  url.searchParams.delete(PARAM);
  history.replaceState(history.state, "", url.pathname + url.search + url.hash);
  return key;
}

let linked = "";

/** At start: keeps the session the address names (and takes it off the address). */
export function captureSessionLink(location: { readonly href: string }, history: Pick<History, "replaceState" | "state">) {
  linked = takeSessionParam(location, history) || linked;
}

/** The session captured at start, once: "" afterwards. */
export function claimSessionLink(): string {
  const key = linked;
  linked = "";
  return key;
}

/** The session of an `ez-open-session` message; "" for any other message (and for a test push, which has none). */
export function sessionOfMessage(data: unknown): string {
  if (!data || typeof data !== "object") return "";
  const { type, session } = data as { type?: unknown; session?: unknown };
  return type === OPEN_SESSION_MESSAGE && typeof session === "string" ? session.trim() : "";
}

/**
 * Calls `open` with the session of each `ez-open-session` message the
 * service worker posts (`container` is navigator.serviceWorker; absent on an
 * insecure page). Returns the function that stops listening.
 */
export function listenForSessionMessages(container: EventTarget | null | undefined, open: (key: string) => void): () => void {
  if (!container) return () => {};
  const onMessage = (event: Event) => {
    const key = sessionOfMessage((event as MessageEvent).data);
    if (key) open(key);
  };
  container.addEventListener("message", onMessage);
  return () => container.removeEventListener("message", onMessage);
}
