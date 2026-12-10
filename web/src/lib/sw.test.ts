// web/public/sw.js, run against a stand-in for the service worker's global
// scope (the worker refers to it only as `self`): the listeners it adds, what
// a push shows, and where a click on a notification goes.
import { describe, expect, it, vi } from "vitest";
import source from "../../public/sw.js?raw";
import { OPEN_SESSION_MESSAGE } from "./session-link";

const ORIGIN = "https://ez.example.ts.net";

interface FakeWindow {
  url: string;
  focused: boolean;
  focus: () => Promise<unknown>;
  postMessage: (message: unknown) => void;
}

function windowClient(log: string[], url: string, focused = false, refuseFocus = false): FakeWindow {
  return {
    url,
    focused,
    focus: vi.fn(async () => {
      log.push(`focus ${url}`);
      if (refuseFocus) throw new DOMException("Not allowed to focus a window.", "InvalidAccessError");
    }),
    postMessage: vi.fn((message: unknown) => void log.push(`message ${url} ${JSON.stringify(message)}`)),
  };
}

/** Runs sw.js in a fresh stand-in scope. */
function load(windows: FakeWindow[] = []) {
  const log: string[] = [];
  const listeners = new Map<string, ((event: object) => void)[]>();
  const scope = {
    addEventListener: (type: string, listener: (event: object) => void) => {
      listeners.set(type, [...(listeners.get(type) ?? []), listener]);
    },
    skipWaiting: vi.fn(async () => void log.push("skipWaiting")),
    clients: {
      claim: vi.fn(async () => void log.push("claim")),
      matchAll: vi.fn(async (options: unknown) => {
        log.push(`matchAll ${JSON.stringify(options)}`);
        return windows;
      }),
      openWindow: vi.fn(async (url: string) => {
        log.push(`openWindow ${url}`);
        return null;
      }),
    },
    registration: {
      showNotification: vi.fn(async (title: string, options: NotificationOptions) => void log.push(`show ${title} ${JSON.stringify(options)}`)),
    },
    location: new URL(`${ORIGIN}/sw.js`),
  };
  // Handlers set as properties (self.onfetch = …) are listeners too: record every assignment.
  const assigned: string[] = [];
  const self = new Proxy(scope, {
    set(target, key, value) {
      assigned.push(String(key));
      return Reflect.set(target, key, value);
    },
  });
  new Function("self", source)(self);

  /** Delivers an event to the worker's listeners and waits for what they wait for. */
  async function fire(type: string, event: object = {}) {
    const waits: Promise<unknown>[] = [];
    for (const listener of listeners.get(type) ?? []) listener({ ...event, waitUntil: (p: Promise<unknown>) => void waits.push(p) });
    await Promise.all(waits);
  }
  return { log, listeners, assigned, scope, fire };
}

const pushOf = (payload: unknown) => ({ data: { json: () => payload } });

function click(data: unknown) {
  const notification = { data, close: vi.fn() };
  return { notification };
}

