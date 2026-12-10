import { devices, expect, test, type BrowserContext, type Locator, type Page } from "@playwright/test";
import { spawn, type ChildProcess } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync } from "node:fs";
import { join, resolve } from "node:path";
import { openPrivateBrowser } from "./private-browser";

// Run by the push suite of scripts/test-stack on an isolated instance with
// the test model control on (the Daemon then accepts http://127.0.0.1
// endpoints), against the mock push server (scripts/push-mock-server.mjs),
// which this spec starts and stops itself.
//
// Nothing here reaches a real push service. Before any page script runs,
// every request that is not to a loopback host is aborted (fail closed), and
// the page's PushManager is replaced with a stand-in that hands out a device
// the mock server minted, so the browser's own subscribe() never runs.

const shots = process.env.EZ_PUSH_SCREENSHOTS;
const SECTION = "푸시 알림 (이 기기)";
const SWITCH = "이 기기로 푸시 알림 받기";
/** Where the stand-in keeps its subscription, so a reload finds it as a browser would. */
const STUB_STATE = "ez-push-live-subscription";
const LOOPBACK = ["127.0.0.1", "localhost", "[::1]"];

/** A browser of the mock push server: its endpoint and the keys a real one would make. */
interface MockDevice {
  id: string;
  endpoint: string;
  keys: { p256dh: string; auth: string };
}

/** One push the mock server took, decrypted, with what it found of the VAPID header. */
interface Received {
  at: number;
  headers: Record<string, string | number>;
  vapid: { aud: string; exp: number; sub?: string; valid: boolean };
  payload: { v: number; kind: string; title: string; body: string; tag: string; session: string; url: string } | null;
  status: number;
  error?: string;
}

interface PushDevice {
  id: string;
  label: string;
  events: string[];
  origin: string;
  lastSuccess: number;
  lastFailure: number;
  failure: string;
}

let mock: { origin: string; child: ChildProcess } | null = null;

const enabled = () => process.env.EZ_CODE_TEST_PUSH === "1";

async function startMock() {
  const root = realpathSync(process.env.EZ_CODE_INSTANCE_ROOT!);
  const stateDir = mkdtempSync(join(root, "push-mock-"));
  const child = spawn(process.execPath, [resolve("../scripts/push-mock-server.mjs"), "--state-dir", stateDir], {
    stdio: ["ignore", "ignore", "inherit"],
  });
  mock = { origin: "", child };
  const serverFile = join(stateDir, "server.json");
  const deadline = Date.now() + 15_000;
  for (;;) {
    if (child.exitCode !== null || child.signalCode !== null) throw new Error(`The mock push server ended (${child.exitCode ?? child.signalCode})`);
    if (Date.now() > deadline) throw new Error("The mock push server did not write server.json in 15 s");
    if (existsSync(serverFile)) {
      try {
        const server: { origin: string; port: number; pid: number } = JSON.parse(readFileSync(serverFile, "utf8"));
        // The process this spec stops is the one it started, and the one that answers.
        expect(server.pid, "server.json names the process this spec started").toBe(child.pid);
        expect(new URL(server.origin).hostname).toBe("127.0.0.1");
        mock.origin = server.origin;
        return;
      } catch (err) {
        if (!(err instanceof SyntaxError)) throw err;
      }
    }
    await new Promise((r) => setTimeout(r, 100));
  }
}

async function stopMock() {
  const child = mock?.child;
  mock = null;
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const ended = new Promise((r) => child.once("exit", r));
  child.kill("SIGTERM");
  const timer = new Promise((r) => setTimeout(r, 5000));
  await Promise.race([ended, timer]);
  if (child.exitCode === null && child.signalCode === null) {
    child.kill("SIGKILL");
    await ended;
  }
}

async function control<T>(path: string, body?: object): Promise<T> {
  const res = await fetch(mock!.origin + path, body ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) } : {});
  expect(res.ok, `${path} answered ${res.status}`).toBe(true);
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

