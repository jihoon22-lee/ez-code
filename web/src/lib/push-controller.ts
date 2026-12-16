// The push settings of this browser, free of React so the flows can be tested
// (the diagnostics-loader pattern): the settings section renders the snapshot
// and calls the actions.
//
// - Opening the settings only reads: GET /api/push, and the subscription of a
//   service worker registered earlier (getRegistration, never register()).
//   Nothing is registered until the user turns push on.
// - Push is on in this browser while its subscription has a row on the
//   Daemon. A subscription without one (a restore that rolled the rows back,
//   a 410 from the push service, a removal from another device) is off: it is
//   dropped here, and registered again only when the user turns push on.
// - Only turning push on asks for permission, creates the Daemon's key,
//   registers the worker and subscribes.
// - One operation at a time, across this browser's tabs as well: a read never
//   runs between a subscribe and the PUT that gives it its row, where it
//   would take the new subscription for a stale one.
import { rememberPushEndpoint } from "./push-endpoint-store";
import { ApiError } from "./api";
import {
  ALL_PUSH_EVENTS,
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
  putContact,
  putDevice,
  testDevice,
  type PushDevice,
  type PushEventKind,
  type PushUnavailable,
} from "./push";

/** A subscription as the controller uses it: PushSubscription, or the live test's stand-in. */
export interface PushSubscriptionLike {
  readonly endpoint: string;
  readonly options?: { readonly applicationServerKey: ArrayBuffer | null };
  getKey(name: "p256dh" | "auth"): ArrayBuffer | null;
  unsubscribe(): Promise<boolean>;
}

export interface PushManagerLike {
  getSubscription(): Promise<PushSubscriptionLike | null>;
  subscribe(options: { userVisibleOnly: boolean; applicationServerKey: BufferSource }): Promise<PushSubscriptionLike>;
}

export interface PushWorkerRegistration {
  readonly pushManager: PushManagerLike;
}

/** navigator.serviceWorker, as far as push needs it. */
export interface PushWorkerContainer {
  register(scriptURL: string): Promise<PushWorkerRegistration>;
  getRegistration(): Promise<PushWorkerRegistration | undefined>;
  readonly ready: Promise<PushWorkerRegistration>;
}

/** The browser as the controller uses it; the tests give a fake one. */
export interface PushBrowser {
  /** Why push cannot work here, or null. */
  availability(): PushUnavailable | null;
  requestPermission(): Promise<NotificationPermission>;
  /** Read only once availability() said push can work. */
  serviceWorker(): PushWorkerContainer;
  /** The name a new device gets. */
  label(): string;
  /** Runs `work` while no other tab of this browser runs one (Web Locks), or at once without them. */
  exclusive<T>(work: () => Promise<T>): Promise<T>;
}

/** The service worker (web/public/sw.js): push and notificationclick only. */
export const SERVICE_WORKER_URL = "/sw.js";
const LOCK_NAME = "ez-code-push";

/** This browser. Every global is read when used, never when the module loads. */
export const browserPush: PushBrowser = {
  availability: () => availability(pushEnv()),
  requestPermission: () => Notification.requestPermission(),
  serviceWorker: () => navigator.serviceWorker,
  label: () => defaultDeviceLabel(navigator.userAgent, navigator.maxTouchPoints),
  exclusive: async (work) => {
    if (!navigator.locks) return work();
    let started = false;
    try {
      return await navigator.locks.request(LOCK_NAME, () => {
        started = true;
        return work();
      });
    } catch (err) {
      // A browser that refuses the lock itself still gets its settings.
      if (started) throw err;
      return work();
    }
  },
};

/** The action running, for the section's progress text and disabled controls. */
export type PushBusy = "" | "enable" | "disable" | "events" | "label" | "test" | "remove" | "contact";

