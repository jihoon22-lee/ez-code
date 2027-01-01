// A push notification opens its session. With no ez-code window open, the
// service worker opens one at the payload's url, `/?session=<key>`, an address
// like any other (store/route.ts); with one open, it focuses it and posts
// `{type: "ez-open-session", session}` (web/public/sw.js, notificationclick).

/** The message type sw.js posts to an open window. */
export const OPEN_SESSION_MESSAGE = "ez-open-session";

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
