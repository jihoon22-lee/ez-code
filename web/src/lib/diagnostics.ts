// Client for the Daemon's diagnostics (`diagnostics-v1`) and the experimental
// usage export (`telemetry-otlp-v1`), and the pure helpers of their screen.
//
// The screen shows only what GET /api/diagnostics returns. The Daemon keeps
// text from outside ez-code (Native error bodies, Provider output, session
// titles, paths) out of that answer, so the screen names a session or a
// Provider by its ID alone, also where that leads to it.
import { api, ApiError } from "./api";
import type { ProviderCompatibility, ProviderDistribution } from "./types";

export interface DiagnosticsDaemon {
  version?: string;
  pid?: number;
  startedAt?: number;
  goVersion?: string;
  /** Runs on a dedicated instance root, not the default operating one. */
  isolated?: boolean;
}

export interface DiagnosticsHealth {
  process?: boolean;
  api?: boolean;
  stream?: boolean;
}

export interface DiagnosticsProvider {
  id: string;
  protocol?: string;
  version?: string;
  lifecycle?: string;
  health?: DiagnosticsHealth;
  /** Automatic restarts in the last 10 minutes. */
  restarts?: number;
  /** When the next automatic restart starts, while one is planned. */
  nextRestartAt?: number;
  lastSeen?: number;
  catalogState?: string;
  /** Whether the executable is a pinned official file (v0.9.0 Daemons and later). */
  distribution?: ProviderDistribution;
  /** Continuous version support tier and per-feature compatibility (v0.13.0 Daemons and later). */
  compatibility?: ProviderCompatibility;
}

export interface DiagnosticsActivity {
  sessions?: Record<string, number>;
  attention?: { permissions?: number; questions?: number };
  jobs?: number;
  /** Queued prompts by state; `unreadable: true` when the queue could not be read. */
  queue?: Record<string, number | boolean>;
  terminals?: number;
  surfaceInput?: boolean;
}

/** `GET`/`PUT /api/telemetry`: the only place the address and the header names are returned. */
export interface TelemetrySettings {
  enabled: boolean;
  endpoint: string;
  /** Names only: the Daemon never returns a header's value. */
  headers: string[];
  /** When the export was last turned on; usage completed before it is not sent. */
  since: number;
  experimental?: boolean;
}

/**
 * The `telemetry` part of GET /api/diagnostics. It never carries the
 * collector's address or the header names (they often name a tenant or an
 * account, and the diagnostics are meant to be shared); `configured` and
 * `headerCount` only say that they are set.
 */
export interface TelemetryStatus {
  enabled: boolean;
  /** An address is set. */
  configured?: boolean;
  /** How many headers are stored. */
  headerCount?: number;
  /** When the export was last turned on; usage completed before it is not sent. */
  since?: number;
  experimental?: boolean;
  /** Spans the receiver took since this Daemon started. */
  exported?: number;
  /** Spans it refused or that were dropped, since this Daemon started. */
  rejected?: number;
  pending?: number;
  lastExportAt?: number;
  lastError?: string;
  lastErrorAt?: number;
  retryAt?: number;
}

export interface CrashRecord {
  role: string;
  at: number;
  /** handler-panic, lock-stall or runtime */
  kind: string;
}

export interface SupervisorReport {
  updated?: number;
  /** The supervisor's own note per role, as it wrote it. */
  roles?: { daemon?: string; gateway?: string };
  /** The stable code of each role's note; a supervisor from before the codes writes none. */
  roleCodes?: { daemon?: string; gateway?: string };
  /** Why the supervisor did nothing in its last round. */
  standingBy?: string;
  standingByCode?: string;
  daemonAnswers?: boolean;
}

export interface DiagnosticsEvent {
  at: number;
  /** info, warn or error */
  level: string;
  code: string;
  provider?: string;
  session?: string;
  status?: number;
  /** A Korean sentence written by ez-code. */
  message: string;
}

export type StoreIntegrityState = "" | "checking" | "ok" | "damaged" | "unreadable";

/** One copy of the registry under `<인스턴스 루트>/store-backups`. */
export interface StoreBackup {
  name: string;
  at: number;
  size: number;
}

