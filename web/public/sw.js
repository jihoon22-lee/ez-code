// ez-code service worker: it shows the Daemon's push notifications and, when
// one is clicked, opens what it is about, and hands the Daemon a subscription the
// browser replaced. No fetch handler and no cached response (the Cache API
// holds only this browser's endpoint), so pages and API calls always go to
// the network, and an
// ez-code without this file (after a rollback) opens exactly as before.
// Registered only when the user turns push on in Settings.
"use strict";

const ICON = "/icon-192.png";
const OPEN_SESSION = "ez-open-session";

// Shown when a push carries no payload this worker can read: a browser
// expects every push to show a notification.
const GENERIC = { title: "ez-code", body: "새 알림이 있습니다.", tag: "", session: "", url: "/" };

self.addEventListener("install", () => {
  self.skipWaiting();
});

self.addEventListener("activate", (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener("push", (event) => {
  const message = readPayload(event.data) || GENERIC;
  const options = { body: message.body, data: { url: message.url, session: message.session }, icon: ICON };
  // The tags are the ones of the page's own notifications, so each replaces the other.
  if (message.tag) options.tag = message.tag;
  event.waitUntil(self.registration.showNotification(message.title, options));
});

// The push service replaced this browser's subscription (Firefox does when
// one expires). The Daemon's row is for the old endpoint: hand it the new
// subscription with the old endpoint, so the row keeps its name and alerts.
self.addEventListener("pushsubscriptionchange", (event) => {
  event.waitUntil(resubscribe(event.oldSubscription || null, event.newSubscription || null).catch(() => {}));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(openSession(event.notification.data || {}));
});

/**
 * The row is named by the old endpoint: the event's old subscription, or
 * the endpoint the page stored (Firefox before 137 gives the event neither
 * subscription). Without either, nothing is registered by itself: the
 * settings then show push off, as before. A refusal (the row was removed
 * meanwhile, or a Daemon that does not know `replaces`) leaves the same.
 */
async function resubscribe(old, given) {
  const previous = old && typeof old.endpoint === "string" && old.endpoint ? old.endpoint : await storedEndpoint();
  if (!previous) return;
  const manager = self.registration.pushManager;
  let next = given || (await manager.getSubscription());
  if (!next) {
    const key = (old && old.options && old.options.applicationServerKey) || (await daemonKey());
    if (!key) return;
    next = await manager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  }
  if (next.endpoint === previous) return;
  const response = await self.fetch("/api/push/devices", {
    method: "PUT",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ...next.toJSON(), replaces: previous }),
  });
  if (response.ok) await storeEndpoint(next.endpoint);
}

// The page keeps this browser's endpoint here (web/src/lib/push-endpoint-store.ts):
// one entry, the endpoint as text, never a response the app serves. The
// endpoint is a capability URL and is never logged.
const ENDPOINT_CACHE = "ez-push-endpoint";
const ENDPOINT_KEY = "/ez-push-endpoint";

async function endpointStore() {
  return self.caches.open(ENDPOINT_CACHE);
}

async function storedEndpoint() {
  try {
    const entry = await (await endpointStore()).match(ENDPOINT_KEY);
    return entry ? await entry.text() : "";
  } catch {
    return "";
  }
}

async function storeEndpoint(endpoint) {
  try {
    await (await endpointStore()).put(ENDPOINT_KEY, new Response(endpoint, { headers: { "Content-Type": "text/plain" } }));
  } catch {
    // The next change falls back to the event's own subscription.
  }
}

/** The Daemon's public key (raw bytes), or null. */
async function daemonKey() {
  const response = await self.fetch("/api/push", { method: "GET", credentials: "same-origin" });
  if (!response.ok) return null;
  const { publicKey } = await response.json();
  if (typeof publicKey !== "string" || !publicKey) return null;
  const binary = atob(publicKey.replace(/-/g, "+").replace(/_/g, "/").replace(/=+$/, ""));
  return Uint8Array.from(binary, (c) => c.charCodeAt(0)).buffer;
}

/** The Daemon's payload ({v, kind, title, body, tag, session, url}), or null when there is none to read. */
function readPayload(data) {
  let value;
  try {
    value = data ? data.json() : null;
  } catch {
    return null;
  }
  if (!value || typeof value !== "object" || typeof value.title !== "string" || value.title === "") return null;
  const text = (v) => (typeof v === "string" ? v : "");
  return { title: value.title, body: text(value.body), tag: text(value.tag), session: text(value.session), url: text(value.url) || "/" };
}

/** Brings an ez-code window forward and tells it what to show; opens a window there when none is open. */
async function openSession(data) {
  const session = typeof data.session === "string" ? data.session : "";
  const windows = (await self.clients.matchAll({ type: "window", includeUncontrolled: true })).filter((c) => sameOrigin(c.url));
  const client = windows.find((c) => c.focused) || windows[0];
  if (client) {
    try {
      await client.focus();
    } catch {
      // The browser may refuse to focus; the window still opens it.
    }
    // A page from before v0.15.0 reads the session only.
    client.postMessage({ type: OPEN_SESSION, session, url: localPath(data.url) });
    return;
  }
  await self.clients.openWindow(localPath(data.url));
}

function sameOrigin(url) {
  try {
    return new URL(url).origin === self.location.origin;
  } catch {
    return false;
  }
}

/** A path on this origin; anything else becomes "/", so a payload never sends the browser elsewhere. */
function localPath(url) {
  try {
    const target = new URL(typeof url === "string" && url ? url : "/", self.location.origin);
    if (target.origin === self.location.origin) return target.pathname + target.search + target.hash;
  } catch {
    // Not a URL: the start page.
  }
  return "/";
}
