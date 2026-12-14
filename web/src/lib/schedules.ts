// Client and helpers for the Daemon's scheduled prompts (`schedule-v1`).
//
// A schedule's time of day is the Daemon's: "매일 09:00" is 09:00 where the
// Daemon runs. Due times are instants (unix ms). The Daemon names its zone
// (an IANA name, or "" when its host does not say) and its current offset;
// everything here takes the zone as an argument so the tests do not depend
// on the zone of the machine running them.
import { api } from "./api";

export type ScheduleRepeat = "once" | "daily" | "weekdays" | "weekly";
export type ScheduleStatus = "" | "queued" | "deferred" | "missed" | "failed";

export interface Schedule {
  id: string;
  project: string;
  workspace: string;
  /** Session key of an existing session; "" opens a new session on each run. */
  session: string;
  provider: string;
  agent: string;
  model: string;
  title: string;
  text: string;
  repeat: ScheduleRepeat;
  /** Weekly: Sunday 1<<0 … Saturday 1<<6. */
  days: number;
  /** Minutes after midnight in the Daemon's zone. */
  minute: number;
  /** Once: the moment, unix ms. */
  at: number;
  enabled: boolean;
  /** The coming due time, 0 while off. */
  next: number;
  created: number;
  updated: number;
  lastAt: number;
  lastStatus: ScheduleStatus | string;
  lastDetail: string;
  lastSession: string;
}

export interface ScheduleList {
  /** IANA name of the Daemon's zone, "" when unknown. */
  timezone: string;
  /** The Daemon's UTC offset now, in minutes east. */
  offset: number;
  now: number;
  schedules: Schedule[];
}

export const SCHEDULE_LIMIT = 64;
export const SCHEDULE_TEXT_BYTES = 48000;
/** A schedule's name is each new session's name, which the Daemon holds to 240 bytes. */
export const SCHEDULE_TITLE_BYTES = 240;

// ---- API ----

export function fetchSchedules(signal?: AbortSignal): Promise<ScheduleList> {
  return api<ScheduleList>("/api/schedules", { signal });
}

export function createSchedule(body: ScheduleBody): Promise<Schedule> {
  return api<Schedule>("/api/schedules", { method: "POST", body });
}

export function updateSchedule(id: string, body: Partial<ScheduleBody>): Promise<Schedule> {
  return api<Schedule>(`/api/schedules/${encodeURIComponent(id)}`, { method: "PATCH", body });
}

