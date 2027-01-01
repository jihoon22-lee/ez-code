import { describe, expect, it } from "vitest";
import {
  blankForm,
  clockText,
  daemonZone,
  daemonZoneLabel,
  dateTimeText,
  endText,
  formBody,
  formFromSchedule,
  formProblem,
  knownZone,
  nextRunText,
  offsetAt,
  parseClock,
  repeatText,
  scheduleName,
  statusLabel,
  targetText,
  toggleDay,
  wallTime,
  zonedEpoch,
  zonesDiffer,
  type Schedule,
  type ScheduleForm,
  type ZoneSpec,
} from "./schedules";

const SEOUL: ZoneSpec = { name: "Asia/Seoul", offset: 540 };
const NEW_YORK: ZoneSpec = { name: "America/New_York", offset: -300 };
/** A Daemon whose host does not name its zone. */
const PLUS_NINE: ZoneSpec = { name: "", offset: 540 };
// 2026-12-11 08:00 in Seoul (a Friday).
const NOW = Date.UTC(2026, 11, 10, 23, 0);

const schedule = (over: Partial<Schedule> = {}): Schedule => ({
  id: "sch_0123456789abcdef",
  project: "proj",
  workspace: "ws",
  session: "p~s1",
  provider: "",
  agent: "",
  model: "",
  title: "",
  text: "빌드 상태를 확인해 줘\n둘째 줄",
  repeat: "daily",
  days: 0,
  minute: 9 * 60,
  at: 0,
  enabled: true,
  next: Date.UTC(2026, 11, 11, 0, 0),
  created: 1,
  updated: 1,
  lastAt: 0,
  lastStatus: "",
  lastDetail: "",
  lastSession: "",
  ...over,
});

describe("zones", () => {
  it("reads a zone's wall clock and offset, also across DST", () => {
    expect(wallTime(NOW, SEOUL)).toEqual({ year: 2026, month: 12, day: 11, hour: 8, minute: 0, weekday: 5 });
    expect(wallTime(NOW, PLUS_NINE)).toEqual(wallTime(NOW, SEOUL));
    expect(offsetAt(NOW, SEOUL)).toBe(540);
    expect(offsetAt(NOW, NEW_YORK)).toBe(-300);
    expect(offsetAt(Date.UTC(2026, 6, 1), NEW_YORK)).toBe(-240);
  });

  it("turns a wall clock time into the instant, the earlier one when it repeats", () => {
    expect(zonedEpoch(2026, 12, 24, 9, 0, SEOUL)).toBe(Date.UTC(2026, 11, 24, 0, 0));
    expect(zonedEpoch(2026, 12, 24, 9, 0, PLUS_NINE)).toBe(Date.UTC(2026, 11, 24, 0, 0));
    expect(zonedEpoch(2026, 7, 1, 9, 0, NEW_YORK)).toBe(Date.UTC(2026, 6, 1, 13, 0));
    // 01:30 on 2026-11-01 happens twice in New York: the EDT one first.
    expect(zonedEpoch(2026, 11, 1, 1, 30, NEW_YORK)).toBe(Date.UTC(2026, 10, 1, 5, 30));
    // 02:30 on 2026-03-08 does not happen; some nearby instant, never NaN.
    expect(Number.isFinite(zonedEpoch(2026, 3, 8, 2, 30, NEW_YORK))).toBe(true);
  });

  it("does not trust a zone this browser does not know", () => {
    expect(knownZone("Asia/Seoul")).toBe("Asia/Seoul");
    expect(knownZone("Not/AZone")).toBe("");
    expect(knownZone("")).toBe("");
    expect(daemonZone({ timezone: "Not/AZone", offset: 540 })).toEqual(PLUS_NINE);
    expect(daemonZoneLabel(SEOUL)).toBe("Asia/Seoul");
    expect(daemonZoneLabel(PLUS_NINE)).toBe("UTC+09:00");
    expect(daemonZoneLabel({ name: "", offset: -210 })).toBe("UTC-03:30");
    expect(zonesDiffer(SEOUL, PLUS_NINE, NOW)).toBe(false);
    expect(zonesDiffer(SEOUL, NEW_YORK, NOW)).toBe(true);
  });
});

