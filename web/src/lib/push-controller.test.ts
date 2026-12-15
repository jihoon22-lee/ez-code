// The push flows of the settings, against a fake browser (service worker,
// PushManager, permission) and a fake Daemon behind the real API wrapper:
// one log of both shows the order of every call.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PUSH_ENDPOINT_CACHE, PUSH_ENDPOINT_KEY } from "./push-endpoint-store";
import { base64urlDecode, base64urlEncode, deviceId, type PushDevice, type PushUnavailable } from "./push";
import {
  PushController,
  type PushBrowser,
  type PushControllerOptions,
  type PushManagerLike,
  type PushSubscriptionLike,
  type PushWorkerContainer,
} from "./push-controller";

// RFC 8291 Appendix A values: the Daemon's key, another key, and a browser's subscription keys.
const KEY = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8";
const OTHER_KEY = "BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs";
const P256DH = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4";
const AUTH = "BTBZMqHH6r4Tts7J_aSIgg";
const NOW = 1_765_400_000_000;

const DENIED: PushUnavailable = { reason: "denied", message: "차단됨" };

interface World {
  log: string[];
  /** What the permission prompt answers. */
  answer: NotificationPermission;
  denied: boolean;
  unavailable: PushUnavailable | null;
  registered: boolean;
  /** The worker never becomes active. */
  stuck: boolean;
  subscription: FakeSubscription | null;
  /** Endpoints the push service hands out, in order. */
  endpoints: string[];
}

class FakeSubscription implements PushSubscriptionLike {
  unsubscribed = false;
  readonly options: { applicationServerKey: ArrayBuffer | null };

  constructor(
    private readonly world: World,
    readonly endpoint: string,
    key: string | null,
  ) {
    this.options = { applicationServerKey: key ? base64urlDecode(key).buffer : null };
  }

  getKey(name: "p256dh" | "auth"): ArrayBuffer {
    return base64urlDecode(name === "p256dh" ? P256DH : AUTH).buffer;
  }

  async unsubscribe() {
    this.world.log.push(`unsubscribe ${this.endpoint}`);
    this.unsubscribed = true;
    if (this.world.subscription === this) this.world.subscription = null;
    return true;
  }
}

