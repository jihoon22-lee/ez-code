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

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  event.waitUntil(openSession(event.notification.data || {}));
});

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
