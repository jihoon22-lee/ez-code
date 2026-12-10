// Client for the Daemon's Web Push (`push-v1`) and the browser-side helpers:
// the device ID the Daemon gives a subscription, base64url, whether push can
// work in this browser, and the name a new device gets.
//
// The Daemon holds the VAPID key and one row per subscribed browser, and sends
// the notifications. A browser subscribes with the Daemon's public key and
// hands the subscription over; the rows never carry the endpoint or the keys
// back. Nothing here subscribes or registers a service worker: that happens in
// lib/push-controller.ts, only when the user turns push on.
import { api } from "./api";

export type PushEventKind = "attention" | "completed" | "failed" | "provider";

/** What a device can be notified of, in the order the settings show them. */
export const PUSH_EVENTS: readonly { kind: PushEventKind; label: string }[] = [
  { kind: "attention", label: "응답 필요" },
  { kind: "completed", label: "작업 완료" },
  { kind: "failed", label: "작업 실패" },
  { kind: "provider", label: "Provider 중단" },
];

export const ALL_PUSH_EVENTS: readonly PushEventKind[] = PUSH_EVENTS.map((e) => e.kind);

/** A subscribed browser as GET /api/push lists it: never its endpoint path or keys. */
export interface PushDevice {
  /** base64url(SHA-256(endpoint)[:16]); see deviceId. */
  id: string;
  label: string;
  events: PushEventKind[];
  /** The push service's origin (`https://fcm.googleapis.com`). */
  origin: string;
  created: number;
  /** When a push last reached the push service (0: never). */
  lastSuccess: number;
  /** When a push last failed for good (0: never). */
  lastFailure: number;
  /** The push service's HTTP status for that failure (0: no answer). */
  failureStatus: number;
  /** Why it failed, in ez-code's words. */
  failure: string;
}

export interface PushSettings {
  /** The VAPID public key (base64url, 65 bytes); "" until push is first turned on. */
  publicKey: string;
  /** The VAPID contact (`mailto:` or `https:`); "" by default. */
  contact: string;
  devices: PushDevice[];
}

/** The body of PUT /api/push/devices. */
export interface PushDeviceRegistration {
  endpoint: string;
  keys: { p256dh: string; auth: string };
  label: string;
  events: PushEventKind[];
}

/** The body of PATCH /api/push/devices/{id}: what changes. */
export interface PushDevicePatch {
  label?: string;
  events?: PushEventKind[];
}

/** Longest label the Daemon keeps (runes). */
export const MAX_DEVICE_LABEL = 60;

type Fields = Record<string, unknown>;

const isFields = (v: unknown): v is Fields => !!v && typeof v === "object" && !Array.isArray(v);
const text = (v: unknown) => (typeof v === "string" ? v : "");
const count = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? v : 0);

function events(v: unknown): PushEventKind[] {
  const listed = new Set(Array.isArray(v) ? v : []);
  return ALL_PUSH_EVENTS.filter((kind) => listed.has(kind));
}

function device(v: unknown): PushDevice {
  if (!isFields(v) || !text(v.id)) throw new Error("기기 정보를 읽지 못했습니다.");
  return {
    id: text(v.id),
    label: text(v.label),
    events: events(v.events),
    origin: text(v.origin),
    created: count(v.created),
    lastSuccess: count(v.lastSuccess),
    lastFailure: count(v.lastFailure),
    failureStatus: count(v.failureStatus),
    failure: text(v.failure),
  };
}

const devicePath = (id: string) => `/api/push/devices/${encodeURIComponent(id)}`;

/** GET /api/push: the key, the contact and every subscribed device. */
export async function getPush(signal?: AbortSignal): Promise<PushSettings> {
  const data = await api<unknown>("/api/push", { signal });
  if (!isFields(data)) throw new Error("푸시 알림 설정을 읽지 못했습니다.");
  return {
    publicKey: text(data.publicKey),
    contact: text(data.contact),
    devices: Array.isArray(data.devices) ? data.devices.filter((d) => isFields(d) && text(d.id)).map(device) : [],
  };
}