function fakeBrowser(world: World): PushBrowser {
  const pushManager: PushManagerLike = {
    getSubscription: async () => {
      world.log.push("getSubscription");
      return world.subscription;
    },
    subscribe: async ({ userVisibleOnly, applicationServerKey }) => {
      const key = base64urlEncode(applicationServerKey as Uint8Array);
      world.log.push(`subscribe userVisibleOnly=${userVisibleOnly} key=${key === KEY ? "KEY" : key}`);
      if (world.subscription) throw new DOMException("A subscription with a different key exists.", "InvalidStateError");
      world.subscription = new FakeSubscription(world, world.endpoints.shift()!, key);
      return world.subscription;
    },
  };
  const registration = { pushManager };
  const container: PushWorkerContainer = {
    register: async (url) => {
      world.log.push(`register ${url}`);
      world.registered = true;
      return registration;
    },
    getRegistration: async () => {
      world.log.push("getRegistration");
      return world.registered ? registration : undefined;
    },
    get ready() {
      world.log.push("ready");
      // As in a browser: settles only once a registration has an active worker.
      return world.registered && !world.stuck ? Promise.resolve(registration) : new Promise<never>(() => {});
    },
  };
  return {
    availability: () => (world.denied ? DENIED : world.unavailable),
    requestPermission: () => {
      world.log.push("requestPermission");
      if (world.answer === "denied") world.denied = true;
      return Promise.resolve(world.answer);
    },
    serviceWorker: () => container,
    label: () => "  Chrome · Linux  ",
    exclusive: (work) => work(),
  };
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

interface Daemon {
  publicKey: string;
  contact: string;
  devices: PushDevice[];
  /** Answers for the next requests, by "METHOD path". */
  fail: Record<string, Response>;
  /** Requests whose answer waits for the promise, by "METHOD path". */
  hold: Record<string, Promise<void>>;
  /** What a test push does to the device's row. */
  onTest: (device: PushDevice) => void;
  bodies: { method: string; url: string; body: unknown }[];
}

function device(id: string, patch: Partial<PushDevice> = {}): PushDevice {
  return {
    id,
    label: "Firefox · Linux",
    events: ["attention", "completed", "failed", "provider"],
    origin: "https://updates.push.services.mozilla.com",
    created: NOW - 86_400_000,
    lastSuccess: 0,
    lastFailure: 0,
    failureStatus: 0,
    failure: "",
    ...patch,
  };
}

function fakeDaemon(world: World, daemon: Daemon) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      const method = init.method ?? "GET";
      const body = init.body === undefined ? undefined : JSON.parse(String(init.body));
      world.log.push(`${method} ${url}`);
      daemon.bodies.push({ method, url, body });
      await daemon.hold[`${method} ${url}`];
      const failure = daemon.fail[`${method} ${url}`];
      if (failure) {
        delete daemon.fail[`${method} ${url}`];
        return failure;
      }
      if (method === "GET" && url === "/api/push") return json(200, { publicKey: daemon.publicKey, contact: daemon.contact, devices: daemon.devices });
      if (method === "POST" && url === "/api/push/key") {
        daemon.publicKey ||= KEY;
        return json(200, { publicKey: daemon.publicKey });
      }
      if (method === "PUT" && url === "/api/push/devices") {
        const row = device(await deviceId(body.endpoint), { label: body.label, events: body.events, origin: new URL(body.endpoint).origin, created: NOW });
        daemon.devices = [...daemon.devices.filter((d) => d.id !== row.id), row];
        return json(200, row);
      }
      if (method === "PUT" && url === "/api/push/settings") {
        daemon.contact = body.contact;
        return json(200, { contact: daemon.contact });
      }
      const match = /^\/api\/push\/devices\/([^/]+)(\/test)?$/.exec(url);
      const row = match && daemon.devices.find((d) => d.id === match[1]);
      if (!match || !row) return json(404, { error: "등록된 기기가 아닙니다." });
      if (method === "PATCH") {
        Object.assign(row, body);
        return json(200, row);
      }
      if (method === "DELETE") {
        daemon.devices = daemon.devices.filter((d) => d !== row);
        return new Response(null, { status: 204 });
      }
      if (method === "POST" && match[2]) {
        daemon.onTest(row);
        return new Response(null, { status: 202 });
      }
      return json(405, { error: "method" });
    }),
  );
}

let world: World;
let daemon: Daemon;

beforeEach(() => {
  world = { log: [], answer: "granted", denied: false, unavailable: null, registered: false, stuck: false, subscription: null, endpoints: [] };
  daemon = { publicKey: "", contact: "", devices: [], fail: {}, hold: {}, onTest: () => {}, bodies: [] };
  world.endpoints = ["https://fcm.googleapis.com/fcm/send/first", "https://fcm.googleapis.com/fcm/send/second"];
  fakeDaemon(world, daemon);
});

afterEach(() => vi.unstubAllGlobals());

function controller(options: PushControllerOptions = {}) {
  return new PushController(fakeBrowser(world), { sleep: async () => {}, ...options });
}

/** This browser already subscribed (with `key`) before the settings opened; `row`: the Daemon has it. */
async function subscribed(endpoint: string, key: string | null, row: boolean) {
  world.registered = true;
  world.subscription = new FakeSubscription(world, endpoint, key);
  const id = await deviceId(endpoint);
  if (row) daemon.devices.push(device(id, { label: "Chrome · Linux", origin: "https://fcm.googleapis.com" }));
  return id;
}

const sent = (method: string) => daemon.bodies.filter((b) => b.method === method);

