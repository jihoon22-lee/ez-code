// This browser's push endpoint, kept where the service worker can read it:
// Firefox before 137 fires pushsubscriptionchange without the old
// subscription, and the worker then names the Daemon's row by this endpoint
// (web/public/sw.js reads the same cache and key). The Cache API holds no
// response the app serves: one entry, the endpoint as text. The endpoint is a
// capability URL: it is never logged or shown.

export const PUSH_ENDPOINT_CACHE = "ez-push-endpoint";
export const PUSH_ENDPOINT_KEY = "/ez-push-endpoint";

/** Stores the endpoint, or removes it (null). Never throws: without it only the replacement is lost. */
export async function rememberPushEndpoint(endpoint: string | null): Promise<void> {
  try {
    if (typeof caches === "undefined") return;
    const cache = await caches.open(PUSH_ENDPOINT_CACHE);
    if (endpoint) await cache.put(PUSH_ENDPOINT_KEY, new Response(endpoint, { headers: { "Content-Type": "text/plain" } }));
    else await cache.delete(PUSH_ENDPOINT_KEY);
  } catch {
    // Storage refused (private mode, quota): the worker falls back to the event's own subscription.
  }
}