export interface PushSnapshot {
  /** A read has finished, with or without an error. */
  loaded: boolean;
  /** Why push cannot work in this browser; the section shows nothing else then. */
  unavailable: PushUnavailable | null;
  publicKey: string;
  contact: string;
  devices: PushDevice[];
  /** This browser's device ID while push is on here; "" while it is off. */
  current: string;
  /** This browser's subscription was made with another key than the Daemon's: no push can reach it. */
  staleKey: boolean;
  busy: PushBusy;
  /** The device the running action is for. */
  target: string;
  /** Why the last read failed; "" after a success. */
  loadError: string;
  /** The last action's outcome. */
  error: string;
  notice: string;
}

export const emptyPush: PushSnapshot = {
  loaded: false,
  unavailable: null,
  publicKey: "",
  contact: "",
  devices: [],
  current: "",
  staleKey: false,
  busy: "",
  target: "",
  loadError: "",
  error: "",
  notice: "",
};

export interface PushControllerOptions {
  /** How long turning push on waits for the service worker to become active. */
  readyTimeoutMs?: number;
  /** How long turning push on waits for the permission prompt to be answered. */
  permissionTimeoutMs?: number;
  /** When the outcome of a test push is read back, each wait after the one before. */
  testFollowUps?: readonly number[];
  sleep?: (ms: number) => Promise<void>;
}

const READY_TIMEOUT_MS = 30_000;
// Firefox leaves the request open when its doorhanger is dismissed by clicking elsewhere.
const PERMISSION_TIMEOUT_MS = 60_000;
const PERMISSION_UNANSWERED = "알림 권한 요청에 답하지 않았습니다. 주소창의 알림 아이콘에서 허용한 뒤 다시 켜세요.";
const SUBSCRIPTION_LOST = "이 기기의 푸시 등록이 없어져 알림을 껐습니다. 다시 켜면 이 기기로 알림이 옵니다.";
// The Daemon tries a push up to three times, 1 s and 4 s apart, before it
// writes a failure on the row: read back at 1.5, 4.5, 9.5 and 17.5 s.
const TEST_FOLLOW_UPS = [1500, 3000, 5000, 8000];

const DENIED = "알림 권한이 허용되지 않아 푸시 알림을 켜지 못했습니다.";

function describe(err: unknown, fallback = "요청을 처리하지 못했습니다."): string {
  // The browser's own messages are in English and name its internals.
  if (typeof DOMException !== "undefined" && err instanceof DOMException) {
    if (err.name === "NotAllowedError") return DENIED;
    if (err.name === "AbortError") return "브라우저가 푸시 서비스에 등록하지 못했습니다. 네트워크 연결과 브라우저 설정을 확인하세요.";
    return `${fallback} (${err.name})`;
  }
  // The Daemon's refusals are sentences written for the user.
  return err instanceof Error && err.message ? err.message : fallback;
}

/** A device that is gone already counts as removed. */
function unlessGone(err: unknown): void {
  if (!(err instanceof ApiError && err.status === 404)) throw err;
}

function within<T>(promise: Promise<T>, ms: number, message: string): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(message)), ms);
    promise.then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (err) => {
        clearTimeout(timer);
        reject(err);
      },
    );
  });
}

/** The key the subscription was made with (base64url), null when the browser does not say. */
function subscribedKey(subscription: PushSubscriptionLike): string | null {
  const key = subscription.options?.applicationServerKey;
  return key ? base64urlEncode(key) : null;
}

const plainKey = (key: string) => key.replace(/=+$/, "");

function keyOf(subscription: PushSubscriptionLike, name: "p256dh" | "auth"): string {
  const key = subscription.getKey(name);
  if (!key || key.byteLength === 0) throw new Error("브라우저가 푸시 구독의 암호 키를 주지 않았습니다.");
  return base64urlEncode(key);
}

function upsert(devices: PushDevice[], device: PushDevice): PushDevice[] {
  return devices.some((d) => d.id === device.id) ? devices.map((d) => (d.id === device.id ? device : d)) : [...devices, device];
}