describe("opening the settings", () => {
  it("only reads: the Daemon's devices and an earlier subscription; no prompt, key or worker", async () => {
    daemon.devices = [device("other")];
    const c = controller();
    await c.load();
    expect(world.log).toEqual(["GET /api/push", "getRegistration"]);
    expect(c.getSnapshot()).toMatchObject({ loaded: true, unavailable: null, publicKey: "", current: "", devices: [device("other")], loadError: "" });
    expect(world.registered).toBe(false);
  });

  it("reads nothing where push cannot work, and says why", async () => {
    world.unavailable = { reason: "ios-home-screen", message: "홈 화면에 추가" };
    const c = controller();
    await c.load();
    expect(world.log).toEqual([]);
    expect(c.getSnapshot()).toMatchObject({ loaded: true, unavailable: world.unavailable });
  });

  it("shows push on when this browser's subscription has a row", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    const c = controller();
    await c.load();
    expect(c.getSnapshot()).toMatchObject({ current: id, staleKey: false });
    expect(world.subscription?.unsubscribed).toBe(false);
  });

  it("turns push off where the subscription has no row, dropping it and never registering it again", async () => {
    // A restore rolled the rows back, the push service said 410, or another device removed this one.
    const mine = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, false);
    daemon.publicKey = KEY;
    daemon.devices = [device("other")];
    const subscription = world.subscription!;
    const c = controller();
    await c.load();
    expect(c.getSnapshot().current).toBe("");
    expect(c.getSnapshot().notice).toBe("이 기기의 푸시 등록이 없어져 알림을 껐습니다. 다시 켜면 이 기기로 알림이 옵니다.");
    expect(c.getSnapshot().devices.map((d) => d.id)).toEqual(["other"]);
    expect(subscription.unsubscribed).toBe(true);
    expect(world.log).toEqual(["GET /api/push", "getRegistration", "getSubscription", "unsubscribe https://fcm.googleapis.com/fcm/send/mine"]);
    expect(sent("PUT")).toEqual([]);
    expect(sent("POST")).toEqual([]);
    expect(daemon.devices.some((d) => d.id === mine)).toBe(false);
  });

  it("says nothing on a plain off: no subscription, or one with its row", async () => {
    const c = controller();
    await c.load();
    expect(c.getSnapshot().notice).toBe("");
    await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    await c.load();
    expect(c.getSnapshot().notice).toBe("");
  });

  it("drops nothing when the Daemon's devices could not be read", async () => {
    await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, false);
    daemon.fail["GET /api/push"] = json(500, { error: "상태를 읽지 못했습니다." });
    const c = controller();
    await c.load();
    expect(c.getSnapshot()).toMatchObject({ loaded: true, loadError: "상태를 읽지 못했습니다." });
    expect(world.subscription?.unsubscribed).toBe(false);
  });

  it("warns when this browser subscribed with another key than the Daemon's", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", OTHER_KEY, true);
    daemon.publicKey = KEY;
    const c = controller();
    await c.load();
    expect(c.getSnapshot()).toMatchObject({ current: id, staleKey: true });
  });
});

