// web/public/sw.js, run against a stand-in for the service worker's global
// scope (the worker refers to it only as `self`): the listeners it adds, what
// a push shows, and where a click on a notification goes.
import { describe, expect, it, vi } from "vitest";
import source from "../../public/sw.js?raw";
import { PUSH_ENDPOINT_CACHE, PUSH_ENDPOINT_KEY } from "./push-endpoint-store";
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
function load(windows: FakeWindow[] = [], stored: string | null = null) {
  const log: string[] = [];
  // The Cache API as the worker sees it: the one store the page keeps this browser's endpoint in.
  const store = new Map<string, Map<string, string>>();
  if (stored !== null) store.set(PUSH_ENDPOINT_CACHE, new Map([[PUSH_ENDPOINT_KEY, stored]]));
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
      pushManager: {
        getSubscription: vi.fn(async (): Promise<FakePushSubscription | null> => {
          log.push("getSubscription");
          return null;
        }),
        subscribe: vi.fn(async (options: { userVisibleOnly: boolean; applicationServerKey: ArrayBuffer }) => {
          log.push(`subscribe userVisibleOnly=${options.userVisibleOnly} key=${new Uint8Array(options.applicationServerKey).join(",")}`);
          return subscription("https://push.example.com/new");
        }),
      },
    },
    fetch: vi.fn(async (url: string, init: RequestInit) => {
      log.push(`${init.method} ${url} ${String(init.body)}`);
      return new Response("{}", { status: 200 });
    }),
    location: new URL(`${ORIGIN}/sw.js`),
    caches: {
      open: vi.fn(async (name: string) => {
        if (!store.has(name)) store.set(name, new Map());
        const entries = store.get(name)!;
        return {
          match: async (key: string) => (entries.has(key) ? new Response(entries.get(key)) : undefined),
          put: async (key: string, response: Response) => void entries.set(key, await response.text()),
          delete: async (key: string) => entries.delete(key),
        };
      }),
    },
  };
  const storedEndpoint = () => store.get(PUSH_ENDPOINT_CACHE)?.get(PUSH_ENDPOINT_KEY) ?? null;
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
  return { log, listeners, assigned, scope, fire, storedEndpoint, store };
}

interface FakePushSubscription {
  endpoint: string;
  options: { applicationServerKey: ArrayBuffer | null };
  toJSON: () => unknown;
}

const OLD_KEY = new Uint8Array([4, 1, 2, 3]).buffer;

function subscription(endpoint: string, key: ArrayBuffer | null = OLD_KEY): FakePushSubscription {
  return {
    endpoint,
    options: { applicationServerKey: key },
    toJSON: () => ({ endpoint, expirationTime: null, keys: { p256dh: "P", auth: "A" } }),
  };
}

const pushOf = (payload: unknown) => ({ data: { json: () => payload } });

function click(data: unknown) {
  const notification = { data, close: vi.fn() };
  return { notification };
}