/** What a read-back says about a test push; null while it is still out. */
function testOutcome(before: PushDevice | undefined, after: PushDevice | undefined, here: boolean): Partial<PushSnapshot> | null {
  if (!after) {
    return {
      notice: "",
      error: here
        ? "푸시 서비스가 이 구독으로는 더 보낼 수 없다고 답해 이 기기의 등록이 지워졌습니다. 다시 켜면 새로 등록합니다."
        : "푸시 서비스가 그 구독으로는 더 보낼 수 없다고 답해 그 기기의 등록이 지워졌습니다.",
    };
  }
  if (after.lastFailure > (before?.lastFailure ?? 0)) {
    return { notice: "", error: `시험 알림을 보내지 못했습니다. ${after.failure}`.trim() };
  }
  if (after.lastSuccess > (before?.lastSuccess ?? 0)) {
    return {
      error: "",
      notice: here
        ? "푸시 서비스가 시험 알림을 받았습니다. 곧 이 기기에 알림이 나타납니다."
        : "푸시 서비스가 시험 알림을 받았습니다. 그 기기에 알림이 나타나는지 확인하세요.",
    };
  }
  return null;
}

export class PushController {
  private snapshot: PushSnapshot = emptyPush;
  private readonly listeners = new Set<() => void>();
  private queue: Promise<unknown> = Promise.resolve();
  /** Bumped by every action: a test's read-back stops once something else happened. */
  private epoch = 0;

  constructor(
    private readonly browser: PushBrowser,
    private readonly options: PushControllerOptions = {},
  ) {}

  // For useSyncExternalStore: stable functions, one snapshot object per change.
  readonly getSnapshot = (): PushSnapshot => this.snapshot;

  readonly subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  private set(patch: Partial<PushSnapshot>) {
    this.snapshot = { ...this.snapshot, ...patch };
    for (const listener of this.listeners) listener();
  }

  /** Runs after everything queued before, in this tab and (Web Locks) in the others. */
  private serial<T>(work: () => Promise<T>): Promise<T> {
    const run = this.queue.then(() => this.browser.exclusive(work));
    this.queue = run.catch(() => undefined);
    return run;
  }

  /** One user action: its progress, then its error or notice. Resolves true when it succeeded. */
  private action(busy: PushBusy, target: string, work: (epoch: number) => Promise<void>): Promise<boolean> {
    const epoch = ++this.epoch;
    return this.serial(async () => {
      this.set({ busy, target, error: "", notice: "" });
      try {
        await work(epoch);
        return true;
      } catch (err) {
        this.set({ error: describe(err) });
        // The device is gone: show the list as the Daemon has it now.
        if (err instanceof ApiError && err.status === 404 && epoch === this.epoch) await this.read();
        return false;
      } finally {
        this.set({ busy: "", target: "" });
      }
    });
  }

  /** Reads the Daemon's devices and this browser's subscription (when the settings open). */
  load(): Promise<void> {
    return this.serial(() => this.read());
  }

  private async subscription(): Promise<PushSubscriptionLike | null> {
    const registration = await this.browser.serviceWorker().getRegistration();
    return registration ? registration.pushManager.getSubscription() : null;
  }

  /** Never throws: a failure is the snapshot's loadError. */
  private async read(): Promise<void> {
    try {
      await this.readOnce();
    } catch (err) {
      this.set({ unavailable: null, loaded: true, loadError: describe(err, "푸시 알림 설정을 읽지 못했습니다.") });
    }
  }

  private async readOnce(): Promise<void> {
    const unavailable = this.browser.availability();
    if (unavailable) {
      this.set({ unavailable, loaded: true, loadError: "", current: "", staleKey: false });
      return;
    }
    // Nothing is dropped on a failed read: the rows are not known.
    const [settings, subscription] = await Promise.all([getPush(), this.subscription()]);
    let current = "";
    let staleKey = false;
    let notice: string | undefined;
    if (subscription) {
      const id = await deviceId(subscription.endpoint);
      if (settings.devices.some((d) => d.id === id)) {
        current = id;
        await rememberPushEndpoint(subscription.endpoint);
        const key = subscribedKey(subscription);
        staleKey = settings.publicKey === "" || (key !== null && key !== plainKey(settings.publicKey));
      } else {
        // No row on the Daemon: push is off here. Never registered again by itself.
        await subscription.unsubscribe().catch(() => false);
        notice = SUBSCRIPTION_LOST;
        await rememberPushEndpoint(null);
      }
    }
    this.set({ unavailable: null, loaded: true, loadError: "", ...settings, current, staleKey, ...(notice ? { notice } : {}) });
  }