describe("turning push on", () => {
  it("asks permission, creates the key, registers the worker, subscribes, then registers the device, in that order", async () => {
    const c = controller();
    await c.load();
    world.log.length = 0;
    const done = c.enable();
    // Asked within the click, before anything is awaited: browsers show the prompt only then.
    expect(world.log).toEqual(["requestPermission"]);
    await expect(done).resolves.toBe(true);
    expect(world.log).toEqual([
      "requestPermission",
      "POST /api/push/key",
      "register /sw.js",
      "ready",
      "getSubscription",
      "GET /api/push",
      "subscribe userVisibleOnly=true key=KEY",
      "PUT /api/push/devices",
    ]);
    expect(sent("POST")[0].body).toBeUndefined();
    expect(sent("PUT")[0].body).toEqual({
      endpoint: "https://fcm.googleapis.com/fcm/send/first",
      keys: { p256dh: P256DH, auth: AUTH },
      label: "Chrome · Linux",
      events: ["attention", "completed", "failed", "provider"],
    });
    const id = await deviceId("https://fcm.googleapis.com/fcm/send/first");
    expect(c.getSnapshot()).toMatchObject({ current: id, publicKey: KEY, staleKey: false, busy: "", error: "", notice: "이 기기에서 푸시 알림을 켰습니다." });
    expect(c.getSnapshot().devices.map((d) => d.id)).toEqual([id]);

    // Read again later: still on.
    await c.load();
    expect(c.getSnapshot().current).toBe(id);
    expect(world.subscription?.unsubscribed).toBe(false);
  });

  it("subscribes again when the subscription was made with another key, removing its old row", async () => {
    const old = await subscribed("https://fcm.googleapis.com/fcm/send/old", OTHER_KEY, true);
    const stale = world.subscription!;
    const c = controller();
    await c.load();
    expect(c.getSnapshot()).toMatchObject({ current: old, staleKey: true });
    world.log.length = 0;
    await expect(c.enable()).resolves.toBe(true);
    expect(world.log).toEqual([
      "requestPermission",
      "POST /api/push/key",
      "register /sw.js",
      "ready",
      "getSubscription",
      "unsubscribe https://fcm.googleapis.com/fcm/send/old",
      `DELETE /api/push/devices/${old}`,
      "GET /api/push",
      "subscribe userVisibleOnly=true key=KEY",
      "PUT /api/push/devices",
    ]);
    expect(stale.unsubscribed).toBe(true);
    const id = await deviceId("https://fcm.googleapis.com/fcm/send/first");
    expect(sent("PUT")[0].body).toMatchObject({ endpoint: "https://fcm.googleapis.com/fcm/send/first" });
    expect(c.getSnapshot()).toMatchObject({ current: id, staleKey: false });
    expect(c.getSnapshot().devices.map((d) => d.id)).toEqual([id]);
    expect(daemon.devices.map((d) => d.id)).toEqual([id]);
  });

  it("subscribes again when the browser does not say which key a leftover subscription has", async () => {
    world.registered = true;
    world.subscription = new FakeSubscription(world, "https://fcm.googleapis.com/fcm/send/unknown", null);
    const c = controller();
    await expect(c.enable()).resolves.toBe(true);
    expect(world.log).toContain("unsubscribe https://fcm.googleapis.com/fcm/send/unknown");
    expect(sent("PUT")[0].body).toMatchObject({ endpoint: "https://fcm.googleapis.com/fcm/send/first" });
  });

  it("keeps the name and alerts another tab gave this browser's row when a tab opened before turns push on again", async () => {
    // This tab read the settings while push was off here.
    const c = controller();
    await c.load();
    expect(c.getSnapshot().current).toBe("");
    // Another tab of this browser turned it on, then renamed it and chose fewer alerts.
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    Object.assign(daemon.devices[0], { label: "업무 노트북", events: ["attention"] });
    await expect(c.enable()).resolves.toBe(true);
    expect(sent("PUT")[0].body).toEqual({
      endpoint: "https://fcm.googleapis.com/fcm/send/mine",
      keys: { p256dh: P256DH, auth: AUTH },
      label: "업무 노트북",
      events: ["attention"],
    });
    expect(c.getSnapshot()).toMatchObject({ current: id });
    expect(daemon.devices).toMatchObject([{ id, label: "업무 노트북", events: ["attention"] }]);
  });

  it("makes no subscription when the Daemon's rows cannot be read before it", async () => {
    const c = controller();
    await c.load();
    daemon.fail["GET /api/push"] = json(500, { error: "알림 설정을 읽지 못했습니다." });
    await expect(c.enable()).resolves.toBe(false);
    expect(world.log.some((l) => l.startsWith("subscribe"))).toBe(false);
    expect(world.subscription).toBeNull();
    expect(sent("PUT")).toEqual([]);
  });

  it("keeps a subscription made with the Daemon's key", async () => {
    world.registered = true;
    world.subscription = new FakeSubscription(world, "https://fcm.googleapis.com/fcm/send/kept", KEY);
    daemon.publicKey = KEY;
    const c = controller();
    await expect(c.enable()).resolves.toBe(true);
    expect(world.log.filter((l) => l.startsWith("subscribe") || l.startsWith("unsubscribe"))).toEqual([]);
    expect(sent("PUT")[0].body).toMatchObject({ endpoint: "https://fcm.googleapis.com/fcm/send/kept" });
  });

  it("stops at a refused permission: nothing created, and the section says why", async () => {
    world.answer = "denied";
    const c = controller();
    await c.load();
    await expect(c.enable()).resolves.toBe(false);
    expect(world.log).toEqual(["GET /api/push", "getRegistration", "requestPermission"]);
    expect(c.getSnapshot()).toMatchObject({ unavailable: DENIED, current: "", busy: "" });
    expect(c.getSnapshot().error).toContain("권한");
  });

  it("stops at a dismissed prompt", async () => {
    world.answer = "default";
    const c = controller();
    await expect(c.enable()).resolves.toBe(false);
    expect(world.log).toEqual(["requestPermission"]);
    expect(c.getSnapshot().error).toBe("알림을 허용해야 푸시 알림을 켤 수 있습니다.");
    expect(c.getSnapshot().unavailable).toBeNull();
  });

  it("gives up on a worker that never becomes active, before subscribing", async () => {
    world.stuck = true;
    const c = controller({ readyTimeoutMs: 5 });
    await expect(c.enable()).resolves.toBe(false);
    expect(c.getSnapshot().error).toContain("서비스 워커가 시작되지 않았습니다");
    expect(world.log.some((l) => l.startsWith("subscribe"))).toBe(false);
    expect(sent("PUT")).toEqual([]);
  });

  it("leaves no subscription behind when the Daemon refuses the device", async () => {
    daemon.fail["PUT /api/push/devices"] = json(400, { error: "기기는 20대까지 등록할 수 있습니다." });
    const c = controller();
    await expect(c.enable()).resolves.toBe(false);
    expect(c.getSnapshot()).toMatchObject({ current: "", error: "기기는 20대까지 등록할 수 있습니다." });
    expect(world.log.at(-1)).toBe("unsubscribe https://fcm.googleapis.com/fcm/send/first");
    expect(world.subscription).toBeNull();
  });

  it("explains a push service the browser could not reach", async () => {
    const browser = fakeBrowser(world);
    const c = new PushController({
      ...browser,
      serviceWorker: () => {
        const container = browser.serviceWorker();
        return {
          register: (url) => container.register(url),
          getRegistration: () => container.getRegistration(),
          get ready() {
            return container.ready.then((r) => ({
              pushManager: {
                getSubscription: () => r.pushManager.getSubscription(),
                subscribe: async () => {
                  throw new DOMException("Registration failed - push service error", "AbortError");
                },
              },
            }));
          },
        };
      },
    });
    await expect(c.enable()).resolves.toBe(false);
    expect(c.getSnapshot().error).toBe("브라우저가 푸시 서비스에 등록하지 못했습니다. 네트워크 연결과 브라우저 설정을 확인하세요.");
    expect(c.getSnapshot().error).not.toContain("Registration failed");
  });

  it("never lets a read in between the subscribe and the device's row", async () => {
    let answerPut = () => {};
    daemon.hold["PUT /api/push/devices"] = new Promise<void>((resolve) => (answerPut = resolve));
    const c = controller();
    const enabling = c.enable();
    // Subscribed, the PUT still out: the settings open (again) right now.
    await vi.waitFor(() => expect(world.log).toContain("PUT /api/push/devices"));
    const reading = c.load();
    await new Promise((resolve) => setTimeout(resolve, 5));
    // Only the enable's own read of the rows, before it subscribes.
    expect(world.log.filter((l) => l === "GET /api/push")).toHaveLength(1);
    answerPut();
    await Promise.all([enabling, reading]);
    expect(world.log.slice(-6)).toEqual([
      "GET /api/push",
      "subscribe userVisibleOnly=true key=KEY",
      "PUT /api/push/devices",
      "GET /api/push",
      "getRegistration",
      "getSubscription",
    ]);
    expect(c.getSnapshot().current).toBe(await deviceId("https://fcm.googleapis.com/fcm/send/first"));
    expect(world.subscription?.unsubscribed).toBe(false);
  });

  it("does not hold up reads while the permission prompt is open", async () => {
    const browser = fakeBrowser(world);
    const c = new PushController({ ...browser, requestPermission: () => new Promise<NotificationPermission>(() => {}) });
    const enabling = c.enable();
    expect(c.getSnapshot().busy).toBe("enable");
    await c.load();
    expect(c.getSnapshot().loaded).toBe(true);
    expect(world.log).toEqual(["GET /api/push", "getRegistration"]);
    void enabling;
  });

  describe("a permission prompt nobody answers", () => {
    const MESSAGE = "알림 권한 요청에 답하지 않았습니다. 주소창의 알림 아이콘에서 허용한 뒤 다시 켜세요.";

    /** A browser whose prompt stays open until `answer` is called. */
    function hung() {
      let answer: (p: NotificationPermission) => void = () => {};
      const browser = fakeBrowser(world);
      const c = new PushController(
        { ...browser, requestPermission: () => new Promise<NotificationPermission>((resolve) => (answer = resolve)) },
        { sleep: async () => {}, permissionTimeoutMs: 20 },
      );
      return { c, answer: (p: NotificationPermission) => answer(p) };
    }

    it("ends after the limit: controls free, an error, nothing created", async () => {
      const { c } = hung();
      const enabling = c.enable();
      expect(c.getSnapshot().busy).toBe("enable");
      await expect(enabling).resolves.toBe(false);
      expect(c.getSnapshot()).toMatchObject({ busy: "", target: "", error: MESSAGE });
      expect(world.log).toEqual([]);
      expect(world.registered).toBe(false);
      expect(sent("PUT")).toEqual([]);
      expect(sent("POST")).toEqual([]);
    });

    it("ignores an answer that comes after the limit, and leaves the queue free", async () => {
      const { c, answer } = hung();
      await c.enable();
      answer("granted");
      await new Promise((r) => setTimeout(r, 5));
      expect(world.log).toEqual([]);
      expect(c.getSnapshot()).toMatchObject({ busy: "", error: MESSAGE, current: "" });
      await expect(c.load()).resolves.toBeUndefined();
      expect(c.getSnapshot().loaded).toBe(true);
    });

    it("does not time out an answer given in time", async () => {
      const { c, answer } = hung();
      const enabling = c.enable();
      answer("granted");
      await expect(enabling).resolves.toBe(true);
      await new Promise((r) => setTimeout(r, 40));
      expect(c.getSnapshot().error).toBe("");
    });
  });
});