/** POST /api/push/key: the VAPID public key, created on the Daemon when there is none yet. */
export async function createKey(): Promise<string> {
  const data = await api<unknown>("/api/push/key", { method: "POST" });
  const key = isFields(data) ? text(data.publicKey) : "";
  if (!key) throw new Error("푸시 알림 키를 받지 못했습니다.");
  return key;
}

/** PUT /api/push/devices: registers a subscription (or updates the one with this endpoint). */
export async function putDevice(registration: PushDeviceRegistration): Promise<PushDevice> {
  return device(await api<unknown>("/api/push/devices", { method: "PUT", body: registration }));
}

export async function patchDevice(id: string, patch: PushDevicePatch): Promise<PushDevice> {
  return device(await api<unknown>(devicePath(id), { method: "PATCH", body: patch }));
}

export async function deleteDevice(id: string): Promise<void> {
  await api(devicePath(id), { method: "DELETE" });
}

/** POST /api/push/devices/{id}/test: the Daemon queues a test push (202); the row shows how it went. */
export async function testDevice(id: string): Promise<void> {
  await api(`${devicePath(id)}/test`, { method: "POST" });
}

/** PUT /api/push/settings: the VAPID contact ("" for none); the answer is the stored one. */
export async function putContact(contact: string): Promise<string> {
  const data = await api<unknown>("/api/push/settings", { method: "PUT", body: { contact } });
  return isFields(data) ? text(data.contact) : contact;
}

// ---------------------------------------------------------------------------
// Bytes

/** base64url without padding (RFC 4648 §5), as the Daemon writes keys and IDs. */
export function base64urlEncode(bytes: ArrayBuffer | ArrayBufferView): string {
  const view = ArrayBuffer.isView(bytes) ? new Uint8Array(bytes.buffer, bytes.byteOffset, bytes.byteLength) : new Uint8Array(bytes);
  let binary = "";
  for (const b of view) binary += String.fromCharCode(b);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

/** Reads base64url, with or without padding. Throws on anything else. */
export function base64urlDecode(value: string): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]*={0,2}$/.test(value)) throw new Error("base64url 값이 아닙니다.");
  const b64 = value.replace(/=+$/, "").replace(/-/g, "+").replace(/_/g, "/");
  const binary = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
  return out;
}

/**
 * The Daemon's ID of the device subscribed at `endpoint`: base64url of the
 * first 16 bytes of SHA-256(endpoint), 22 characters. The browser works it
 * out itself, so it can tell its own row in the list without the endpoint
 * ever coming back.
 */
export async function deviceId(endpoint: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(endpoint));
  return base64urlEncode(new Uint8Array(digest, 0, 16));
}

// ---------------------------------------------------------------------------
// This browser

export type PushUnavailableReason = "insecure" | "ios-home-screen" | "unsupported" | "denied";

export interface PushUnavailable {
  reason: PushUnavailableReason;
  /** What it means for the user, and what to do when something can be done. */
  message: string;
}

const UNAVAILABLE: Record<PushUnavailableReason, string> = {
  insecure: "푸시 알림은 보안 연결(HTTPS 또는 이 컴퓨터의 localhost)로 연 화면에서만 켤 수 있습니다.",
  "ios-home-screen":
    "iPhone·iPad에서는 홈 화면에 추가한 ez-code에서만 푸시 알림을 받을 수 있습니다. Safari의 공유 메뉴에서 '홈 화면에 추가'를 누른 뒤, 홈 화면의 ez-code를 열어 켜세요.",
  unsupported: "이 브라우저는 웹 푸시 알림을 지원하지 않습니다.",
  denied: "이 사이트의 알림이 브라우저에서 차단되어 있습니다. 사이트 설정에서 알림을 허용한 뒤 설정을 다시 여세요.",
};

/** What availability() looks at; pushEnv() reads it from the browser. */
export interface PushEnv {
  /** window.isSecureContext: HTTPS, or http://localhost. */
  secure: boolean;
  serviceWorker: boolean;
  pushManager: boolean;
  notification: boolean;
  /** Notification.permission ("" without the Notification API). */
  permission: NotificationPermission | "";
  userAgent: string;
  maxTouchPoints: number;
  /** Runs as an installed app (a Home Screen web app, display-mode standalone). */
  standalone: boolean;
}