export function deleteSchedule(id: string): Promise<void> {
  return api<void>(`/api/schedules/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function runSchedule(id: string): Promise<{ schedule: Schedule; session: string }> {
  return api(`/api/schedules/${encodeURIComponent(id)}/run`, { method: "POST", body: {} });
}

// ---- zones ----

/** A zone: an IANA name, or a fixed offset (minutes east) when there is none. */
export interface ZoneSpec {
  name: string;
  offset: number;
}

/** `name` when this browser knows the zone, otherwise "". */
export function knownZone(name: string): string {
  if (!name) return "";
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: name });
    return name;
  } catch {
    return "";
  }
}

export function browserZone(): ZoneSpec {
  let name = "";
  try {
    name = Intl.DateTimeFormat().resolvedOptions().timeZone ?? "";
  } catch {
    name = "";
  }
  return { name: knownZone(name), offset: -new Date().getTimezoneOffset() };
}

export function daemonZone(list: Pick<ScheduleList, "timezone" | "offset">): ZoneSpec {
  return { name: knownZone(list.timezone), offset: Number.isFinite(list.offset) ? list.offset : 0 };
}

export interface WallTime {
  year: number;
  month: number;
  day: number;
  hour: number;
  minute: number;
  /** 0 = Sunday. */
  weekday: number;
}

const WEEKDAY_INDEX: Record<string, number> = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 };

/** The wall clock of `zone` at `epoch`. */
export function wallTime(epoch: number, zone: ZoneSpec): WallTime {
  if (zone.name) {
    const parts = new Intl.DateTimeFormat("en-US", {
      timeZone: zone.name,
      hourCycle: "h23",
      year: "numeric",
      month: "numeric",
      day: "numeric",
      hour: "numeric",
      minute: "numeric",
      weekday: "short",
    }).formatToParts(new Date(epoch));
    const get = (type: string) => parts.find((p) => p.type === type)?.value ?? "";
    return {
      year: Number(get("year")),
      month: Number(get("month")),
      day: Number(get("day")),
      hour: Number(get("hour")) % 24,
      minute: Number(get("minute")),
      weekday: WEEKDAY_INDEX[get("weekday")] ?? 0,
    };
  }
  const d = new Date(epoch + zone.offset * 60_000);
  return { year: d.getUTCFullYear(), month: d.getUTCMonth() + 1, day: d.getUTCDate(), hour: d.getUTCHours(), minute: d.getUTCMinutes(), weekday: d.getUTCDay() };
}

/** The UTC offset of `zone` at `epoch`, in minutes east. */
export function offsetAt(epoch: number, zone: ZoneSpec): number {
  if (!zone.name) return zone.offset;
  const w = wallTime(epoch, zone);
  const asUTC = Date.UTC(w.year, w.month - 1, w.day, w.hour, w.minute);
  return Math.round((asUTC - Math.floor(epoch / 60_000) * 60_000) / 60_000);
}

/** The instant a wall clock time of `zone` names (the earlier one when a DST change repeats it). */
export function zonedEpoch(year: number, month: number, day: number, hour: number, minute: number, zone: ZoneSpec): number {
  const naive = Date.UTC(year, month - 1, day, hour, minute);
  let guess = naive - offsetAt(naive, zone) * 60_000;
  // Once more, for a guess on the other side of a DST change.
  guess = naive - offsetAt(guess, zone) * 60_000;
  const earlier = naive - offsetAt(guess - 3_600_000, zone) * 60_000;
  const same = (t: number) => {
    const w = wallTime(t, zone);
    return w.year === year && w.month === month && w.day === day && w.hour === hour && w.minute === minute;
  };
  return earlier < guess && same(earlier) ? earlier : guess;
}

// ---- labels ----

const DAY_NAMES = ["일", "월", "화", "수", "목", "금", "토"];
/** Monday first, as a Korean week is read. */
export const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0];

export function dayName(weekday: number): string {
  return DAY_NAMES[weekday] ?? "";
}

export function clockText(minute: number): string {
  const m = Math.max(0, Math.min(24 * 60 - 1, Math.floor(minute)));
  return `${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
}

export function parseClock(text: string): number | null {
  const match = /^(\d{1,2}):(\d{2})$/.exec(text.trim());
  if (!match) return null;
  const hour = Number(match[1]);
  const minute = Number(match[2]);
  if (hour > 23 || minute > 59) return null;
  return hour * 60 + minute;
}

/** "12월 24일 09:00", with the year when it is not `now`'s and the weekday when asked. */
export function dateTimeText(epoch: number, zone: ZoneSpec, now: number, weekday = false): string {
  const w = wallTime(epoch, zone);
  const year = wallTime(now, zone).year;
  const date = `${w.year !== year ? `${w.year}년 ` : ""}${w.month}월 ${w.day}일${weekday ? ` (${dayName(w.weekday)})` : ""}`;
  return `${date} ${clockText(w.hour * 60 + w.minute)}`;
}

/** "매일 09:00", "평일 18:30", "매주 월·수 07:00", "한 번 12월 24일 09:00", in the Daemon's zone. */
export function repeatText(sc: Pick<Schedule, "repeat" | "days" | "minute" | "at">, daemon: ZoneSpec, now: number): string {
  switch (sc.repeat) {
    case "once":
      return `한 번 ${dateTimeText(sc.at, daemon, now)}`;
    case "daily":
      return `매일 ${clockText(sc.minute)}`;
    case "weekdays":
      return `평일 ${clockText(sc.minute)}`;
    case "weekly": {
      const days = WEEK_ORDER.filter((d) => sc.days & (1 << d)).map(dayName);
      return `매주 ${days.join("·")} ${clockText(sc.minute)}`;
    }
    default:
      return "알 수 없는 반복";
  }
}

export interface NextRunText {
  /** In this browser's zone. */
  local: string;
  /** In the Daemon's zone, when its clock reads differently at that moment. */
  daemon?: string;
}

export function nextRunText(next: number, browser: ZoneSpec, daemon: ZoneSpec, now: number): NextRunText | null {
  if (!next) return null;
  const local = dateTimeText(next, browser, now, true);
  if (offsetAt(next, browser) === offsetAt(next, daemon)) return { local };
  return { local, daemon: `${dateTimeText(next, daemon, now)} (${daemonZoneLabel(daemon)})` };
}

/** How the screen names the Daemon's zone. */
export function daemonZoneLabel(daemon: ZoneSpec): string {
  if (daemon.name) return daemon.name;
  const sign = daemon.offset < 0 ? "-" : "+";
  const abs = Math.abs(daemon.offset);
  return `UTC${sign}${String(Math.floor(abs / 60)).padStart(2, "0")}:${String(abs % 60).padStart(2, "0")}`;
}

/** Whether the Daemon's clock and this browser's read differently now. */
export function zonesDiffer(browser: ZoneSpec, daemon: ZoneSpec, now: number): boolean {
  return offsetAt(now, browser) !== offsetAt(now, daemon);
}

export const STATUS_LABELS: Record<string, string> = {
  queued: "실행 대기열에 넣음",
  deferred: "연기됨",
  missed: "놓침",
  failed: "실패",
};

export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? (status ? status : "아직 실행하지 않음");
}

export function statusTone(status: string): "ok" | "warn" | "danger" | "none" {
  switch (status) {
    case "queued":
      return "ok";
    case "deferred":
    case "missed":
      return "warn";
    case "failed":
      return "danger";
    default:
      return "none";
  }
}

/** The schedule's name: its title, or the first line of its text. */
export function scheduleName(sc: Pick<Schedule, "title" | "text">): string {
  if (sc.title.trim()) return sc.title.trim();
  const line = sc.text.split(/\r?\n/).find((l) => l.trim())?.trim() ?? "";
  return line.length > 80 ? `${line.slice(0, 80)}…` : line;
}

// ---- the form ----

export interface ScheduleForm {
  title: string;
  text: string;
  target: "session" | "new";
  session: string;
  project: string;
  workspace: string;
  provider: string;
  model: string;
  agent: string;
  repeat: ScheduleRepeat;
  days: number;
  /** "HH:MM" in the Daemon's zone. */
  time: string;
  /** "YYYY-MM-DD" in the Daemon's zone (once). */
  date: string;
  enabled: boolean;
}

export interface ScheduleBody {
  title: string;
  text: string;
  project: string;
  workspace: string;
  session: string;
  provider: string;
  agent: string;
  model: string;
  repeat: ScheduleRepeat;
  days: number;
  minute: number;
  at: number;
  enabled: boolean;
}

const MONDAY_TO_FRIDAY = 0b0111110;

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

/** A blank form: daily at 09:00, a once date of tomorrow (Daemon's zone). */
export function blankForm(daemon: ZoneSpec, now: number, target: Partial<ScheduleForm> = {}): ScheduleForm {
  const tomorrow = wallTime(now + 86_400_000, daemon);
  return {
    title: "",
    text: "",
    target: "new",
    session: "",
    project: "",
    workspace: "",
    provider: "",
    model: "",
    agent: "",
    repeat: "daily",
    days: MONDAY_TO_FRIDAY,
    time: "09:00",
    date: `${tomorrow.year}-${pad(tomorrow.month)}-${pad(tomorrow.day)}`,
    enabled: true,
    ...target,
  };
}

export function formFromSchedule(sc: Schedule, daemon: ZoneSpec, now: number): ScheduleForm {
  const form = blankForm(daemon, now);
  let time = clockText(sc.minute);
  let date = form.date;
  if (sc.repeat === "once" && sc.at > 0) {
    const w = wallTime(sc.at, daemon);
    time = clockText(w.hour * 60 + w.minute);
    date = `${w.year}-${pad(w.month)}-${pad(w.day)}`;
  }
  return {
    title: sc.title,
    text: sc.text,
    target: sc.session ? "session" : "new",
    session: sc.session,
    project: sc.project,
    workspace: sc.workspace,
    provider: sc.provider,
    model: sc.model,
    agent: sc.agent,
    repeat: sc.repeat,
    days: sc.repeat === "weekly" ? sc.days : form.days,
    time,
    date,
    enabled: sc.enabled,
  };
}

function utf8Length(text: string): number {
  return new TextEncoder().encode(text).length;
}

/** Why the form cannot be saved, in the Daemon's words where it has them. */
export function formProblem(form: ScheduleForm, daemon: ZoneSpec, now: number): string | undefined {
  if (!form.text.trim() || utf8Length(form.text) > SCHEDULE_TEXT_BYTES) return "예약할 메시지 길이를 확인하세요.";
  if (utf8Length(form.title.trim()) > SCHEDULE_TITLE_BYTES) return "예약 이름이 너무 깁니다. 한글은 80자, 영문은 240자까지 쓸 수 있습니다.";
  if (form.target === "session" && !form.session) return "예약할 세션을 고르세요.";
  if (form.target === "new" && (!form.project || !form.workspace)) return "등록된 프로젝트와 작업 경로를 선택하세요.";
  if (form.target === "new" && (!form.provider || !form.model || !form.agent)) return "사용 가능한 모델과 Agent 모드를 다시 선택하세요.";
  const minute = parseClock(form.time);
  if (minute === null) return "실행 시각을 확인하세요.";
  if (form.repeat === "weekly" && (form.days & 0x7f) === 0) return "요일을 하나 이상 고르세요.";
  if (form.repeat === "once") {
    const at = onceEpoch(form, daemon);
    if (at === null) return "실행 시각을 확인하세요.";
    if (form.enabled && at <= now) return "실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요.";
  }
  return undefined;
}

function onceEpoch(form: ScheduleForm, daemon: ZoneSpec): number | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(form.date);
  const minute = parseClock(form.time);
  if (!match || minute === null) return null;
  const [year, month, day] = [Number(match[1]), Number(match[2]), Number(match[3])];
  if (month < 1 || month > 12 || day < 1 || day > 31) return null;
  return zonedEpoch(year, month, day, Math.floor(minute / 60), minute % 60, daemon);
}