describe("turning push off", () => {
  it("removes the device's row, then the subscription", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    daemon.devices.push(device("other"));
    const subscription = world.subscription!;
    const c = controller();
    await c.load();
    world.log.length = 0;
    await expect(c.disable()).resolves.toBe(true);
    expect(world.log).toEqual([`DELETE /api/push/devices/${id}`, "getRegistration", "getSubscription", "unsubscribe https://fcm.googleapis.com/fcm/send/mine"]);
    expect(subscription.unsubscribed).toBe(true);
    expect(c.getSnapshot()).toMatchObject({ current: "", notice: "이 기기의 푸시 알림을 껐습니다." });
    expect(c.getSnapshot().devices.map((d) => d.id)).toEqual(["other"]);
  });

  it("still drops the subscription when the row was already gone", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    const c = controller();
    await c.load();
    daemon.fail[`DELETE /api/push/devices/${id}`] = json(404, { error: "등록된 기기가 아닙니다." });
    await expect(c.disable()).resolves.toBe(true);
    expect(world.subscription).toBeNull();
    expect(c.getSnapshot().current).toBe("");
  });

  it("keeps push on when the Daemon could not remove the row", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    const c = controller();
    await c.load();
    daemon.fail[`DELETE /api/push/devices/${id}`] = json(500, { error: "저장하지 못했습니다." });
    await expect(c.disable()).resolves.toBe(false);
    expect(world.subscription?.unsubscribed).toBe(false);
    expect(c.getSnapshot()).toMatchObject({ current: id, error: "저장하지 못했습니다." });
  });

  it("is what removing this browser's own device from the list does", async () => {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    const c = controller();
    await c.load();
    await expect(c.remove(id)).resolves.toBe(true);
    expect(world.subscription).toBeNull();
    expect(c.getSnapshot().current).toBe("");
  });
});