const mintDevice = () => control<MockDevice>("/control/devices", {});
const received = (device: MockDevice) => control<Received[]>(`/control/received?device=${encodeURIComponent(device.id)}`);
/** The mock server's next `count` answers for the device. */
const answerNext = (device: MockDevice, status: number, count = 1) => control("/control/next", { device: device.id, status, count });

/** Waits for `count` pushes the device took (2xx) that match, then a moment more to see there is no extra one. */
async function delivered(device: MockDevice, count: number, match: (r: Received) => boolean = () => true): Promise<Received[]> {
  const took = async () => (await received(device)).filter((r) => r.status >= 200 && r.status < 300 && match(r));
  await expect.poll(async () => (await took()).length, { timeout: 30_000 }).toBeGreaterThanOrEqual(count);
  await new Promise((r) => setTimeout(r, 1000));
  const all = await took();
  expect(all).toHaveLength(count);
  return all;
}

function header(push: Received, name: string): string | undefined {
  // The mock push service names them ttl, urgency, topic, contentEncoding, contentType.
  const norm = (k: string) => k.replace(/[^a-z0-9]/gi, "").toLowerCase();
  const key = Object.keys(push.headers).find((k) => norm(k) === norm(name));
  // The mock push service records TTL as a number and the others as text.
  return key === undefined ? undefined : String(push.headers[key]);
}

/** The Daemon's ID of a subscription: base64url(SHA-256(endpoint)[:16]). */
const daemonId = (endpoint: string) => createHash("sha256").update(endpoint).digest().subarray(0, 16).toString("base64url");

/**
 * Runs in every page of the context before its own scripts: a PushManager
 * that hands out the mock server's device instead of asking the browser's
 * push service, and keeps the subscription in localStorage (a reload finds it,
 * as it would find a real one).
 */
function pushStandIn(device: { endpoint: string; p256dh: string; auth: string; state: string }) {
  // The headless Chromium shell has no notification service and reports
  // "denied" whatever the context grants; the stand-in answers like a browser
  // whose user allowed notifications. Showing them is not part of this test.
  if (typeof Notification !== "undefined") {
    Object.defineProperty(Notification, "permission", { get: () => "granted", configurable: true });
    Notification.requestPermission = () => Promise.resolve("granted" as NotificationPermission);
  }
  const decode = (text: string) => {
    const b64 = text.replace(/=+$/, "").replace(/-/g, "+").replace(/_/g, "/");
    const binary = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
    return Uint8Array.from(binary, (c) => c.charCodeAt(0)).buffer;
  };
  const encode = (key: BufferSource) => {
    const bytes = key instanceof ArrayBuffer ? new Uint8Array(key) : new Uint8Array(key.buffer, key.byteOffset, key.byteLength);
    return btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  };
  type Held = { endpoint: string; p256dh: string; auth: string; key: string };
  const held = (): Held | null => {
    try {
      return JSON.parse(localStorage.getItem(device.state) ?? "null");
    } catch {
      return null;
    }
  };
  const subscription = (state: Held) => {
    const s = Object.create(PushSubscription.prototype);
    Object.defineProperties(s, {
      endpoint: { value: state.endpoint, enumerable: true },
      expirationTime: { value: null, enumerable: true },
      options: { value: { applicationServerKey: decode(state.key), userVisibleOnly: true }, enumerable: true },
      getKey: { value: (name: string) => decode(name === "p256dh" ? state.p256dh : state.auth) },
      toJSON: { value: () => ({ endpoint: state.endpoint, expirationTime: null, keys: { p256dh: state.p256dh, auth: state.auth } }) },
    });
    return s as PushSubscription;
  };
  PushManager.prototype.subscribe = async function (options?: PushSubscriptionOptionsInit) {
    const key = options?.applicationServerKey;
    if (!key || options?.userVisibleOnly !== true) throw new DOMException("userVisibleOnly and applicationServerKey are required", "NotAllowedError");
    const text = typeof key === "string" ? key.replace(/=+$/, "") : encode(key);
    const current = held();
    if (current && current.key !== text) throw new DOMException("A subscription with a different applicationServerKey exists.", "InvalidStateError");
    const state = current ?? { endpoint: device.endpoint, p256dh: device.p256dh, auth: device.auth, key: text };
    localStorage.setItem(device.state, JSON.stringify(state));
    return subscription(state);
  };
  PushManager.prototype.getSubscription = async function () {
    const current = held();
    return current ? subscription(current) : null;
  };
  PushSubscription.prototype.unsubscribe = async function () {
    localStorage.removeItem(device.state);
    return true;
  };
  Object.defineProperty(window, "__ezPushStandIn", { value: device.endpoint });
}