describe("sw.js", () => {
  it("adds exactly install, activate, push and notificationclick: no fetch handler, no cache", () => {
    const { listeners, assigned } = load();
    expect([...listeners.keys()].sort()).toEqual(["activate", "install", "notificationclick", "push"]);
    for (const [type, list] of listeners) expect(list, type).toHaveLength(1);
    expect(assigned).toEqual([]);
    expect(source).not.toMatch(/\bcaches\b|importScripts|respondWith|\bonfetch\b/);
  });

  it("takes over at once: install skips waiting, activate claims the open pages", async () => {
    const { log, fire } = load();
    await fire("install");
    await fire("activate");
    expect(log).toEqual(["skipWaiting", "claim"]);
  });

  it("shows the Daemon's payload: title, body and tag, with its url and session kept for the click", async () => {
    const { scope, fire } = load();
    const session = "provider-v2~ses_abc";
    await fire(
      "push",
      pushOf({
        v: 1,
        kind: "completed",
        title: "ez-code 작업 완료",
        body: '"리팩터링" 세션의 실행이 완료되었습니다.',
        tag: `ez-done-${session}`,
        session,
        url: `/?session=${encodeURIComponent(session)}`,
      }),
    );
    expect(scope.registration.showNotification).toHaveBeenCalledTimes(1);
    expect(scope.registration.showNotification).toHaveBeenCalledWith("ez-code 작업 완료", {
      body: '"리팩터링" 세션의 실행이 완료되었습니다.',
      tag: `ez-done-${session}`,
      data: { url: `/?session=${session}`, session },
      icon: "/icon-192.png",
    });
  });

  it("shows a test push with its tag and no session", async () => {
    const { scope, fire } = load();
    await fire("push", pushOf({ v: 1, kind: "test", title: "ez-code 알림 시험", body: "이 기기로 알림이 도착했습니다.", tag: "ez-test", session: "", url: "/" }));
    expect(scope.registration.showNotification).toHaveBeenCalledWith("ez-code 알림 시험", {
      body: "이 기기로 알림이 도착했습니다.",
      tag: "ez-test",
      data: { url: "/", session: "" },
      icon: "/icon-192.png",
    });
  });

  it("shows a provider push with no session, and a click opens /", async () => {
    const { scope, fire } = load([]);
    const body = "OpenCode · 10분 안에 자동 재시작을 5회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요.";
    await fire("push", pushOf({ v: 1, kind: "provider", title: "ez-code Provider 중단", body, tag: "ez-provider-opencode", session: "", url: "/" }));
    expect(scope.registration.showNotification).toHaveBeenCalledWith("ez-code Provider 중단", {
      body,
      tag: "ez-provider-opencode",
      data: { url: "/", session: "" },
      icon: "/icon-192.png",
    });
    await fire("notificationclick", click({ url: "/", session: "" }));
    expect(scope.clients.openWindow).toHaveBeenCalledWith("/");
  });

  it("still shows a notification for a push it cannot read", async () => {
    const unreadable = [
      { data: null },
      { data: { json: () => JSON.parse("not json") } },
      pushOf("a string"),
      pushOf(null),
      pushOf({ title: "" }),
      pushOf({ title: 5, body: "x" }),
    ];
    for (const event of unreadable) {
      const { scope, fire } = load();
      await fire("push", event);
      expect(scope.registration.showNotification).toHaveBeenCalledWith("ez-code", {
        body: "새 알림이 있습니다.",
        data: { url: "/", session: "" },
        icon: "/icon-192.png",
      });
    }
  });

  it("on a click, closes the notification, focuses an open ez-code window, then tells it the session", async () => {
    const log: string[] = [];
    const open = windowClient(log, `${ORIGIN}/`);
    const sw = load([open]);
    const event = click({ url: "/?session=provider-v2~ses_abc", session: "provider-v2~ses_abc" });
    await sw.fire("notificationclick", event);
    expect(event.notification.close).toHaveBeenCalledTimes(1);
    expect(sw.log).toEqual([`matchAll ${JSON.stringify({ type: "window", includeUncontrolled: true })}`]);
    expect(log).toEqual([
      `focus ${ORIGIN}/`,
      `message ${ORIGIN}/ ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "provider-v2~ses_abc" })}`,
    ]);
    expect(sw.scope.clients.openWindow).not.toHaveBeenCalled();
  });

  it("prefers the focused window, and still tells a window that refused focus", async () => {
    const log: string[] = [];
    const sw = load([windowClient(log, `${ORIGIN}/a`), windowClient(log, `${ORIGIN}/b`, true, true)]);
    await sw.fire("notificationclick", click({ url: "/?session=k", session: "k" }));
    expect(log).toEqual([`focus ${ORIGIN}/b`, `message ${ORIGIN}/b ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "k" })}`]);
  });

  it("handles a click on a notification the page showed itself, which has no data", async () => {
    // The tab fallback (lib/tab-notification.ts) shows only a title, body and tag.
    const log: string[] = [];
    const sw = load([windowClient(log, `${ORIGIN}/`)]);
    const event = click(undefined);
    await sw.fire("notificationclick", event);
    expect(event.notification.close).toHaveBeenCalledTimes(1);
    expect(log).toEqual([`focus ${ORIGIN}/`, `message ${ORIGIN}/ ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "" })}`]);
    const none = load([]);
    await none.fire("notificationclick", click(null));
    expect(none.scope.clients.openWindow).toHaveBeenCalledWith("/");
  });

  it("opens a window at the payload's url when none is open", async () => {
    const sw = load([]);
    await sw.fire("notificationclick", click({ url: "/?session=provider-v2~ses_abc", session: "provider-v2~ses_abc" }));
    expect(sw.scope.clients.openWindow).toHaveBeenCalledWith("/?session=provider-v2~ses_abc");
  });

  it("never opens another origin, and opens / without a url", async () => {
    const cases: [unknown, string][] = [
      [{ url: "https://evil.example/x", session: "" }, "/"],
      [{ url: "//evil.example/x", session: "" }, "/"],
      [{ url: "/\\evil.example/x", session: "" }, "/"],
      [{ url: "javascript:alert(1)", session: "" }, "/"],
      [{ url: `${ORIGIN}/?session=k#top`, session: "k" }, "/?session=k#top"],
      [{ session: "k" }, "/"],
      [null, "/"],
    ];
    for (const [data, expected] of cases) {
      const sw = load([]);
      await sw.fire("notificationclick", click(data));
      expect(sw.scope.clients.openWindow, JSON.stringify(data)).toHaveBeenCalledWith(expected);
    }
  });

  it("does not hand a session to a window of another origin", async () => {
    const log: string[] = [];
    const sw = load([windowClient(log, "https://other.example/")]);
    await sw.fire("notificationclick", click({ url: "/?session=k", session: "k" }));
    expect(log).toEqual([]);
    expect(sw.scope.clients.openWindow).toHaveBeenCalledWith("/?session=k");
  });
});
