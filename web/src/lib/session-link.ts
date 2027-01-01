// A push notification opens what it is about: its session, or the Provider that
// stopped. With no ez-code window open, the service worker opens one at the
// payload's url, an address like any other (store/route.ts); with one open, it
// focuses it and posts `{type: "ez-open-session", session, url}`
// (web/public/sw.js, notificationclick).
import { parseRoute, type Route } from "../store/route";

/** The message type sw.js posts to an open window. */
export const OPEN_SESSION_MESSAGE = "ez-open-session";

/** The screen an `ez-open-session` message leads to; null for any other message (and for a test push, which has none). */
export function routeOfMessage(data: unknown): Route | null {
  if (!data || typeof data !== "object") return null;
  const { type, session, url } = data as { type?: unknown; session?: unknown; url?: unknown };
  if (type !== OPEN_SESSION_MESSAGE) return null;
  const key = typeof session === "string" ? session.trim() : "";
  // A worker from before v0.15.0 names the session only.
  return (typeof url === "string" ? parseRoute(url) : null) ?? (key ? { view: "session", session: key } : null);
}

/**
 * Calls `open` with the screen of each `ez-open-session` message the
 * service worker posts (`container` is navigator.serviceWorker; absent on an
 * insecure page). Returns the function that stops listening.
 */
export function listenForLinks(container: EventTarget | null | undefined, open: (route: Route) => void): () => void {
  if (!container) return () => {};
  const onMessage = (event: Event) => {
    const route = routeOfMessage((event as MessageEvent).data);
    if (route) open(route);
  };
  container.addEventListener("message", onMessage);
  return () => container.removeEventListener("message", onMessage);
}