/** Fail closed to loopback, allow notifications, and put the stand-in in place: before any page opens. */
async function guard(context: BrowserContext, device: MockDevice) {
  await context.route("**/*", (route) => {
    const { protocol, hostname } = new URL(route.request().url());
    const loopback = (protocol === "http:" || protocol === "https:") && LOOPBACK.includes(hostname);
    return loopback ? route.continue() : route.abort("blockedbyclient");
  });
  await context.grantPermissions(["notifications"]);
  await context.addInitScript(pushStandIn, { endpoint: device.endpoint, p256dh: device.keys.p256dh, auth: device.keys.auth, state: STUB_STATE });
}

/** The stand-in is in place and notifications are allowed: what turning push on needs here. */
async function expectReady(page: Page, device: MockDevice) {
  expect(await page.evaluate(() => (window as unknown as { __ezPushStandIn?: string }).__ezPushStandIn)).toBe(device.endpoint);
  expect(await page.evaluate(() => Notification.permission), "notifications allowed by the stand-in").toBe("granted");
}

async function heldSubscription(page: Page, state = STUB_STATE): Promise<{ endpoint: string; key: string } | null> {
  return page.evaluate((key) => JSON.parse(localStorage.getItem(key) ?? "null"), state);
}

async function registrations(page: Page): Promise<string[]> {
  return page.evaluate(async () => (await navigator.serviceWorker.getRegistrations()).map((r) => r.scope));
}

async function pushState(page: Page, base: string): Promise<{ publicKey: string; contact: string; devices: PushDevice[] }> {
  const res = await page.request.get(`${base}/api/push`);
  expect(res.ok()).toBeTruthy();
  return res.json();
}

async function row(page: Page, base: string, id: string): Promise<PushDevice | undefined> {
  return (await pushState(page, base)).devices.find((d) => d.id === id);
}

async function openPushSettings(page: Page): Promise<Locator> {
  const dialog = page.getByRole("dialog", { name: "설정" });
  if (!(await dialog.isVisible())) await page.getByRole("banner").getByRole("button", { name: "설정", exact: true }).click();
  const section = dialog.getByRole("region", { name: SECTION });
  await expect(section).toBeVisible();
  await section.scrollIntoViewIfNeeded();
  return section;
}

async function shot(page: Page, section: Locator, name: string) {
  if (!shots) return;
  mkdirSync(shots, { recursive: true });
  await section.scrollIntoViewIfNeeded();
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.waitForTimeout(150);
    await page.screenshot({ path: join(shots, `${name}-${scheme}.png`) });
  }
  await page.emulateMedia({ colorScheme: "dark" });
}