describe("labels", () => {
  it("says the repeat in Korean, in the Daemon's zone", () => {
    expect(repeatText(schedule(), SEOUL, NOW)).toBe("매일 09:00");
    expect(repeatText(schedule({ repeat: "weekdays", minute: 18 * 60 + 30 }), SEOUL, NOW)).toBe("평일 18:30");
    expect(repeatText(schedule({ repeat: "weekly", days: (1 << 1) | (1 << 3), minute: 7 * 60 }), SEOUL, NOW)).toBe("매주 월·수 07:00");
    expect(repeatText(schedule({ repeat: "weekly", days: (1 << 0) | (1 << 6) | (1 << 1), minute: 0 }), SEOUL, NOW)).toBe("매주 월·토·일 00:00");
    expect(repeatText(schedule({ repeat: "once", at: Date.UTC(2026, 11, 24, 0, 0) }), SEOUL, NOW)).toBe("한 번 12월 24일 09:00");
    expect(repeatText(schedule({ repeat: "once", at: Date.UTC(2027, 0, 2, 0, 0) }), SEOUL, NOW)).toBe("한 번 2027년 1월 2일 09:00");
    for (const [every, text] of [[5, "5분마다"], [60, "1시간마다"], [90, "1시간 30분마다"], [1440, "1일마다"], [10080, "7일마다"], [1500, "25시간마다"]] as const) {
      expect(repeatText(schedule({ repeat: "interval", every }), SEOUL, NOW)).toBe(text);
    }
  });

  it("says how long a repeating schedule goes on, by the Daemon's day", () => {
    expect(endText(schedule(), SEOUL, NOW)).toBeNull();
    expect(endText(schedule({ maxRuns: 10 }), SEOUL, NOW)).toEqual({ text: "10번 중 0번 실행함", over: false });
    expect(endText(schedule({ maxRuns: 10, runs: 10, enabled: false }), SEOUL, NOW)).toMatchObject({ over: true });
    // Turned off by hand before its end.
    expect(endText(schedule({ maxRuns: 10, runs: 4, enabled: false }), SEOUL, NOW)).toMatchObject({ over: false });
    // NOW is already the 11th in Seoul and still the 10th in New York.
    const last = schedule({ until: "2026-12-10", enabled: false });
    expect(endText(last, SEOUL, NOW)).toEqual({ text: "12월 10일까지", over: true });
    expect(endText(last, NEW_YORK, NOW)).toEqual({ text: "12월 10일까지", over: false });
    expect(endText(schedule({ until: "2027-01-31" }), SEOUL, NOW)?.text).toBe("2027년 1월 31일까지");
  });

  it("gives the next run in this browser's zone, and the Daemon's when it reads differently", () => {
    const next = Date.UTC(2026, 11, 12, 0, 0);
    expect(nextRunText(next, SEOUL, SEOUL, NOW)).toEqual({ local: "12월 12일 (토) 09:00" });
    expect(nextRunText(next, SEOUL, PLUS_NINE, NOW)).toEqual({ local: "12월 12일 (토) 09:00" });
    expect(nextRunText(next, NEW_YORK, SEOUL, NOW)).toEqual({ local: "12월 11일 (금) 19:00", daemon: "12월 12일 09:00 (Asia/Seoul)" });
    expect(nextRunText(0, SEOUL, SEOUL, NOW)).toBeNull();
    expect(dateTimeText(next, SEOUL, NOW, true)).toBe("12월 12일 (토) 09:00");
  });

  it("names the last result and the schedule", () => {
    expect(statusLabel("queued")).toBe("실행 대기열에 넣음");
    expect(statusLabel("deferred")).toBe("연기됨");
    expect(statusLabel("missed")).toBe("놓침");
    expect(statusLabel("failed")).toBe("실패");
    expect(statusLabel("passed")).toBe("건너뜀");
    expect(statusLabel("ended")).toBe("끝남");
    expect(statusLabel("")).toBe("아직 실행하지 않음");
    expect(scheduleName(schedule())).toBe("빌드 상태를 확인해 줘");
    expect(scheduleName(schedule({ title: " 아침 점검 " }))).toBe("아침 점검");
    expect(scheduleName(schedule({ text: "\n\n" + "가".repeat(100) }))).toBe("가".repeat(80) + "…");
    // One that gives a task goes by the task, not by what is added to it.
    const forTask = schedule({ task: "t1", text: "어제 이후만" });
    expect(scheduleName(forTask, { number: 12, title: "토큰 만료" })).toBe("#12 토큰 만료");
    expect(scheduleName(forTask)).toBe("작업 맡기기");
    expect(scheduleName({ ...forTask, title: "아침 점검" }, { number: 12, title: "토큰 만료" })).toBe("아침 점검");
    expect(targetText(schedule(), { sessionListed: true, projectName: "ez-code", workspaceName: "main" })).toBe("기존 세션 · ez-code · main");
    expect(targetText(schedule(), { projectName: "ez-code" })).toBe("목록에 없는 세션 · ez-code");
    expect(targetText(schedule({ session: "", model: "fixture/local" }), { projectName: "ez-code", workspaceName: "main" })).toBe("새 세션 · ez-code · main · fixture/local");
    expect(targetText(schedule({ session: "", model: "fixture/local", variant: "high", worktree: true }), { projectName: "ez-code", workspaceName: "main" })).toBe(
      "새 Worktree의 새 세션 · ez-code · main · fixture/local · high",
    );
  });

  it("reads and writes times of day", () => {
    expect(clockText(0)).toBe("00:00");
    expect(clockText(23 * 60 + 59)).toBe("23:59");
    expect(parseClock("9:05")).toBe(545);
    expect(parseClock("24:00")).toBeNull();
    expect(parseClock("12:60")).toBeNull();
    expect(parseClock("noon")).toBeNull();
  });
});