describe("each device", () => {
  async function ready() {
    const id = await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    daemon.devices.push(device("other", { lastSuccess: NOW - 60_000 }));
    const c = controller();
    await c.load();
    world.log.length = 0;
    daemon.bodies.length = 0;
    return { id, c };
  }

  it("changes what it is notified of with PATCH, in the settings' order", async () => {
    const { id, c } = await ready();
    await expect(c.setEvents(id, ["failed", "attention"])).resolves.toBe(true);
    expect(daemon.bodies).toEqual([{ method: "PATCH", url: `/api/push/devices/${id}`, body: { events: ["attention", "failed"] } }]);
    expect(c.getSnapshot().devices.find((d) => d.id === id)?.events).toEqual(["attention", "failed"]);
    await expect(c.setEvents(id, ["provider", "completed"])).resolves.toBe(true);
    expect(daemon.bodies.at(-1)?.body).toEqual({ events: ["completed", "provider"] });
    await c.setEvents("other", []);
    expect(daemon.bodies.at(-1)).toEqual({ method: "PATCH", url: "/api/push/devices/other", body: { events: [] } });
  });

  it("is renamed with PATCH, trimmed", async () => {
    const { id, c } = await ready();
    await expect(c.rename(id, "  내 노트북  ")).resolves.toBe(true);
    expect(daemon.bodies).toEqual([{ method: "PATCH", url: `/api/push/devices/${id}`, body: { label: "내 노트북" } }]);
    expect(c.getSnapshot().devices.find((d) => d.id === id)?.label).toBe("내 노트북");
  });

  it("sends a test push, then reads the row back for whether the push service took it", async () => {
    const { id, c } = await ready();
    daemon.onTest = (row) => (row.lastSuccess = NOW + 1000);
    await expect(c.test(id)).resolves.toBe(true);
    expect(daemon.bodies[0]).toEqual({ method: "POST", url: `/api/push/devices/${id}/test`, body: undefined });
    await vi.waitFor(() => expect(c.getSnapshot().notice).toBe("푸시 서비스가 시험 알림을 받았습니다. 곧 이 기기에 알림이 나타납니다."));
    expect(c.getSnapshot().error).toBe("");
  });

  it("says why a test push failed, in the Daemon's words", async () => {
    const { c } = await ready();
    daemon.onTest = (row) => Object.assign(row, { lastFailure: NOW + 1000, failureStatus: 403, failure: "푸시 서비스가 VAPID 서명을 받아들이지 않았습니다." });
    await c.test("other");
    await vi.waitFor(() => expect(c.getSnapshot().error).toBe("시험 알림을 보내지 못했습니다. 푸시 서비스가 VAPID 서명을 받아들이지 않았습니다."));
  });

  it("turns push off here when the test push found the subscription gone (410)", async () => {
    const { id, c } = await ready();
    daemon.onTest = (row) => void (daemon.devices = daemon.devices.filter((d) => d !== row));
    await c.test(id);
    await vi.waitFor(() => expect(c.getSnapshot().error).toContain("이 기기의 등록이 지워졌습니다"));
    expect(c.getSnapshot().current).toBe("");
    expect(world.subscription).toBeNull();
    expect(sent("PUT")).toEqual([]);
  });

  it("says when no outcome came back in time", async () => {
    const { c } = await ready();
    await c.test("other");
    await vi.waitFor(() => expect(c.getSnapshot().notice).toContain("결과가 아직 없습니다"));
  });

  it("stops reading back once the user did something else", async () => {
    const { id } = await ready();
    let wake = () => {};
    const slow = new PushController(fakeBrowser(world), { sleep: () => new Promise<void>((resolve) => (wake = resolve)), testFollowUps: [1] });
    await slow.load();
    await slow.test(id);
    await slow.setEvents(id, ["attention"]);
    const reads = world.log.filter((l) => l === "GET /api/push").length;
    wake();
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(world.log.filter((l) => l === "GET /api/push").length).toBe(reads);
    expect(slow.getSnapshot().notice).toBe("");
  });

  it("removes another device from the Daemon and leaves this browser's subscription alone", async () => {
    const { id, c } = await ready();
    await expect(c.remove("other")).resolves.toBe(true);
    expect(world.log).toEqual(["DELETE /api/push/devices/other"]);
    expect(c.getSnapshot().devices.map((d) => d.id)).toEqual([id]);
    expect(c.getSnapshot().current).toBe(id);
  });

  it("shows the list as it is when a device was removed elsewhere meanwhile", async () => {
    const { c } = await ready();
    daemon.devices = daemon.devices.filter((d) => d.id !== "other");
    await expect(c.setEvents("other", ["failed"])).resolves.toBe(false);
    expect(c.getSnapshot().error).toBe("등록된 기기가 아닙니다.");
    expect(c.getSnapshot().devices.map((d) => d.id)).not.toContain("other");
  });
});