describe("sw.js", () => {
  it("adds exactly install, activate, push, pushsubscriptionchange and notificationclick: no fetch handler, no cache", () => {
    const { listeners, assigned } = load();
    expect([...listeners.keys()].sort()).toEqual(["activate", "install", "notificationclick", "push", "pushsubscriptionchange"]);
    for (const [type, list] of listeners) expect(list, type).toHaveLength(1);
    expect(assigned).toEqual([]);
    expect(source).not.toMatch(/importScripts|respondWith|\bonfetch\b/);
    // The Cache API holds only the endpoint the page stored, never a response.
    expect(source.match(/\bcaches\b/g)).toHaveLength(1);
    expect(source).toContain(`"${PUSH_ENDPOINT_CACHE}"`);
    expect(source).toContain(`"${PUSH_ENDPOINT_KEY}"`);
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
        title: "ez-code 실행 완료",
        body: '"리팩터링" 세션의 실행이 완료되었습니다.',
        tag: `ez-done-${session}`,
        session,
        url: `/?session=${encodeURIComponent(session)}`,
      }),
    );
    expect(scope.registration.showNotification).toHaveBeenCalledTimes(1);
    expect(scope.registration.showNotification).toHaveBeenCalledWith("ez-code 실행 완료", {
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

  it("on a click, closes the notification, focuses an open ez-code window, then tells it what the notification is about", async () => {
    const log: string[] = [];
    const open = windowClient(log, `${ORIGIN}/`);
    const sw = load([open]);
    const event = click({ url: "/?session=provider-v2~ses_abc", session: "provider-v2~ses_abc" });
    await sw.fire("notificationclick", event);
    expect(event.notification.close).toHaveBeenCalledTimes(1);
    expect(sw.log).toEqual([`matchAll ${JSON.stringify({ type: "window", includeUncontrolled: true })}`]);
    expect(log).toEqual([
      `focus ${ORIGIN}/`,
      `message ${ORIGIN}/ ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "provider-v2~ses_abc", url: "/?session=provider-v2~ses_abc" })}`,
    ]);
    expect(sw.scope.clients.openWindow).not.toHaveBeenCalled();
  });

  it("hands over the address of a notification about something else than a session, and none of another site", async () => {
    for (const [url, told] of [["/?view=providers&provider=oc", "/?view=providers&provider=oc"], ["https://elsewhere.example/?session=k", "/"]]) {
      const log: string[] = [];
      await load([windowClient(log, `${ORIGIN}/`)]).fire("notificationclick", click({ url, session: "" }));
      expect(log[1]).toBe(`message ${ORIGIN}/ ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "", url: told })}`);
    }
  });

  it("prefers the focused window, and still tells a window that refused focus", async () => {
    const log: string[] = [];
    const sw = load([windowClient(log, `${ORIGIN}/a`), windowClient(log, `${ORIGIN}/b`, true, true)]);
    await sw.fire("notificationclick", click({ url: "/?session=k", session: "k" }));
    expect(log).toEqual([`focus ${ORIGIN}/b`, `message ${ORIGIN}/b ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "k", url: "/?session=k" })}`]);
  });

  it("handles a click on a notification the page showed itself, which has no data", async () => {
    // The tab fallback (lib/tab-notification.ts) shows only a title, body and tag.
    const log: string[] = [];
    const sw = load([windowClient(log, `${ORIGIN}/`)]);
    const event = click(undefined);
    await sw.fire("notificationclick", event);
    expect(event.notification.close).toHaveBeenCalledTimes(1);
    expect(log).toEqual([`focus ${ORIGIN}/`, `message ${ORIGIN}/ ${JSON.stringify({ type: OPEN_SESSION_MESSAGE, session: "", url: "/" })}`]);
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

  describe("a subscription the browser replaced (pushsubscriptionchange)", () => {
    const put = (endpoint: string, replaces: string) =>
      `PUT /api/push/devices ${JSON.stringify({ endpoint, expirationTime: null, keys: { p256dh: "P", auth: "A" }, replaces })}`;

    it("hands the Daemon the new subscription with the old endpoint, so the row keeps its name and alerts", async () => {
      const sw = load();
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old"), newSubscription: subscription("https://push.example.com/given") });
      expect(sw.log).toEqual([put("https://push.example.com/given", "https://push.example.com/old")]);
      expect(sw.scope.fetch.mock.calls[0][1]).toMatchObject({ method: "PUT", credentials: "same-origin", headers: { "Content-Type": "application/json" } });
    });

    it("subscribes again with the old subscription's key when the browser gave no new one", async () => {
      const sw = load();
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old"), newSubscription: null });
      expect(sw.log).toEqual([
        "getSubscription",
        "subscribe userVisibleOnly=true key=4,1,2,3",
        put("https://push.example.com/new", "https://push.example.com/old"),
      ]);
    });

    it("uses a subscription the browser already made in its place", async () => {
      const sw = load();
      sw.scope.registration.pushManager.getSubscription.mockResolvedValueOnce(subscription("https://push.example.com/already"));
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old") });
      expect(sw.scope.registration.pushManager.subscribe).not.toHaveBeenCalled();
      expect(sw.log).toEqual([put("https://push.example.com/already", "https://push.example.com/old")]);
    });

    it("names the row by the endpoint the page stored when the event has no old subscription (Firefox before 137)", async () => {
      const sw = load([], "https://push.example.com/old");
      sw.scope.fetch.mockResolvedValueOnce(new Response(JSON.stringify({ publicKey: "BAECAw" }), { status: 200 }));
      await sw.fire("pushsubscriptionchange", {});
      expect(sw.log).toEqual([
        "getSubscription",
        "subscribe userVisibleOnly=true key=4,1,2,3",
        put("https://push.example.com/new", "https://push.example.com/old"),
      ]);
      expect(sw.storedEndpoint()).toBe("https://push.example.com/new");
    });

    it("uses the stored endpoint with a new subscription the event gives", async () => {
      const sw = load([], "https://push.example.com/old");
      await sw.fire("pushsubscriptionchange", { oldSubscription: null, newSubscription: subscription("https://push.example.com/given") });
      expect(sw.log).toEqual([put("https://push.example.com/given", "https://push.example.com/old")]);
      expect(sw.storedEndpoint()).toBe("https://push.example.com/given");
    });

    it("keeps the stored endpoint when the Daemon refuses the replacement", async () => {
      const sw = load([], "https://push.example.com/old");
      sw.scope.fetch.mockResolvedValueOnce(new Response("없음", { status: 404 }));
      await sw.fire("pushsubscriptionchange", { newSubscription: subscription("https://push.example.com/given") });
      expect(sw.storedEndpoint()).toBe("https://push.example.com/old");
    });

    it("does nothing with neither an old subscription nor a stored endpoint: nothing is registered by itself", async () => {
      const sw = load();
      await sw.fire("pushsubscriptionchange", { oldSubscription: null, newSubscription: subscription("https://push.example.com/given") });
      expect(sw.log).toEqual([]);
      expect(sw.scope.fetch).not.toHaveBeenCalled();
    });

    it("does nothing when the current subscription is still the stored one", async () => {
      const sw = load([], "https://push.example.com/same");
      sw.scope.registration.pushManager.getSubscription.mockResolvedValueOnce(subscription("https://push.example.com/same"));
      await sw.fire("pushsubscriptionchange", {});
      expect(sw.scope.fetch).not.toHaveBeenCalled();
    });

    it("subscribes with the Daemon's key when the old subscription does not say which key it had", async () => {
      const sw = load();
      sw.scope.fetch.mockResolvedValueOnce(new Response(JSON.stringify({ publicKey: "BAECAw" }), { status: 200 }));
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old", null) });
      expect(sw.log).toEqual([
        "getSubscription",
        "subscribe userVisibleOnly=true key=4,1,2,3",
        put("https://push.example.com/new", "https://push.example.com/old"),
      ]);
      expect(sw.scope.fetch.mock.calls[0]).toEqual(["/api/push", { method: "GET", credentials: "same-origin" }]);
    });

    it("never lets a refusal or a failure escape the event", async () => {
      const sw = load();
      sw.scope.fetch.mockResolvedValueOnce(new Response("바뀐 구독이 이어받을 알림 기기가 없습니다.", { status: 404 }));
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old"), newSubscription: subscription("https://push.example.com/given") });
      sw.scope.registration.pushManager.subscribe.mockRejectedValueOnce(new DOMException("no", "AbortError"));
      await sw.fire("pushsubscriptionchange", { oldSubscription: subscription("https://push.example.com/old") });
      expect(sw.scope.fetch).toHaveBeenCalledTimes(1);
    });
  });
});
