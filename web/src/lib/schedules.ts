// Client and helpers for the Daemon's scheduled prompts (`schedule-v1`).
//
// A schedule's time of day is the Daemon's: "매일 09:00" is 09:00 where the
// Daemon runs. Due times are instants (unix ms). The Daemon names its zone
// (an IANA name, or "" when its host does not say) and its current offset;
// everything here takes the zone as an argument so the tests do not depend
// on the zone of the machine running them.
import { api } from "./api";
import type { Schedule, ScheduleList, ScheduleRepeat } from "./wire.gen";

export { scheduleName } from "./schedule-notices";

export type { Schedule, ScheduleList, ScheduleRepeat, ScheduleStatus } from "./wire.gen";

export const SCHEDULE_LIMIT = 64;
export const SCHEDULE_TEXT_BYTES = 48000;
/** A schedule's name is each new session's name, which the Daemon holds to 240 bytes. */
export const SCHEDULE_TITLE_BYTES = 240;
export const SCHEDULE_RUNS_MAX = 1000;
/** Minutes between two runs of an interval. */
const EVERY_MIN = 5;
const EVERY_MAX = 7 * 24 * 60;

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

/** The day (yyyy-mm-dd) of `zone` at `epoch`. */
export function wallDay(epoch: number, zone: ZoneSpec): string {
  const w = wallTime(epoch, zone);
  return `${w.year}-${pad(w.month)}-${pad(w.day)}`;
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

/** "30분마다", "1시간 30분마다", "3일마다". */
export function everyText(minutes: number): string {
  if (minutes % 1440 === 0) return `${minutes / 1440}일마다`;
  const hours = Math.floor(minutes / 60);
  return `${[hours && `${hours}시간`, minutes % 60 && `${minutes % 60}분`].filter(Boolean).join(" ")}마다`;
}

/** "매일 09:00", "평일 18:30", "매주 월·수 07:00", "한 번 12월 24일 09:00", in the Daemon's zone. */
export function repeatText(sc: Pick<Schedule, "repeat" | "days" | "minute" | "at" | "every">, daemon: ZoneSpec, now: number): string {
  switch (sc.repeat) {
    case "interval":
      return everyText(sc.every ?? 0);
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

/**
 * How long a repeating schedule goes on: "10번 중 3번 실행함", "2027년 1월 31일까지".
 * Nothing for one without an end. `over` when it has come to it.
 */
export function endText(sc: Pick<Schedule, "maxRuns" | "runs" | "until" | "enabled">, daemon: ZoneSpec, now: number): { text: string; over: boolean } | null {
  const today = wallDay(now, daemon);
  const runs = sc.runs ?? 0;
  const parts: string[] = [];
  if (sc.maxRuns) parts.push(`${sc.maxRuns}번 중 ${runs}번 실행함`);
  if (sc.until) {
    const [y, m, d] = sc.until.split("-").map(Number);
    parts.push(`${sc.until.slice(0, 4) === today.slice(0, 4) ? "" : `${y}년 `}${m}월 ${d}일까지`);
  }
  if (!parts.length) return null;
  return { text: parts.join(", "), over: !sc.enabled && ((sc.maxRuns ? runs >= sc.maxRuns : false) || (sc.until ? sc.until < today : false)) };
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
  passed: "건너뜀",
  ended: "끝남",
  failed: "실패",
};

export function statusLabel(status: string): string {
  return STATUS_LABELS[status] ?? (status ? status : "아직 실행하지 않음");
}

export function statusTone(status: string): "ok" | "warn" | "danger" | "neutral" {
  switch (status) {
    case "queued":
    case "ended":
      return "ok";
    case "deferred":
    case "missed":
      return "warn";
    case "failed":
      return "danger";
    default:
      return "neutral";
  }
}

// ---- the form ----

/** Units of an interval, in minutes. */
export const EVERY_UNITS = [
  { minutes: 1, label: "분" },
  { minutes: 60, label: "시간" },
  { minutes: 1440, label: "일" },
] as const;

export interface ScheduleForm {
  title: string;
  /** A message to send, or a task to give. */
  kind: "message" | "task";
  /** The ID of the task. */
  task: string;
  /** The message, or what is added to the task. */
  text: string;
  target: "session" | "new";
  session: string;
  project: string;
  workspace: string;
  provider: string;
  model: string;
  agent: string;
  variant: string;
  /** ID of the role preset of every new session; "" for none. */
  preset: string;
  /** Every new session works in a Worktree of its own. */
  worktree: boolean;
  repeat: ScheduleRepeat;
  days: number;
  /** "HH:MM" in the Daemon's zone. */
  time: string;
  /** "YYYY-MM-DD" in the Daemon's zone (once). */
  date: string;
  /** The interval as it is typed, in `unit` minutes. */
  every: string;
  unit: number;
  /** When the stored interval began. It goes on from there unless its length changes. */
  since?: { every: number; at: number };
  /** As typed; "" is no limit. */
  maxRuns: string;
  /** "YYYY-MM-DD" in the Daemon's zone; "" is no last day. */
  until: string;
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
  variant: string;
  preset: string;
  worktree: boolean;
  task: string;
  repeat: ScheduleRepeat;
  days: number;
  minute: number;
  at: number;
  every: number;
  maxRuns: number;
  until: string;
  enabled: boolean;
}

const MONDAY_TO_FRIDAY = 0b0111110;

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

/** A blank form: daily at 09:00, a once date of tomorrow (Daemon's zone). */
export function blankForm(daemon: ZoneSpec, now: number, target: Partial<ScheduleForm> = {}): ScheduleForm {
  return {
    title: "",
    kind: target.task ? "task" : "message",
    task: "",
    text: "",
    target: "new",
    session: "",
    project: "",
    workspace: "",
    provider: "",
    model: "",
    agent: "",
    variant: "",
    preset: "",
    worktree: false,
    repeat: "daily",
    days: MONDAY_TO_FRIDAY,
    time: "09:00",
    date: wallDay(now + 86_400_000, daemon),
    every: "30",
    unit: 1,
    maxRuns: "",
    until: "",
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
    date = wallDay(sc.at, daemon);
  }
  const every = sc.repeat === "interval" ? (sc.every ?? 0) : 0;
  const unit = [...EVERY_UNITS].reverse().find((u) => every && every % u.minutes === 0)?.minutes ?? form.unit;
  return {
    title: sc.title,
    kind: sc.task ? "task" : "message",
    task: sc.task ?? "",
    text: sc.text,
    target: sc.session ? "session" : "new",
    session: sc.session,
    project: sc.project,
    workspace: sc.workspace,
    provider: sc.provider,
    model: sc.model,
    agent: sc.agent,
    variant: sc.variant ?? "",
    preset: sc.preset ?? "",
    worktree: sc.worktree ?? false,
    repeat: sc.repeat,
    days: sc.repeat === "weekly" ? sc.days : form.days,
    time,
    date,
    every: every ? String(every / unit) : form.every,
    unit,
    since: every ? { every, at: sc.at } : undefined,
    maxRuns: sc.maxRuns ? String(sc.maxRuns) : "",
    until: sc.until ?? "",
    enabled: sc.enabled,
  };
}

function utf8Length(text: string): number {
  return new TextEncoder().encode(text).length;
}

/** What was typed as a count, NaN when it is none. */
function count(text: string): number {
  return /^\d+$/.test(text.trim()) ? Number(text) : NaN;
}

const everyMinutes = (form: ScheduleForm) => count(form.every) * form.unit;

/** Why the form cannot be saved, in the Daemon's words where it has them. */
export function formProblem(form: ScheduleForm, daemon: ZoneSpec, now: number): string | undefined {
  if (form.kind === "task" && !form.task) return "맡길 작업을 고르세요.";
  if ((form.kind === "message" && !form.text.trim()) || utf8Length(form.text) > SCHEDULE_TEXT_BYTES) return "예약할 메시지 길이를 확인하세요.";
  if (utf8Length(form.title.trim()) > SCHEDULE_TITLE_BYTES) return "예약 이름이 너무 깁니다. 한글은 80자, 영문은 240자까지 쓸 수 있습니다.";
  if (form.target === "session" && !form.session) return "예약할 세션을 고르세요.";
  if (form.target === "new" && (!form.project || !form.workspace)) return "등록된 프로젝트와 작업 경로를 선택하세요.";
  if (form.target === "new" && (!form.provider || !form.model || !form.agent)) return "사용 가능한 모델과 Agent 모드를 다시 선택하세요.";
  if (form.repeat === "interval") {
    const every = everyMinutes(form);
    if (!(every >= EVERY_MIN && every <= EVERY_MAX)) return "실행 간격은 5분부터 7일까지 정할 수 있습니다.";
  } else if (parseClock(form.time) === null) return "실행 시각을 확인하세요.";
  if (form.repeat === "weekly" && (form.days & 0x7f) === 0) return "요일을 하나 이상 고르세요.";
  if (form.repeat === "once") {
    const at = onceEpoch(form, daemon);
    if (at === null) return "실행 시각을 확인하세요.";
    if (form.enabled && at <= now) return "실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요.";
    return undefined;
  }
  const runs = count(form.maxRuns);
  if (form.maxRuns.trim() && !(runs >= 1 && runs <= SCHEDULE_RUNS_MAX)) return `최대 횟수는 1번부터 ${SCHEDULE_RUNS_MAX}번까지 정할 수 있습니다.`;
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
  const interval = form.repeat === "interval";
  const every = interval ? everyMinutes(form) : 0;
  const ends = form.repeat !== "once";
  return {
    title: form.title.trim(),
    text: form.text,
    project: form.project,
    workspace: form.workspace,
    session: session ? form.session : "",
    provider: session ? "" : form.provider,
    agent: session ? "" : form.agent,
    model: session ? "" : form.model,
    variant: session ? "" : form.variant,
    preset: session ? "" : form.preset,
    worktree: !session && form.worktree,
    task: form.kind === "task" ? form.task : "",
    repeat: form.repeat,
    days: form.repeat === "weekly" ? form.days & 0x7f : 0,
    minute: ends && !interval ? minute : 0,
    // An interval that is new or of another length begins when it is saved: 0 leaves that to the Daemon.
    at: interval ? (form.since?.every === every ? form.since.at : 0) : ends ? 0 : (onceEpoch(form, daemon) ?? 0),
    every,
    maxRuns: ends ? count(form.maxRuns) || 0 : 0,
    until: ends ? form.until : "",
    enabled: form.enabled,
  };
}

export function toggleDay(days: number, weekday: number): number {
  return (days ^ (1 << weekday)) & 0x7f;
}

export interface TargetNames {
  /** Whether the page knows the target session, whose name the card then has. */
  sessionListed?: boolean;
  projectName?: string;
  workspaceName?: string;
  /** Of the role its new sessions get. */
  roleName?: string;
}

/** Where the runs go: "기존 세션 · ez-code · main" or "새 세션 · ez-code · main · fixture/local". */
export function targetText(sc: Pick<Schedule, "session" | "model" | "variant" | "project" | "worktree">, names: TargetNames): string {
  if (sc.session) return [names.sessionListed ? "기존 세션" : "목록에 없는 세션", names.projectName ?? sc.project, names.workspaceName].filter(Boolean).join(" · ");
  return [sc.worktree ? "새 Worktree의 새 세션" : "새 세션", names.projectName ?? sc.project, names.workspaceName, sc.model, sc.variant, names.roleName && `역할 ${names.roleName}`].filter(Boolean).join(" · ");
}