/**
 * The `store` part of GET /api/diagnostics (`store-status-v1`): sizes,
 * times, counts and fixed words about projects.sqlite, never a path.
 */
export interface StoreStatus {
  /** Bytes of projects.sqlite. */
  size?: number;
  /** Bytes of its -wal file. */
  walSize?: number;
  /** Free bytes on the disk that holds it. */
  free?: number;
  integrity?: { state?: StoreIntegrityState; checkedAt?: number; findings?: number };
  /** The last write the store refused since this Daemon started. */
  writeRefused?: { at: number; kind: string };
  /** Newest first. */
  backups?: StoreBackup[];
  /** How many backups are kept. */
  backupKeep?: number;
  /** Automatic verified backup cadence in hours (0 = disabled). */
  autoBackupHours?: number;
  /** Timestamp (ms) of the last automatic backup taken by this Daemon. */
  lastAutoBackupAt?: number;
}

export interface ResourceLimiterStatus {
  mode: "cgroup-v2" | "rlimit-fallback" | string;
  cgroupV2: boolean;
  systemdUser: boolean;
  memoryMaxMb: number;
  cpuQuotaPct: number;
  tasksMax: number;
  workerIdleSec: number;
}

/** What the Daemon does with a type of Native event. */
export type NativeEventHandling = "handled" | "declared" | "unknown";

/** One type of Native event a Provider sent: its name and numbers, never what an event carried. */
export interface NativeEventTypeCount {
  type: string;
  /** handled: the Daemon acts on it; declared: a pinned version declares or sends it, the Daemon lets it pass; unknown: no pinned version does. */
  handling: NativeEventHandling | string;
  count: number;
  /** When the first and the last event of the type came. */
  first: number;
  last: number;
}

export interface NativeEventProviderCounts {
  provider: string;
  total: number;
  types: NativeEventTypeCount[];
  /** Events without a type shaped like one: counted, their type not kept. */
  untyped: number;
  /** Events of new types once the Daemon keeps no more names for the Provider. */
  overflow: number;
  /** Frames of the stream whose data is no JSON object: counted, nothing of them kept. */
  unparsable?: number;
}

/** The `nativeEvents` part of GET /api/diagnostics (`native-event-counts-v1`): since the Daemon started, in its memory. */
export interface NativeEventCounts {
  /** When the counting began: the Daemon's start. */
  since?: number;
  /** Every registered Provider, by ID. */
  providers?: NativeEventProviderCounts[];
}

export interface Diagnostics {
  generatedAt?: number;
  daemon?: DiagnosticsDaemon;
  providers?: DiagnosticsProvider[];
  /** Absent from Daemons without `native-event-counts-v1`. */
  nativeEvents?: NativeEventCounts;
  resources?: ResourceLimiterStatus;
  activity?: DiagnosticsActivity;
  usage?: { unreadableSessions?: number };
  telemetry?: TelemetryStatus;
  /** Newest first. */
  crashes?: CrashRecord[];
  supervisor?: SupervisorReport;
  /** Newest first, at most 100. */
  events?: DiagnosticsEvent[];
  /** Absent from Daemons without `store-status-v1`. */
  store?: StoreStatus;
}

export const DIAGNOSTICS_REFRESH_MS = 5000;
/** A Daemon whose state is locked does not answer; say so well before the 60 s default. */
const DIAGNOSTICS_TIMEOUT_MS = 15_000;
export const MAX_TELEMETRY_HEADERS = 8;

export async function fetchDiagnostics(signal?: AbortSignal): Promise<Diagnostics> {
  const data = await api<unknown>("/api/diagnostics", { signal, timeoutMs: DIAGNOSTICS_TIMEOUT_MS });
  if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("진단 정보를 읽지 못했습니다.");
  return data as Diagnostics;
}

/** Where a backup is downloaded from; the browser sends the session cookie with a plain link. */
export function storeBackupURL(name: string): string {
  return `/api/diagnostics/store/backups/${encodeURIComponent(name)}`;
}

export type StoreBackupResult = { ok: true; backup: StoreBackup } | { ok: false; error: string };