describe("the form", () => {
  const newSession = (over: Partial<ScheduleForm> = {}): ScheduleForm => ({
    ...blankForm(SEOUL, NOW),
    text: "점검해 줘",
    target: "new",
    project: "proj",
    workspace: "ws",
    provider: "p",
    model: "fixture/local",
    agent: "build",
    ...over,
  });

  it("starts daily at 09:00, weekdays picked for weekly, tomorrow for once", () => {
    const form = blankForm(SEOUL, NOW, { target: "session", session: "p~s1" });
    expect(form).toMatchObject({ repeat: "daily", time: "09:00", date: "2026-12-12", days: 0b0111110, enabled: true, target: "session", session: "p~s1" });
  });

  it("sends every target field, so switching targets clears the other one", () => {
    expect(formBody(newSession(), SEOUL)).toEqual({
      title: "", text: "점검해 줘", project: "proj", workspace: "ws", session: "", provider: "p", agent: "build", model: "fixture/local",
      variant: "", preset: "", worktree: false, task: "", repeat: "daily", days: 0, minute: 540, at: 0, every: 0, maxRuns: 0, until: "", enabled: true,
    });
    const session = formBody(newSession({ target: "session", session: "p~s1", title: "  아침 ", variant: "high", preset: "r1", worktree: true }), SEOUL);
    expect(session).toMatchObject({ session: "p~s1", provider: "", agent: "", model: "", variant: "", preset: "", worktree: false, title: "아침" });
  });

  it("turns weekly and once into the Daemon's fields", () => {
    expect(formBody(newSession({ repeat: "weekly", days: (1 << 1) | (1 << 3), time: "07:00" }), SEOUL)).toMatchObject({ repeat: "weekly", days: 10, minute: 420, at: 0 });
    expect(formBody(newSession({ repeat: "once", date: "2026-12-24", time: "09:00" }), SEOUL)).toMatchObject({ repeat: "once", days: 0, minute: 0, at: Date.UTC(2026, 11, 24, 0, 0) });
    expect(formBody(newSession({ repeat: "once", date: "2026-12-24", time: "09:00" }), NEW_YORK).at).toBe(Date.UTC(2026, 11, 24, 14, 0));
  });

  it("gives a task, with or without something to add", () => {
    const form = newSession({ kind: "task", task: "t1", text: "" });
    expect(formProblem(form, SEOUL, NOW)).toBeUndefined();
    expect(formBody(form, SEOUL)).toMatchObject({ task: "t1", text: "" });
    expect(formProblem({ ...form, task: "" }, SEOUL, NOW)).toBe("맡길 작업을 고르세요.");
    // Back to a message, the task that was picked is not sent.
    expect(formBody({ ...form, kind: "message", text: "점검해 줘" }, SEOUL).task).toBe("");
    expect(blankForm(SEOUL, NOW, { task: "t1" }).kind).toBe("task");
  });

  it("repeats after an interval, which goes on from where it began", () => {
    const form = newSession({ repeat: "interval", every: "2", unit: 60, maxRuns: " 10 ", until: "2026-12-31", time: "" });
    expect(formProblem(form, SEOUL, NOW)).toBeUndefined();
    expect(formBody(form, SEOUL)).toMatchObject({ repeat: "interval", every: 120, at: 0, minute: 0, days: 0, maxRuns: 10, until: "2026-12-31" });
    const at = Date.UTC(2026, 11, 1);
    const stored = formFromSchedule(schedule({ repeat: "interval", every: 120, at, maxRuns: 10, until: "2026-12-31" }), SEOUL, NOW);
    expect(stored).toMatchObject({ every: "2", unit: 60, maxRuns: "10", until: "2026-12-31" });
    expect(formBody({ ...stored, text: "다른 말" }, SEOUL)).toMatchObject({ every: 120, at });
    expect(formBody({ ...stored, every: "120", unit: 1 }, SEOUL)).toMatchObject({ every: 120, at });
    expect(formBody({ ...stored, every: "3" }, SEOUL)).toMatchObject({ every: 180, at: 0 });
    expect(formFromSchedule(schedule({ repeat: "interval", every: 90, at }), SEOUL, NOW)).toMatchObject({ every: "90", unit: 1 });
    expect(formFromSchedule(schedule({ repeat: "interval", every: 2880, at }), SEOUL, NOW)).toMatchObject({ every: "2", unit: 1440 });
    for (const [every, unit] of [["4", 1], ["", 1], ["1.5", 60], ["-5", 1], ["8", 1440]] as const) {
      expect(formProblem({ ...form, every, unit }, SEOUL, NOW)).toBe("실행 간격은 5분부터 7일까지 정할 수 있습니다.");
    }
  });

  it("ends after so many runs or a day, unless it runs once", () => {
    for (const maxRuns of ["0", "1001", "열 번", "-1"]) expect(formProblem(newSession({ maxRuns }), SEOUL, NOW)).toBe("최대 횟수는 1번부터 1000번까지 정할 수 있습니다.");
    expect(formBody(newSession({ maxRuns: "1000", until: "2027-01-31" }), SEOUL)).toMatchObject({ maxRuns: 1000, until: "2027-01-31" });
    // What was typed for another kind of repeat does not stand in the way.
    const once = newSession({ repeat: "once", date: "2026-12-24", maxRuns: "0", until: "2026-12-01", every: "0" });
    expect(formProblem(once, SEOUL, NOW)).toBeUndefined();
    expect(formBody(once, SEOUL)).toMatchObject({ maxRuns: 0, until: "", every: 0 });
  });

  it("says what is missing before it is sent", () => {
    expect(formProblem(newSession(), SEOUL, NOW)).toBeUndefined();
    expect(formProblem(newSession({ text: "  " }), SEOUL, NOW)).toBe("예약할 메시지 길이를 확인하세요.");
    expect(formProblem(newSession({ text: "가".repeat(16001) }), SEOUL, NOW)).toBe("예약할 메시지 길이를 확인하세요.");
    // The name becomes each new session's name, which holds 240 bytes: 80
    // Korean syllables, 240 ASCII letters. Counted in characters, 81 to 240
    // syllables passed here and were cut short on the Daemon.
    const tooLong = "예약 이름이 너무 깁니다. 한글은 80자, 영문은 240자까지 쓸 수 있습니다.";
    expect(formProblem(newSession({ title: "가".repeat(81) }), SEOUL, NOW)).toBe(tooLong);
    expect(formProblem(newSession({ title: "a".repeat(241) }), SEOUL, NOW)).toBe(tooLong);
    expect(formProblem(newSession({ title: "가".repeat(80) }), SEOUL, NOW)).toBeUndefined();
    expect(formProblem(newSession({ title: "a".repeat(240) }), SEOUL, NOW)).toBeUndefined();
    expect(formProblem(newSession({ target: "session", session: "" }), SEOUL, NOW)).toBe("예약할 세션을 고르세요.");
    expect(formProblem(newSession({ model: "" }), SEOUL, NOW)).toBe("사용 가능한 모델과 Agent 모드를 다시 선택하세요.");
    expect(formProblem(newSession({ time: "25:00" }), SEOUL, NOW)).toBe("실행 시각을 확인하세요.");
    expect(formProblem(newSession({ repeat: "weekly", days: 0 }), SEOUL, NOW)).toBe("요일을 하나 이상 고르세요.");
    expect(formProblem(newSession({ repeat: "once", date: "2026-12-11", time: "07:59" }), SEOUL, NOW)).toBe("실행 시각이 이미 지났습니다. 앞으로의 시각을 고르세요.");
    expect(formProblem(newSession({ repeat: "once", date: "2026-12-11", time: "07:59", enabled: false }), SEOUL, NOW)).toBeUndefined();
    expect(formProblem(newSession({ repeat: "once", date: "" }), SEOUL, NOW)).toBe("실행 시각을 확인하세요.");
  });

  it("opens an existing schedule as it was saved", () => {
    expect(formFromSchedule(schedule({ title: "아침", repeat: "weekly", days: 10, minute: 7 * 60 }), SEOUL, NOW)).toMatchObject({
      title: "아침", target: "session", session: "p~s1", repeat: "weekly", days: 10, time: "07:00",
    });
    const once = formFromSchedule(schedule({ session: "", provider: "p", model: "m", agent: "a", repeat: "once", at: Date.UTC(2026, 11, 24, 0, 30) }), SEOUL, NOW);
    expect(once).toMatchObject({ target: "new", provider: "p", repeat: "once", date: "2026-12-24", time: "09:30" });
    expect(formBody(once, SEOUL).at).toBe(Date.UTC(2026, 11, 24, 0, 30));
  });

  it("toggles weekdays in the bitmask", () => {
    expect(toggleDay(0, 0)).toBe(1);
    expect(toggleDay(1, 0)).toBe(0);
    expect(toggleDay(0b0111110, 6)).toBe(0b1111110);
  });
});