  /**
   * Turns push on in this browser: permission, the Daemon's key, the service
   * worker, a subscription with that key, then the Daemon's row for it. Call
   * it from the click itself: browsers show the permission prompt only then.
   */
  enable(): Promise<boolean> {
    let permission: Promise<NotificationPermission>;
    try {
      // Asked before anything is awaited, while the click still counts as the user's.
      permission = Promise.resolve(this.browser.requestPermission());
    } catch (err) {
      permission = Promise.reject(err);
    }
    // A prompt can stay open for as long as the user leaves it: it is answered
    // before this joins the queue, so reads (here and in other tabs) never wait on it.
    this.set({ busy: "enable", target: "", error: "", notice: "" });
    let timer: ReturnType<typeof setTimeout> | undefined;
    const unanswered = new Promise<"timeout">((resolve) => {
      timer = setTimeout(() => resolve("timeout"), this.options.permissionTimeoutMs ?? PERMISSION_TIMEOUT_MS);
    });
    const answered = Promise.race([
      permission.then(
        (answer) => ({ answer, failure: undefined as unknown }),
        (failure: unknown) => ({ answer: "default" as NotificationPermission, failure: failure ?? new Error(DENIED) }),
      ),
      unanswered,
    ]).finally(() => clearTimeout(timer));
    return answered.then((outcome) => {
      if (outcome === "timeout") {
        // Nothing was started and nothing is queued; an answer that comes later is ignored.
        this.set({ busy: "", target: "", error: PERMISSION_UNANSWERED });
        return false;
      }
      const { answer, failure } = outcome;
      return this.action("enable", "", async () => {
        if (failure) throw failure;
        if (answer !== "granted") {
          // Blocked for good: the section says what to do instead.
          if (answer === "denied") this.set({ unavailable: this.browser.availability() });
          throw new Error(answer === "denied" ? DENIED : "알림을 허용해야 푸시 알림을 켤 수 있습니다.");
        }
        const publicKey = await createKey();
        const container = this.browser.serviceWorker();
        await container.register(SERVICE_WORKER_URL);
        // subscribe() needs an active worker; `ready` settles once it is.
        const registration = await within(
          container.ready,
          this.options.readyTimeoutMs ?? READY_TIMEOUT_MS,
          "알림 서비스 워커가 시작되지 않았습니다. 화면을 새로 고친 뒤 다시 켜세요.",
        );
        let devices = this.snapshot.devices;
        let subscription = await registration.pushManager.getSubscription();
        if (subscription && subscribedKey(subscription) !== plainKey(publicKey)) {
          // Made with another key: the push service would refuse the Daemon's pushes.
          const stale = await deviceId(subscription.endpoint);
          await subscription.unsubscribe();
          if (devices.some((d) => d.id === stale)) {
            await deleteDevice(stale).catch(unlessGone);
            devices = devices.filter((d) => d.id !== stale);
            this.set({ devices, current: "", staleKey: false });
          }
          subscription = null;
        }
        // This tab's list may predate another tab turning push on here and
        // naming the row: the Daemon's rows decide, so the row this endpoint
        // already has keeps its name and alerts. Read before subscribing, so a
        // failed read leaves no new subscription without a row.
        devices = (await getPush()).devices;
        subscription ??= await registration.pushManager.subscribe({
          userVisibleOnly: true,
          applicationServerKey: base64urlDecode(publicKey),
        });
        const id = await deviceId(subscription.endpoint);
        const existing = devices.find((d) => d.id === id);
        let device: PushDevice;
        try {
          device = await putDevice({
            endpoint: subscription.endpoint,
            keys: { p256dh: keyOf(subscription, "p256dh"), auth: keyOf(subscription, "auth") },
            label: existing ? existing.label : clipLabel(this.browser.label()),
            events: existing ? [...existing.events] : [...ALL_PUSH_EVENTS],
          });
        } catch (err) {
          // Without a row the subscription is of no use; it would be dropped at the next read anyway.
          await subscription.unsubscribe().catch(() => false);
          throw err;
        }
        await rememberPushEndpoint(subscription.endpoint);
        this.set({
          publicKey,
          devices: upsert(devices, device),
          current: id,
          staleKey: false,
          notice: "이 기기에서 푸시 알림을 켰습니다.",
        });
      });
    });
  }