test.describe("푸시 알림", () => {
  test.describe.configure({ mode: "serial" });
  test.skip(!enabled(), "Run scripts/test-stack push");

  test.beforeAll(async () => {
    if (enabled()) await startMock();
  });

  test.afterAll(async () => {
    await stopMock();
  });

  test("푸시: 기본은 꺼짐, 켜면 이 기기로 시험 알림이 가고, 410과 다른 기기의 삭제 뒤에는 꺼지며, sw.js가 없어도 화면이 열린다 (데스크톱)", async ({ browser }) => {
    test.setTimeout(240_000);
    const device = await mintDevice();
    const id = daemonId(device.endpoint);
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
    await guard(context, device);
    const page = await context.newPage();
    await page.emulateMedia({ colorScheme: "dark" });
    const puts: string[] = [];
    page.on("request", (r) => void (r.method() === "PUT" && new URL(r.url()).pathname === "/api/push/devices" && puts.push(r.url())));
    const { base, headers } = await openPrivateBrowser(page);
    await expectReady(page, device);

    // Off by default: no service worker, and nothing of this browser on the Daemon.
    // (publicKey is "" on a fresh instance; another step of the suite may have made it.)
    expect(await registrations(page)).toEqual([]);
    const fresh = await pushState(page, base);
    expect(typeof fresh.publicKey).toBe("string");
    expect(fresh.devices.some((d) => d.id === id)).toBe(false);

    // Opening the settings only reads.
    let section = await openPushSettings(page);
    const toggle = () => section.getByRole("switch", { name: SWITCH });
    await expect(toggle()).toHaveAttribute("aria-checked", "false");
    expect(await registrations(page)).toEqual([]);
    expect(puts).toEqual([]);

    // On: the worker is registered and the device is listed as this one.
    await toggle().click();
    await expect(toggle()).toHaveAttribute("aria-checked", "true", { timeout: 30_000 });
    const mine = () => section.locator('li[aria-current="true"]');
    await expect(mine()).toContainText("이 기기");
    await expect(section.getByRole("status")).toHaveText("이 기기에서 푸시 알림을 켰습니다.");
    expect(await registrations(page)).toEqual([`${base}/`]);
    const on = await pushState(page, base);
    expect(on.publicKey).not.toBe("");
    expect(on.devices.find((d) => d.id === id)).toMatchObject({ events: ["attention", "completed", "failed", "provider"], origin: mock!.origin });
    // The stand-in was asked with the Daemon's key; the browser's own subscribe() never ran.
    expect((await heldSubscription(page))?.key).toBe(on.publicKey.replace(/=+$/, ""));
    expect(puts).toHaveLength(1);

    // A test push reaches the mock server once, signed and encrypted for this device.
    await mine().getByRole("button", { name: "시험 알림 보내기" }).click();
    await expect(section.getByRole("status")).toHaveText("푸시 서비스가 시험 알림을 받았습니다. 곧 이 기기에 알림이 나타납니다.", { timeout: 20_000 });
    const [push] = await delivered(device, 1);
    expect(push.payload).toEqual({ v: 1, kind: "test", title: "ez-code 알림 시험", body: "이 기기로 알림이 도착했습니다.", tag: "ez-test", session: "", url: "/" });
    expect(push.vapid.valid).toBe(true);
    expect(push.vapid.aud).toBe(mock!.origin);
    // The contact is empty by default, and then the JWT has no sub.
    if (on.contact === "") expect(push.vapid.sub ?? "", "no contact is set, so no sub").toBe("");
    expect(header(push, "TTL")).toBe("60");
    expect(header(push, "Urgency")).toBe("normal");
    expect(header(push, "Content-Encoding")).toBe("aes128gcm");
    await expect(mine()).not.toContainText("마지막 성공 없음");

    // What the device is notified of: each checkbox is one PATCH.
    const completed = mine().getByRole("checkbox", { name: "작업 완료" });
    await completed.click();
    await expect(completed).not.toBeChecked();
    await expect.poll(async () => (await row(page, base, id))?.events).toEqual(["attention", "failed", "provider"]);
    await completed.click();
    await expect(completed).toBeChecked();
    await expect.poll(async () => (await row(page, base, id))?.events).toEqual(["attention", "completed", "failed", "provider"]);

    // Renamed.
    await mine().getByRole("button", { name: "이름 바꾸기" }).click();
    await mine().getByRole("textbox", { name: "기기 이름" }).fill("시험 기기");
    await mine().getByRole("button", { name: "이름 저장" }).click();
    await expect(mine()).toHaveAttribute("aria-label", "시험 기기");
    await expect.poll(async () => (await row(page, base, id))?.label).toBe("시험 기기");
    await shot(page, section, "push-desktop");

    // A push service that keeps failing: the row says why, in the Daemon's words.
    await answerNext(device, 500, 3);
    await mine().getByRole("button", { name: "시험 알림 보내기" }).click();
    await expect(section.getByRole("alert")).toContainText("시험 알림을 보내지 못했습니다.", { timeout: 40_000 });
    await expect(mine()).toContainText("마지막 실패");
    const failed = await row(page, base, id);
    expect(failed?.lastFailure).toBeGreaterThan(0);
    expect(failed?.failure).not.toBe("");
    await expect(mine()).toContainText(failed!.failure);
    await shot(page, section, "push-desktop-failure");

    // 410: the Daemon removes the device; here push turns off and the subscription is dropped, not registered again.
    await answerNext(device, 410);
    await mine().getByRole("button", { name: "시험 알림 보내기" }).click();
    await expect(section.getByRole("alert")).toContainText("이 기기의 등록이 지워졌습니다", { timeout: 30_000 });
    await expect(toggle()).toHaveAttribute("aria-checked", "false");
    expect(await row(page, base, id)).toBeUndefined();
    expect(await heldSubscription(page)).toBeNull();
    expect(puts).toHaveLength(1);

    // On again: a new row, and pushes arrive again.
    await toggle().click();
    await expect(toggle()).toHaveAttribute("aria-checked", "true", { timeout: 30_000 });
    expect(puts).toHaveLength(2);
    await mine().getByRole("button", { name: "시험 알림 보내기" }).click();
    await delivered(device, 2, (r) => r.payload?.kind === "test");
    // The page's own read-back is done before the row goes, so it is the reload below that finds it gone.
    await expect(section.getByRole("status")).toHaveText("푸시 서비스가 시험 알림을 받았습니다. 곧 이 기기에 알림이 나타납니다.", { timeout: 20_000 });

    // Removed from another device: after a reload this browser shows off, drops its subscription and registers nothing.
    const removed = await page.request.delete(`${base}/api/push/devices/${id}`, { headers });
    expect(removed.status()).toBe(204);
    expect(await heldSubscription(page)).not.toBeNull();
    await page.reload();
    section = await openPushSettings(page);
    await expect(toggle()).toHaveAttribute("aria-checked", "false");
    await expect.poll(() => heldSubscription(page)).toBeNull();
    expect(await row(page, base, id)).toBeUndefined();
    expect(puts).toHaveLength(2);

    // On, then off from the device list: the row and the subscription both go.
    await toggle().click();
    await expect(toggle()).toHaveAttribute("aria-checked", "true", { timeout: 30_000 });
    await mine().getByRole("button", { name: "기기 삭제" }).click();
    await expect(toggle()).toHaveAttribute("aria-checked", "false");
    await expect(section.getByRole("status")).toHaveText("이 기기의 푸시 알림을 껐습니다.");
    expect(await row(page, base, id)).toBeUndefined();
    expect(await heldSubscription(page)).toBeNull();

    // A rollback to a version without sw.js: the registered worker has no fetch
    // handler, so the page still loads from the network and opens; the failed
    // update check leaves the registration in place.
    await context.route("**/sw.js", (route) => route.fulfill({ status: 404, contentType: "text/plain; charset=utf-8", body: "404 page not found\n" }));
    await page.reload();
    await expect(page.getByRole("button", { name: "전체 프로젝트로 이동" })).toBeVisible();
    await expect(page.getByRole("banner").getByRole("button", { name: "설정", exact: true })).toBeVisible();
    expect(await page.evaluate(async () => (await fetch("/sw.js", { cache: "no-store" })).status)).toBe(404);
    const update = await page.evaluate(async () => {
      const registration = await navigator.serviceWorker.getRegistration();
      if (!registration) return "none";
      try {
        await registration.update();
        return "updated";
      } catch (err) {
        return (err as Error).name;
      }
    });
    test.info().annotations.push({ type: "sw.js 404 update", description: update });
    expect(update).not.toBe("none");
    expect(await registrations(page)).toEqual([`${base}/`]);
    await context.unroute("**/sw.js");
    await context.close();
  });

  test("푸시: 모바일 390×844에서 한 열로 보이고, iPhone 탭에서는 홈 화면 앱을 안내한다", async ({ browser }) => {
    test.setTimeout(120_000);
    const device = await mintDevice();
    const other = await mintDevice();
    const android = devices["Pixel 7"].userAgent;
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, userAgent: android });
    await guard(context, device);
    const page = await context.newPage();
    await page.emulateMedia({ colorScheme: "dark" });
    const { base, headers } = await openPrivateBrowser(page);
    await expectReady(page, device);

    // Another browser's device, so the list shows both kinds of rows. The key
    // exists since the desktop test; POST /api/push/key only returns it then.
    expect((await page.request.post(`${base}/api/push/key`, { headers })).ok()).toBeTruthy();
    const put = await page.request.put(`${base}/api/push/devices`, {
      headers,
      data: { endpoint: other.endpoint, keys: other.keys, label: "Firefox · Linux", events: ["attention", "failed"] },
    });
    expect(put.ok()).toBeTruthy();

    const section = await openPushSettings(page);
    const toggle = section.getByRole("switch", { name: SWITCH });
    await toggle.click();
    await expect(toggle).toHaveAttribute("aria-checked", "true", { timeout: 30_000 });
    await expect(section.locator('li[aria-current="true"]')).toContainText("Chrome · Android");
    // This device first, and the other browser's row (an earlier step may have left more).
    await expect(section.getByRole("listitem").first()).toHaveAttribute("aria-current", "true");
    await expect(section.getByRole("listitem", { name: "Firefox · Linux" })).toBeVisible();

    // One column: nothing wider than the screen, neither the page nor the dialog's own scroller.
    const overflow = await section.evaluate((node) => {
      const pane = node.closest(".overflow-y-auto") as HTMLElement;
      return { page: document.documentElement.scrollWidth - window.innerWidth, pane: pane.scrollWidth - pane.clientWidth };
    });
    expect(overflow.page).toBeLessThanOrEqual(0);
    expect(overflow.pane).toBeLessThanOrEqual(0);
    await shot(page, section, "push-mobile");

    // Leave the instance as it was.
    await section.locator('li[aria-current="true"]').getByRole("button", { name: "기기 삭제" }).click();
    await expect(toggle).toHaveAttribute("aria-checked", "false");
    expect((await page.request.delete(`${base}/api/push/devices/${daemonId(other.endpoint)}`, { headers })).status()).toBe(204);
    await context.close();

    // An iPhone tab (not the Home Screen app) is told how to get push, and nothing else.
    const iphone = await browser.newContext({ ...devices["iPhone 13"], viewport: { width: 390, height: 844 } });
    await guard(iphone, device);
    const tab = await iphone.newPage();
    await tab.emulateMedia({ colorScheme: "dark" });
    await openPrivateBrowser(tab);
    const told = await openPushSettings(tab);
    await expect(told).toContainText("홈 화면에 추가");
    await expect(told.getByRole("switch")).toHaveCount(0);
    expect(await registrations(tab)).toEqual([]);
    if (shots) await tab.screenshot({ path: join(shots, "push-mobile-iphone-tab-dark.png") });
    await iphone.close();
  });
});
