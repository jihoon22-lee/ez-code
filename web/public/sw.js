// ez-code service worker: it shows the Daemon's push notifications and, when
// one is clicked, opens its session. It does nothing else: no fetch handler
// and no cache, so pages and API calls always go to the network, and an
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
 * Without the old subscription the row cannot be named, and nothing is
 * registered by itself: the settings then show push off, as before. A
 * refusal (the row was removed meanwhile, or a Daemon that does not know
 * `replaces`) leaves the same.
 */
async function resubscribe(old, given) {
  if (!old || typeof old.endpoint !== "string" || !old.endpoint) return;
  const manager = self.registration.pushManager;
  let next = given || (await manager.getSubscription());
  if (!next) {
    const key = (old.options && old.options.applicationServerKey) || (await daemonKey());
    if (!key) return;
    next = await manager.subscribe({ userVisibleOnly: true, applicationServerKey: key });
  }
  if (next.endpoint === old.endpoint) return;
  await self.fetch("/api/push/devices", {
    method: "PUT",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ...next.toJSON(), replaces: old.endpoint }),
  });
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

/** Brings an ez-code window forward and tells it which session to show; opens a window when none is open. */
async function openSession(data) {
  const session = typeof data.session === "string" ? data.session : "";
  const windows = (await self.clients.matchAll({ type: "window", includeUncontrolled: true })).filter((c) => sameOrigin(c.url));
  const client = windows.find((c) => c.focused) || windows[0];
  if (client) {
    try {
      await client.focus();
    } catch {
      // The browser may refuse to focus; the window still opens the session.
    }
    client.postMessage({ type: OPEN_SESSION, session });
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