  /** Turns push off in this browser: the Daemon's row first, then the subscription. */
  disable(): Promise<boolean> {
    return this.action("disable", this.snapshot.current, async () => {
      const id = this.snapshot.current;
      if (id) await deleteDevice(id).catch(unlessGone);
      const subscription = await this.subscription().catch(() => null);
      // The row is gone: whatever the browser answers, no push comes here any more.
      await subscription?.unsubscribe().catch(() => false);
      await rememberPushEndpoint(null);
      this.set({
        devices: this.snapshot.devices.filter((d) => d.id !== id),
        current: "",
        staleKey: false,
        notice: "이 기기의 푸시 알림을 껐습니다.",
      });
    });
  }

  /** What a device is notified of. */
  setEvents(id: string, events: readonly PushEventKind[]): Promise<boolean> {
    const wanted = ALL_PUSH_EVENTS.filter((kind) => events.includes(kind));
    return this.action("events", id, async () => {
      const device = await patchDevice(id, { events: wanted });
      this.set({ devices: upsert(this.snapshot.devices, device) });
    });
  }

  rename(id: string, label: string): Promise<boolean> {
    const next = clipLabel(label);
    return this.action("label", id, async () => {
      const device = await patchDevice(id, { label: next });
      this.set({ devices: upsert(this.snapshot.devices, device), notice: "기기 이름을 바꿨습니다." });
    });
  }

  /** Asks the Daemon for a test push, then reads the row back for how it went (202 is only "queued"). */
  test(id: string): Promise<boolean> {
    return this.action("test", id, async (epoch) => {
      const before = this.snapshot.devices.find((d) => d.id === id);
      // Decided now: a read-back after a 410 finds this browser's row gone and push off.
      const here = id === this.snapshot.current;
      await testDevice(id);
      this.set({ notice: "시험 알림을 보냈습니다. 푸시 서비스의 답을 기다리는 중입니다…" });
      void this.followTest(id, before, here, epoch);
    });
  }

  private async followTest(id: string, before: PushDevice | undefined, here: boolean, epoch: number) {
    const sleep = this.options.sleep ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)));
    for (const wait of this.options.testFollowUps ?? TEST_FOLLOW_UPS) {
      await sleep(wait);
      if (epoch !== this.epoch) return;
      await this.load();
      // Something else was done meanwhile, or the list could not be read: that says more.
      if (epoch !== this.epoch || this.snapshot.loadError) return;
      const outcome = testOutcome(before, this.snapshot.devices.find((d) => d.id === id), here);
      if (outcome) {
        this.set(outcome);
        return;
      }
    }
    this.set({ notice: "시험 알림의 결과가 아직 없습니다. 잠시 뒤 기기 목록에서 마지막 성공과 실패를 확인하세요." });
  }

  /** Removes a device from the Daemon; for this browser's own device that is turning push off. */
  remove(id: string): Promise<boolean> {
    if (id && id === this.snapshot.current) return this.disable();
    return this.action("remove", id, async () => {
      await deleteDevice(id).catch(unlessGone);
      this.set({
        devices: this.snapshot.devices.filter((d) => d.id !== id),
        notice: "기기를 목록에서 지웠습니다. 그 기기로는 더 이상 알림을 보내지 않습니다.",
      });
    });
  }

  /** The VAPID contact; "" removes it. */
  saveContact(contact: string): Promise<boolean> {
    return this.action("contact", "", async () => {
      const saved = await putContact(contact.trim());
      this.set({ contact: saved, notice: saved ? "연락처를 저장했습니다." : "연락처를 지웠습니다." });
    });
  }
}

/** The settings' controller for this browser. */
export const pushController = new PushController(browserPush);