/**
 * The request body. Every target field is sent, so switching between an
 * existing session and a new one clears what the other used.
 */
export function formBody(form: ScheduleForm, daemon: ZoneSpec): ScheduleBody {
  const minute = parseClock(form.time) ?? 0;
  const session = form.target === "session";
  return {
    title: form.title.trim(),
    text: form.text,
    project: form.project,
    workspace: form.workspace,
    session: session ? form.session : "",
    provider: session ? "" : form.provider,
    agent: session ? "" : form.agent,
    model: session ? "" : form.model,
    repeat: form.repeat,
    days: form.repeat === "weekly" ? form.days & 0x7f : 0,
    minute: form.repeat === "once" ? 0 : minute,
    at: form.repeat === "once" ? (onceEpoch(form, daemon) ?? 0) : 0,
    enabled: form.enabled,
  };
}

export function toggleDay(days: number, weekday: number): number {
  return (days ^ (1 << weekday)) & 0x7f;
}

export interface TargetNames {
  /** The target session's title, when the session is listed. */
  sessionTitle?: string;
  projectName?: string;
  workspaceName?: string;
}

/** "세션 · 결제 리팩터링" or "새 세션 · ez-code · main · fixture/local". */
export function targetText(sc: Pick<Schedule, "session" | "model" | "project">, names: TargetNames): string {
  if (sc.session) return `세션 · ${names.sessionTitle ?? "목록에 없는 세션"}`;
  const where = [names.projectName ?? sc.project, names.workspaceName].filter(Boolean).join(" · ");
  return `새 세션 · ${where}${sc.model ? ` · ${sc.model}` : ""}`;
}