/** The parts of `window` pushEnv() reads. */
export interface PushEnvSource {
  isSecureContext?: boolean;
  navigator?: { userAgent?: string; maxTouchPoints?: number; serviceWorker?: unknown; standalone?: boolean };
  Notification?: { permission?: NotificationPermission };
  PushManager?: unknown;
  matchMedia?: (query: string) => { matches: boolean };
}

export function pushEnv(source: PushEnvSource | undefined = typeof window === "undefined" ? undefined : window): PushEnv {
  const nav = source?.navigator;
  let standalone = nav?.standalone === true;
  try {
    standalone ||= source?.matchMedia?.("(display-mode: standalone)").matches === true;
  } catch {
    // No media queries: only navigator.standalone says so.
  }
  return {
    secure: source?.isSecureContext === true,
    serviceWorker: !!nav?.serviceWorker,
    pushManager: !!source?.PushManager,
    notification: !!source?.Notification,
    permission: source?.Notification?.permission ?? "",
    userAgent: nav?.userAgent ?? "",
    maxTouchPoints: nav?.maxTouchPoints ?? 0,
    standalone,
  };
}

/** iPhone, iPod or iPad; iPadOS asks for the desktop site as a Mac with a touch screen. */
function isAppleMobile(env: Pick<PushEnv, "userAgent" | "maxTouchPoints">): boolean {
  return /\b(iPhone|iPad|iPod)\b/.test(env.userAgent) || (/\bMacintosh\b/.test(env.userAgent) && env.maxTouchPoints > 1);
}

/**
 * Why push cannot work in this browser, or null when it can. Checked in this
 * order so the reason shown is the one the user can act on: an iPhone tab
 * lacks the push API because it is not the Home Screen app, so that comes
 * before "unsupported".
 */
export function availability(env: PushEnv = pushEnv()): PushUnavailable | null {
  const unavailable = (reason: PushUnavailableReason) => ({ reason, message: UNAVAILABLE[reason] });
  if (!env.secure) return unavailable("insecure");
  if (isAppleMobile(env) && !env.standalone) return unavailable("ios-home-screen");
  if (!env.serviceWorker || !env.pushManager || !env.notification) return unavailable("unsupported");
  if (env.permission === "denied") return unavailable("denied");
  return null;
}

function browserName(ua: string): string {
  if (/\bEdg(?:e|A|iOS)?\//.test(ua)) return "Edge";
  if (/\bOPR\/|\bOpera\b/.test(ua)) return "Opera";
  if (/\bSamsungBrowser\//.test(ua)) return "Samsung Internet";
  if (/\bWhale\//.test(ua)) return "Whale";
  if (/(?:Firefox|FxiOS)\//.test(ua)) return "Firefox";
  if (/(?:Chrome|CriOS|Chromium)\//.test(ua)) return "Chrome";
  if (/\bSafari\//.test(ua)) return "Safari";
  return "브라우저";
}

function systemName(ua: string, maxTouchPoints: number): string {
  const ios = /\b(iPhone|iPad|iPod)\b/.exec(ua);
  if (ios) return ios[1];
  if (/\bAndroid\b/.test(ua)) return "Android";
  if (/\bCrOS\b/.test(ua)) return "ChromeOS";
  if (/\bWindows\b/.test(ua)) return "Windows";
  if (/\bMacintosh\b|\bMac OS X\b/.test(ua)) return maxTouchPoints > 1 ? "iPad" : "macOS";
  if (/\bLinux\b/.test(ua)) return "Linux";
  return "";
}

/** The name a new device gets ("Chrome · Windows", "Safari · iPhone"); the user can rename it. */
export function defaultDeviceLabel(userAgent: string, maxTouchPoints = 0): string {
  const browser = browserName(userAgent);
  const system = systemName(userAgent, maxTouchPoints);
  return clipLabel(system ? `${browser} · ${system}` : browser);
}

/** A label as the Daemon keeps it: trimmed, at most 60 characters (whole code points). */
export function clipLabel(label: string): string {
  return Array.from(label.trim()).slice(0, MAX_DEVICE_LABEL).join("").trim();
}

/** The host of a push service origin, for the device list ("fcm.googleapis.com"). */
export function pushServiceHost(origin: string): string {
  try {
    return new URL(origin).host || origin;
  } catch {
    return origin;
  }
}