describe("the VAPID contact", () => {
  it("is saved trimmed with PUT /api/push/settings, and the stored one is shown", async () => {
    const c = controller();
    await expect(c.saveContact("  mailto:me@example.com ")).resolves.toBe(true);
    expect(daemon.bodies).toEqual([{ method: "PUT", url: "/api/push/settings", body: { contact: "mailto:me@example.com" } }]);
    expect(c.getSnapshot()).toMatchObject({ contact: "mailto:me@example.com", notice: "연락처를 저장했습니다." });
    await c.saveContact("");
    expect(c.getSnapshot()).toMatchObject({ contact: "", notice: "연락처를 지웠습니다." });
  });

  it("keeps the stored contact when the Daemon refuses one", async () => {
    daemon.contact = "mailto:me@example.com";
    const c = controller();
    await c.load();
    daemon.fail["PUT /api/push/settings"] = json(400, { error: "연락처는 mailto: 또는 https: 주소여야 합니다." });
    await expect(c.saveContact("me@example.com")).resolves.toBe(false);
    expect(c.getSnapshot()).toMatchObject({ contact: "mailto:me@example.com", error: "연락처는 mailto: 또는 https: 주소여야 합니다." });
  });
});

describe("the endpoint kept for the service worker", () => {
  let kept: Map<string, string>;
  beforeEach(() => {
    kept = new Map();
    vi.stubGlobal("caches", {
      open: async (name: string) => {
        expect(name).toBe(PUSH_ENDPOINT_CACHE);
        return {
          put: async (key: string, response: Response) => void kept.set(key, await response.text()),
          delete: async (key: string) => kept.delete(key),
        };
      },
    });
  });

  it("is stored when push is turned on and removed when it is turned off", async () => {
    const c = controller();
    await expect(c.enable()).resolves.toBe(true);
    expect(kept.get(PUSH_ENDPOINT_KEY)).toBe("https://fcm.googleapis.com/fcm/send/first");
    await expect(c.disable()).resolves.toBe(true);
    expect(kept.has(PUSH_ENDPOINT_KEY)).toBe(false);
  });

  it("is stored when the settings find this browser's row, and removed when they drop a subscription without one", async () => {
    await subscribed("https://fcm.googleapis.com/fcm/send/mine", KEY, true);
    daemon.publicKey = KEY;
    await controller().load();
    expect(kept.get(PUSH_ENDPOINT_KEY)).toBe("https://fcm.googleapis.com/fcm/send/mine");
    daemon.devices = [];
    await controller().load();
    expect(kept.has(PUSH_ENDPOINT_KEY)).toBe(false);
  });
});