/**
 * Asks the Daemon for a new copy of the registry. A refusal (another copy
 * under way, a damaged registry, an update holding the Daemon) comes back
 * as the Daemon's own sentence.
 */
export async function makeStoreBackup(): Promise<StoreBackupResult> {
  try {
    const backup = await api<StoreBackup>("/api/diagnostics/store/backups", { method: "POST" });
    return { ok: true, backup };
  } catch (err) {
    return { ok: false, error: err instanceof ApiError ? err.message : "백업을 만들지 못했습니다." };
  }
}

export interface TelemetryHeaderInput {
  name: string;
  /** Absent: keep the value the Daemon holds for this name. */
  value?: string;
}

/** The body of PUT /api/telemetry. The Daemon refuses any other field. */
export interface TelemetryUpdate {
  enabled: boolean;
  endpoint: string;
  headers: TelemetryHeaderInput[];
}

/** Reads the stored export settings (address and header names; never a header value). */
export async function fetchTelemetrySettings(signal?: AbortSignal): Promise<TelemetrySettings> {
  const data = await api<unknown>("/api/telemetry", { signal });
  if (!data || typeof data !== "object" || Array.isArray(data)) throw new Error("내보내기 설정을 읽지 못했습니다.");
  const d = data as Partial<TelemetrySettings>;
  return {
    enabled: d.enabled === true,
    endpoint: typeof d.endpoint === "string" ? d.endpoint : "",
    headers: Array.isArray(d.headers) ? d.headers.filter((h): h is string => typeof h === "string") : [],
    since: typeof d.since === "number" ? d.since : 0,
    experimental: d.experimental,
  };
}

/** Saves the export settings; the answer is the stored settings (header names only). */
export function saveTelemetry(update: TelemetryUpdate): Promise<TelemetrySettings> {
  return api<TelemetrySettings>("/api/telemetry", { method: "PUT", body: update });
}

// ---------------------------------------------------------------------------
// Export settings form

/**
 * Lower-case `scheme://host[:port]` of an http(s) address, as the Daemon
 * compares collectors: the host as written, port included, so
 * `http://h` and `http://h:80` are two collectors. Null when `endpoint` is
 * not an http(s) address.
 */
