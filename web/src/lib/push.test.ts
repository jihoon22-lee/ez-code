import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import {
  ALL_PUSH_EVENTS,
  PUSH_EVENTS,
  availability,
  base64urlDecode,
  base64urlEncode,
  clipLabel,
  createKey,
  defaultDeviceLabel,
  deleteDevice,
  deviceId,
  getPush,
  patchDevice,
  pushEnv,
  pushServiceHost,
  putContact,
  putDevice,
  testDevice,
  type PushEnv,
} from "./push";
import { hasPush, PUSH_FEATURE } from "./push-features";

afterEach(() => vi.unstubAllGlobals());

/** The real API wrapper over a stubbed fetch, so these see what goes over the wire. */
function stubFetch(answer: (url: string, init: RequestInit) => Response) {
  const fetch = vi.fn(async (url: string, init: RequestInit) => answer(url, init));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

const DEVICE = {
  id: "3mJr7AoUXx2Wqd4SqXF4tw",
  label: "Chrome · Windows",
  events: ["attention", "completed", "failed", "provider"],
  origin: "https://fcm.googleapis.com",
  created: 1765400000000,
  lastSuccess: 1765400100000,
  lastFailure: 0,
  failureStatus: 0,
  failure: "",
};

describe("the push API", () => {
  it("reads GET /api/push with the session cookie: key, contact and devices", async () => {
    const fetch = stubFetch(() => json(200, { publicKey: "BKey", contact: "mailto:me@example.com", devices: [DEVICE] }));
    await expect(getPush()).resolves.toEqual({ publicKey: "BKey", contact: "mailto:me@example.com", devices: [DEVICE] });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/push");
    expect(init.method).toBe("GET");
    expect(init.credentials).toBe("same-origin");
  });

  it("reads a fresh Daemon (no key yet) and keeps only what it knows of a device", async () => {
    stubFetch(() =>
      json(200, {
        publicKey: "",
        contact: "",
        devices: [{ id: "a", events: ["failed", "unknown", "attention"], endpoint: "https://x/secret", lastSuccess: "soon" }, { label: "no id" }, "junk"],
      }),
    );
    const settings = await getPush();
    expect(settings.publicKey).toBe("");
    expect(settings.devices).toEqual([
      { id: "a", label: "", events: ["attention", "failed"], origin: "", created: 0, lastSuccess: 0, lastFailure: 0, failureStatus: 0, failure: "" },
    ]);
    expect(JSON.stringify(settings)).not.toContain("secret");
  });

  it("does not take an answer that is not the push settings", async () => {
    stubFetch(() => new Response("<!doctype html>", { status: 200, headers: { "content-type": "text/html" } }));
    await expect(getPush()).rejects.toThrow("푸시 알림 설정을 읽지 못했습니다.");
  });

  it("keeps a missing route a 404 (a Daemon from before push)", async () => {
    stubFetch(() => new Response("404 page not found\n", { status: 404 }));
    const err = await getPush().catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(404);
  });

  it("creates the key with POST /api/push/key and no body", async () => {
    const fetch = stubFetch(() => json(200, { publicKey: "BKey" }));
    await expect(createKey()).resolves.toBe("BKey");
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/push/key");
    expect(init.method).toBe("POST");
    expect(init.body).toBeUndefined();
    stubFetch(() => json(200, { publicKey: "" }));
    await expect(createKey()).rejects.toThrow("푸시 알림 키를 받지 못했습니다.");
  });

  it("offers the four event kinds in the Daemon's canonical order", () => {
    expect(PUSH_EVENTS.map((e) => e.kind)).toEqual(["attention", "completed", "failed", "provider"]);
    expect(PUSH_EVENTS.at(-1)?.label).toBe("Provider 중단");
    expect(ALL_PUSH_EVENTS).toEqual(["attention", "completed", "failed", "provider"]);
  });

  it("registers with PUT /api/push/devices, body as given", async () => {
    const fetch = stubFetch(() => json(200, DEVICE));
    const body = {
      endpoint: "https://fcm.googleapis.com/fcm/send/abc",
      keys: { p256dh: "BCVx", auth: "BTBZ" },
      label: "Chrome · Windows",
      events: [...ALL_PUSH_EVENTS],
    };
    await expect(putDevice(body)).resolves.toEqual(DEVICE);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/push/devices");
    expect(init.method).toBe("PUT");
    expect(init.headers).toEqual({ "Content-Type": "application/json" });
    expect(JSON.parse(String(init.body))).toEqual(body);
  });

  it("changes, removes and tests one device by its ID", async () => {
    const fetch = stubFetch((_url, init) =>
      init.method === "PATCH" ? json(200, { ...DEVICE, events: ["failed"] }) : new Response(null, { status: init.method === "DELETE" ? 204 : 202 }),
    );
    await expect(patchDevice(DEVICE.id, { events: ["failed"] })).resolves.toMatchObject({ events: ["failed"] });
    await expect(deleteDevice(DEVICE.id)).resolves.toBeUndefined();
    await expect(testDevice(DEVICE.id)).resolves.toBeUndefined();
    expect(fetch.mock.calls.map(([url, init]) => [init.method, url, init.body])).toEqual([
      ["PATCH", `/api/push/devices/${DEVICE.id}`, JSON.stringify({ events: ["failed"] })],
      ["DELETE", `/api/push/devices/${DEVICE.id}`, undefined],
      ["POST", `/api/push/devices/${DEVICE.id}/test`, undefined],
    ]);
  });

  it("saves the contact with PUT /api/push/settings; the answer is the stored contact", async () => {
    const fetch = stubFetch(() => json(200, { contact: "mailto:me@example.com" }));
    await expect(putContact("mailto:me@example.com")).resolves.toBe("mailto:me@example.com");
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/push/settings");
    expect(init.method).toBe("PUT");
    expect(JSON.parse(String(init.body))).toEqual({ contact: "mailto:me@example.com" });
  });

  it("gives the Daemon's refusal as the error message", async () => {
    stubFetch(() => json(400, { error: "기기는 20대까지 등록할 수 있습니다." }));
    await expect(putDevice({ endpoint: "https://x.example/1", keys: { p256dh: "a", auth: "b" }, label: "", events: [] })).rejects.toMatchObject({
      status: 400,
      message: "기기는 20대까지 등록할 수 있습니다.",
    });
  });

  it("is offered only on a Daemon that announced push-v1", () => {
    expect(PUSH_FEATURE).toBe("push-v1");
    expect(hasPush([])).toBe(false);
    expect(hasPush(["diagnostics-v1"])).toBe(false);
    expect(hasPush(["diagnostics-v1", "push-v1"])).toBe(true);
  });
});

describe("device IDs", () => {
  // The reference comes from node:crypto, an implementation apart from the
  // WebCrypto one deviceId uses. The web suite has no Node types, so the
  // import is typed by hand (and not a literal, which tsc would resolve).
  interface NodeCrypto {
    createHash(algorithm: "sha256"): { update(data: string): { digest(): { subarray(start: number, end: number): { toString(encoding: "base64url"): string } } } };
  }
  async function nodeDeviceId(endpoint: string): Promise<string> {
    const builtin = "node:crypto";
    const { createHash } = (await import(/* @vite-ignore */ builtin)) as NodeCrypto;
    return createHash("sha256").update(endpoint).digest().subarray(0, 16).toString("base64url");
  }

  it("are base64url of the first 16 bytes of SHA-256(endpoint): 22 characters, as the Daemon makes them", async () => {
    const endpoints = [
      "https://fcm.googleapis.com/fcm/send/dGVzdC1lbmRwb2ludA:APA91bH-example_token",
      "https://updates.push.services.mozilla.com/wpush/v2/gAAAAABexample",
      "https://web.push.apple.com/QGuQyavXutnMH-example",
      "http://127.0.0.1:41237/push/d1",
    ];
    for (const endpoint of endpoints) {
      const id = await deviceId(endpoint);
      expect(id).toBe(await nodeDeviceId(endpoint));
      expect(id).toMatch(/^[A-Za-z0-9_-]{22}$/);
    }
    // A value fixed here, so a change made on both sides at once shows too:
    // printf %s https://push.example/subscription/1 | sha256sum | cut -c1-32 | xxd -r -p | base64 | tr '+/' '-_' | tr -d =
    expect(await deviceId("https://push.example/subscription/1")).toBe("f7llB8l89fs7DSrLXqT0Jg");
    expect(await deviceId("https://push.example/subscription/2")).not.toBe("f7llB8l89fs7DSrLXqT0Jg");
  });
});

describe("base64url", () => {
  it("matches RFC 4648 §10 without padding, and the URL-safe alphabet", () => {
    const bytes = (s: string) => new TextEncoder().encode(s);
    expect(["", "f", "fo", "foo", "foob", "fooba", "foobar"].map((s) => base64urlEncode(bytes(s)))).toEqual(["", "Zg", "Zm8", "Zm9v", "Zm9vYg", "Zm9vYmE", "Zm9vYmFy"]);
    expect(base64urlEncode(new Uint8Array([0xfb, 0xff, 0xbf]))).toBe("-_-_");
    expect(base64urlEncode(new Uint8Array([0xfb, 0xff]).buffer)).toBe("-_8");
  });

  it("round-trips every byte value, and reads padded input", () => {
    const all = Uint8Array.from({ length: 256 }, (_, i) => i);
    for (let n = 0; n <= 4; n++) {
      const part = all.slice(n * 50, n * 50 + 53 + n);
      expect(base64urlDecode(base64urlEncode(part))).toEqual(part);
    }
    expect(base64urlDecode("Zm9vYg==")).toEqual(new TextEncoder().encode("foob"));
    // An RFC 8291 key: 65 bytes of an uncompressed P-256 point.
    const key = base64urlDecode("BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8");
    expect(key.length).toBe(65);
    expect(key[0]).toBe(4);
  });

  it("reads views at their offset", () => {
    const buffer = new Uint8Array([1, 2, 0xfb, 0xff, 9]).buffer;
    expect(base64urlEncode(new Uint8Array(buffer, 2, 2))).toBe("-_8");
  });

  it("refuses what is not base64url", () => {
    expect(() => base64urlDecode("ab+c")).toThrow();
    expect(() => base64urlDecode("ab c")).toThrow();
    expect(() => base64urlDecode("a=b")).toThrow();
  });
});

const CHROME_DESKTOP: PushEnv = {
  secure: true,
  serviceWorker: true,
  pushManager: true,
  notification: true,
  permission: "default",
  userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  maxTouchPoints: 0,
  standalone: false,
};
const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1";
const MAC_SAFARI = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15";

describe("whether push can work in this browser", () => {
  const reason = (patch: Partial<PushEnv>) => availability({ ...CHROME_DESKTOP, ...patch })?.reason ?? null;

  it("works in a secure page with the APIs, until the user blocks notifications", () => {
    expect(availability(CHROME_DESKTOP)).toBeNull();
    expect(reason({ permission: "granted" })).toBeNull();
    expect(reason({ permission: "denied" })).toBe("denied");
  });

  it("needs a secure context first of all", () => {
    expect(reason({ secure: false })).toBe("insecure");
    expect(reason({ secure: false, serviceWorker: false, pushManager: false })).toBe("insecure");
    expect(reason({ secure: false, userAgent: IPHONE })).toBe("insecure");
  });

  it("needs the service worker, push and notification APIs", () => {
    expect(reason({ serviceWorker: false })).toBe("unsupported");
    expect(reason({ pushManager: false })).toBe("unsupported");
    expect(reason({ notification: false, permission: "" })).toBe("unsupported");
  });

  it("tells an iPhone or iPad tab to use the Home Screen app, before saying the API is missing", () => {
    expect(reason({ userAgent: IPHONE, pushManager: false, notification: false })).toBe("ios-home-screen");
    expect(reason({ userAgent: IPHONE })).toBe("ios-home-screen");
    // iPadOS asks for the desktop site as a Mac with a touch screen.
    expect(reason({ userAgent: MAC_SAFARI, maxTouchPoints: 5, pushManager: false })).toBe("ios-home-screen");
    // Installed on the Home Screen: push works, or the iOS is too old for it.
    expect(reason({ userAgent: IPHONE, standalone: true })).toBeNull();
    expect(reason({ userAgent: IPHONE, standalone: true, pushManager: false })).toBe("unsupported");
    // Safari on a Mac pushes from a tab.
    expect(reason({ userAgent: MAC_SAFARI })).toBeNull();
  });

  it("explains every reason in Korean", () => {
    const messages = (["insecure", "ios-home-screen", "unsupported", "denied"] as const).map(
      (r) =>
        availability({
          ...CHROME_DESKTOP,
          ...{ insecure: { secure: false }, "ios-home-screen": { userAgent: IPHONE }, unsupported: { pushManager: false }, denied: { permission: "denied" as const } }[r],
        })!.message,
    );
    expect(messages[0]).toContain("HTTPS");
    expect(messages[1]).toContain("홈 화면에 추가");
    expect(messages[2]).toContain("지원하지 않습니다");
    expect(messages[3]).toContain("차단");
  });

  it("reads the environment from the window", () => {
    const standalone = { matches: true };
    const source = {
      isSecureContext: true,
      navigator: { userAgent: IPHONE, maxTouchPoints: 5, serviceWorker: {} },
      Notification: { permission: "granted" as const },
      PushManager: function PushManager() {},
      matchMedia: (query: string) => (query === "(display-mode: standalone)" ? standalone : { matches: false }),
    };
    expect(pushEnv(source)).toEqual({
      secure: true,
      serviceWorker: true,
      pushManager: true,
      notification: true,
      permission: "granted",
      userAgent: IPHONE,
      maxTouchPoints: 5,
      standalone: true,
    });
    expect(pushEnv({ ...source, matchMedia: () => ({ matches: false }), navigator: { ...source.navigator, standalone: true } }).standalone).toBe(true);
    expect(pushEnv({ ...source, matchMedia: () => ({ matches: false }) }).standalone).toBe(false);
    expect(pushEnv({ isSecureContext: false, navigator: { userAgent: "x" } })).toMatchObject({
      secure: false,
      serviceWorker: false,
      pushManager: false,
      notification: false,
      permission: "",
    });
    expect(pushEnv(undefined).secure).toBe(false);
  });
});

describe("the name a new device gets", () => {
  it("is the browser and the system", () => {
    const cases: [string, number, string][] = [
      [CHROME_DESKTOP.userAgent, 0, "Chrome · Windows"],
      [IPHONE, 5, "Safari · iPhone"],
      [MAC_SAFARI, 0, "Safari · macOS"],
      [MAC_SAFARI, 5, "Safari · iPad"],
      ["Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", 0, "Firefox · Linux"],
      [`${CHROME_DESKTOP.userAgent} Edg/131.0.0.0`, 0, "Edge · Windows"],
      [`${CHROME_DESKTOP.userAgent} Whale/4.29.282.14`, 0, "Whale · Windows"],
      [
        "Mozilla/5.0 (Linux; Android 14; SM-S918N) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/26.0 Chrome/122.0.0.0 Mobile Safari/537.36",
        5,
        "Samsung Internet · Android",
      ],
      ["Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36", 5, "Chrome · Android"],
      [
        "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1",
        5,
        "Chrome · iPhone",
      ],
      ["Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/159.0.0.0 Safari/537.36", 0, "Chrome · Linux"],
      ["", 0, "브라우저"],
    ];
    for (const [ua, touch, label] of cases) {
      expect(defaultDeviceLabel(ua, touch), ua).toBe(label);
      expect(Array.from(defaultDeviceLabel(ua, touch)).length).toBeLessThanOrEqual(60);
    }
  });

  it("is trimmed to 60 characters without splitting one", () => {
    expect(clipLabel("  내 노트북  ")).toBe("내 노트북");
    expect(Array.from(clipLabel("가".repeat(80)))).toHaveLength(60);
    const emoji = clipLabel("😀".repeat(70));
    expect(Array.from(emoji)).toHaveLength(60);
    expect(emoji).toBe("😀".repeat(60));
  });

  it("shows a push service by its host", () => {
    expect(pushServiceHost("https://fcm.googleapis.com")).toBe("fcm.googleapis.com");
    expect(pushServiceHost("http://127.0.0.1:41237")).toBe("127.0.0.1:41237");
    expect(pushServiceHost("")).toBe("");
  });
});