export function endpointOrigin(endpoint: string): string | null {
  const match = /^([a-z][a-z0-9+.-]*):\/\/([^/?#]*)/i.exec(endpoint.trim());
  if (!match) return null;
  const scheme = match[1].toLowerCase();
  if (scheme !== "http" && scheme !== "https") return null;
  const host = match[2].slice(match[2].lastIndexOf("@") + 1);
  return host ? `${scheme}://${host}`.toLowerCase() : null;
}

/** Whether stored header values may stay: the address goes to the same collector. */
export function sameCollector(stored: string, next: string): boolean {
  const origin = endpointOrigin(stored);
  return origin !== null && origin === endpointOrigin(next);
}

const HEADER_TOKEN = /^[A-Za-z0-9!#$%&'*+.^_`|~-]+$/;

/** Go's http.CanonicalHeaderKey: the Daemon stores and compares names this way. */
export function canonicalHeaderKey(name: string): string {
  if (!HEADER_TOKEN.test(name)) return name;
  let upper = true;
  let out = "";
  for (const c of name) {
    out += upper ? c.toUpperCase() : c.toLowerCase();
    upper = c === "-";
  }
  return out;
}

export interface HeaderRow {
  /** React key; stable for a row's life. */
  id: string;
  name: string;
  /** What the user typed. It lives in this row only, never in a store. */
  value: string;
  /** The Daemon holds a value for this name; the name is shown, not edited. */
  stored: boolean;
}

export interface TelemetryForm {
  enabled: boolean;
  endpoint: string;
  headers: HeaderRow[];
}

/** The form as the stored settings are: every stored header with an empty value. */
export function telemetryForm(settings: TelemetrySettings | undefined): TelemetryForm {
  return {
    enabled: settings?.enabled ?? false,
    endpoint: settings?.endpoint ?? "",
    headers: (settings?.headers ?? []).map((name) => ({ id: `stored:${name}`, name, value: "", stored: true })),
  };
}

/**
 * The PUT body. A header without a typed value is sent by name only, which
 * keeps its stored value; a row the user removed is left out, which deletes
 * it; a row added and left empty is not sent.
 */
export function telemetryUpdate(form: TelemetryForm): TelemetryUpdate {
  const headers: TelemetryHeaderInput[] = [];
  for (const row of form.headers) {
    const name = row.name.trim();
    const typed = row.value.trim() !== "";
    if (!name && !typed) continue;
    headers.push(typed ? { name, value: row.value } : { name });
  }
  return { enabled: form.enabled, endpoint: form.endpoint.trim(), headers };
}

/** Whether saving the form would change anything. */
export function telemetryChanged(form: TelemetryForm, stored: TelemetryForm): boolean {
  return JSON.stringify(telemetryUpdate(form)) !== JSON.stringify(telemetryUpdate(stored));
}

/**
 * Stored headers the form keeps without a value while the address now goes
 * to another collector (or to none): the Daemon refuses to send a stored
 * value anywhere but where it was entered for, so each must be typed again.
 * Empty while the address is not one yet (or is missing with the export on):
 * the Daemon then refuses the address itself, and says why.
 */
export function headersToReenter(form: TelemetryForm, stored: TelemetrySettings | undefined): string[] {
  const names = new Set((stored?.headers ?? []).map(canonicalHeaderKey));
  if (names.size === 0) return [];
  const next = form.endpoint.trim();
  if (next === "" ? form.enabled : endpointOrigin(next) === null) return [];
  if (sameCollector(stored?.endpoint ?? "", next)) return [];
  const out: string[] = [];
  for (const row of form.headers) {
    const name = canonicalHeaderKey(row.name.trim());
    if (row.value.trim() === "" && names.has(name) && !out.includes(name)) out.push(name);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Time

function duration(ms: number): string {
  const sec = Math.floor(ms / 1000);
  if (sec < 60) return `${sec}초`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}분`;
  const hours = Math.floor(min / 60);
  if (hours < 24) return `${hours}시간`;
  return `${Math.floor(hours / 24)}일`;
}

/** How long ago `at` was. A time ahead of `now` (clocks apart) reads as 방금. */
export function timeAgo(at: number, now: number): string {
  const ago = now - at;
  return ago < 5000 ? "방금" : `${duration(ago)} 전`;
}

/** How long until `at`, rounded up; a time already reached reads as 곧. */
export function timeUntil(at: number, now: number): string {
  const left = at - now;
  if (left <= 0) return "곧";
  const sec = Math.ceil(left / 1000);
  if (sec < 120) return `${sec}초 후`;
  const min = Math.ceil(sec / 60);
  return min < 120 ? `${min}분 후` : `${Math.ceil(min / 60)}시간 후`;
}

export function absoluteTime(ms: number): string {
  return new Date(ms).toLocaleString("ko-KR", {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

/**
 * The Daemon's clock now, as far as this browser can tell: the answer was
 * generated at `generatedAt` by the Daemon's clock and received at
 * `receivedAt` by this one. Through Tailscale the two machines' clocks can
 * be apart; the times in the answer are all the Daemon's.
 */
export function daemonNow(now: number, generatedAt: number | undefined, receivedAt: number): number {
  if (!generatedAt || !receivedAt) return now;
  return now - (receivedAt - generatedAt);
}

// ---------------------------------------------------------------------------
// Labels

function label(table: Record<string, string>, value: string | undefined, missing = "알 수 없음"): string {
  if (!value) return missing;
  return Object.hasOwn(table, value) ? table[value] : value;
}

const LIFECYCLE: Record<string, string> = {
  running: "실행 중",
  starting: "시작 중",
  restarting: "다시 시작 중",
  stopping: "정지 중",
  stopped: "정지됨",
  failed: "실패",
};
export const lifecycleLabel = (lifecycle?: string) => label(LIFECYCLE, lifecycle);

const CATALOG: Record<string, string> = {
  ready: "준비됨",
  empty: "비어 있음",
  initializing: "불러오는 중",
  unavailable: "사용할 수 없음",
  error: "오류",
};
export const catalogLabel = (state?: string) => label(CATALOG, state);

const LEVEL: Record<string, string> = { info: "정보", warn: "경고", error: "오류" };
export const levelLabel = (level?: string) => label(LEVEL, level);
export const levelTone = (level: string) => (level === "error" ? "danger" : level === "warn" ? "warn" : "neutral");

const CRASH_KIND: Record<string, string> = {
  "handler-panic": "요청 처리 중 오류",
  "lock-stall": "상태 잠금 지연",
  runtime: "런타임 오류",
};
export const crashKindLabel = (kind?: string) => label(CRASH_KIND, kind);

const WRITE_REFUSED: Record<string, string> = {
  full: "디스크 공간 부족",
  readonly: "읽기 전용",
  busy: "잠김",
  io: "입출력 오류",
  corrupt: "손상",
  timeout: "시간 초과",
  other: "기타",
};
/** Why the store refused a write, in a word. */
export const writeRefusedLabel = (kind?: string) => label(WRITE_REFUSED, kind);

const ROLE: Record<string, string> = { daemon: "Daemon", gateway: "Gateway" };
export const roleLabel = (role?: string) => label(ROLE, role);

const SESSION_STATUS: Record<string, string> = {
  idle: "대기",
  running: "실행 중",
  busy: "실행 중",
  retry: "재시도",
  succeeded: "완료",
  failed: "오류",
  error: "오류",
  interrupted: "중단됨",
};

const QUEUE_STATE: Record<string, string> = {
  waiting: "대기 중",
  sending: "보내는 중",
  checking: "전달 확인 중",
  blocked: "중단됨",
};

// The supervisor (scripts/dev supervise) writes its notes in English. The
// usual ones read in Korean here; anything else is shown as it was written.
const SUPERVISOR_NOTE: Record<string, string> = {
  running: "실행 중",
  restarted: "다시 시작함",
  "waiting for the Daemon": "Daemon을 기다리는 중",
  "stopped by the operator": "운영자가 정지함",
  "not started by the operator": "시작 기록 없음",
  "ended; waiting before the next start": "종료됨 · 다시 시작을 기다리는 중",
};

// What the supervisor's reason codes say. A code that carries a detail the
// supervisor only knows in English (an error, a count, the work that stopped)
// is followed by that sentence as written.
const SUPERVISOR_CODE: Record<string, string> = {
  running: "실행 중",
  restarted: "다시 시작함",
  "waiting-for-daemon": "Daemon을 기다리는 중",
  "stopped-by-operator": "운영자가 정지함",
  "not-started-by-operator": "시작 기록 없음",
  "ended-on-request": "요청으로 끝나 정지 상태로 둠 (scripts/dev start로 다시 시작)",
  "retry-wait": "종료됨 · 다시 시작을 기다리는 중",
  "not-supervised": "선택된 릴리스가 실행 의도를 기록하지 않아 감독하지 않음",
  "another-command": "다른 명령이 실행 중이라 기다림",
  "release-switch-pending": "릴리스 전환이 끝나지 않아 scripts/dev release recover를 기다림",
  "installation-pending": "설치가 끝나지 않아 완료를 기다림",
  "no-intent": "아직 시작·정지 기록이 없음",
  "restart-limit": "짧은 시간에 여러 번 끝나 정지 상태로 둠 (로그를 확인한 뒤 scripts/dev start)",
  "release-unreadable": "선택된 릴리스를 읽지 못함",
  "start-failed": "시작하지 못함",
  "work-stopped": "실행 중이지만 작업이 멈춤",
  "work-stopped-held": "작업이 멈췄지만 그대로 실행 중",
  "restarted-work-stopped": "작업이 멈춰 다시 시작함",
  "could-not-look": "상태를 확인하지 못함",
};
const SUPERVISOR_DETAILED = new Set([
  "restart-limit",
  "release-unreadable",
  "start-failed",
  "work-stopped",
  "work-stopped-held",
  "restarted-work-stopped",
  "could-not-look",
]);

/**
 * A supervisor reason in Korean. The code the supervisor wrote is read when it
 * is one this screen knows; a record from before the codes, or a code from a
 * newer supervisor, shows the English sentence as it was written.
 */
export function supervisorReason(note?: string, code?: string): string {
  if (code && Object.hasOwn(SUPERVISOR_CODE, code)) {
    const text = SUPERVISOR_CODE[code];
    return note && SUPERVISOR_DETAILED.has(code) ? `${text} (${note})` : text;
  }
  return label(SUPERVISOR_NOTE, note, "기록 없음");
}
export const supervisorNote = supervisorReason;

export interface CountPart {
  label: string;
  count: number;
}

function parts(counts: Iterable<[string, number]>, table: Record<string, string>): CountPart[] {
  const merged = new Map<string, number>();
  for (const [key, count] of counts) {
    if (!(count > 0)) continue;
    const name = label(table, key);
    merged.set(name, (merged.get(name) ?? 0) + count);
  }
  return [...merged].map(([name, count]) => ({ label: name, count })).sort((a, b) => b.count - a.count);
}

/** Sessions by status, statuses that read the same counted together. */
export function sessionCounts(byStatus: Record<string, number> | undefined): { total: number; parts: CountPart[] } {
  const list = parts(Object.entries(byStatus ?? {}), SESSION_STATUS);
  return { total: list.reduce((sum, p) => sum + p.count, 0), parts: list };
}

/** Queued prompts by state; `unreadable` when the Daemon could not read the queue. */
export function queueCounts(queue: Record<string, number | boolean> | undefined): { total: number; parts: CountPart[]; unreadable: boolean } {
  const entries: [string, number][] = [];
  for (const [state, count] of Object.entries(queue ?? {})) {
    if (typeof count === "number") entries.push([state, count]);
  }
  const list = parts(entries, QUEUE_STATE);
  return { total: list.reduce((sum, p) => sum + p.count, 0), parts: list, unreadable: queue?.unreadable === true };
}

const EVENT_HANDLING: Record<string, string> = { handled: "처리함", declared: "받기만 함", unknown: "모르는 종류" };
/** What the Daemon does with a type of Native event, in a word. */
export const eventHandlingLabel = (handling?: string) => label(EVENT_HANDLING, handling);

const EVENT_HANDLING_DETAIL: Record<string, string> = {
  handled: "Daemon이 이 종류의 이벤트로 세션과 Provider의 상태를 갱신합니다.",
  declared: "고정한 OpenCode 버전이 보낼 수 있는 종류입니다. Daemon은 받기만 하고 쓰지 않습니다.",
  unknown: "고정한 OpenCode 버전 어디에도 없는 종류입니다. 고정하지 않은 OpenCode이거나 이전 버전의 이름일 수 있습니다.",
};
/** Why a handling reads as it does; nothing for one this screen does not name. */
export const eventHandlingDetail = (handling?: string) => (handling && Object.hasOwn(EVENT_HANDLING_DETAIL, handling) ? EVENT_HANDLING_DETAIL[handling] : "");

export type EventTypeFilter = "all" | "unknown";

/** A Provider's event types, the most frequent first (by name among equals); with "unknown", only those the Daemon does not know. */
export function eventTypes(counts: NativeEventProviderCounts, filter: EventTypeFilter): NativeEventTypeCount[] {
  return (counts.types ?? [])
    .filter((t) => filter === "all" || t.handling === "unknown")
    .sort((a, b) => b.count - a.count || (a.type < b.type ? -1 : a.type > b.type ? 1 : 0));
}

/** How many of a Provider's event types the Daemon does not know. */
export function unknownEventTypes(counts: NativeEventProviderCounts): number {
  return (counts.types ?? []).filter((t) => t.handling === "unknown").length;
}

export type LevelFilter = "all" | "warn" | "error";

const LEVEL_RANK: Record<string, number> = { info: 0, warn: 1, error: 2 };

export function filterEvents(events: readonly DiagnosticsEvent[], filter: LevelFilter): DiagnosticsEvent[] {
  if (filter === "all") return [...events];
  const least = filter === "error" ? 2 : 1;
  return events.filter((e) => (LEVEL_RANK[e.level] ?? 0) >= least);
}
