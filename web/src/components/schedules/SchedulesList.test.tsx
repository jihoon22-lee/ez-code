// Static render (the web suite has no DOM): the list as the screen shows it,
// and the dialog's helpers that keep choices to what the server reports.
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { blankForm, formBody, formFromSchedule, formProblem, type Schedule, type ZoneSpec } from "../../lib/schedules";
import type { Project, Provider, Session } from "../../lib/types";
import type { ListedTask } from "../../store/work";
import { ALL_AVAILABLE, schedulableSessions, settleChoices, settleEdit, unavailableNotes, unavailableProviderLabel } from "./schedule-choices";
import { schedulePolicy, taskPatch } from "./ScheduleDialog";
import { SchedulesList, type SchedulesListProps } from "./SchedulesList";

const SEOUL: ZoneSpec = { name: "Asia/Seoul", offset: 540 };
const NEW_YORK: ZoneSpec = { name: "America/New_York", offset: -300 };
const NOW = Date.UTC(2026, 11, 10, 23, 0);

const schedule = (over: Partial<Schedule> = {}): Schedule => ({
  id: "sch_0123456789abcdef",
  project: "proj",
  workspace: "ws",
  session: "p~s1",
  provider: "",
  agent: "",
  model: "",
  title: "아침 빌드 확인",
  text: "빌드 상태를 확인해 줘",
  repeat: "weekly",
  days: (1 << 1) | (1 << 3),
  minute: 7 * 60,
  at: 0,
  enabled: true,
  next: Date.UTC(2026, 11, 13, 22, 0),
  created: 1,
  updated: 1,
  lastAt: Date.UTC(2026, 11, 9, 22, 0),
  lastStatus: "failed",
  lastDetail: "대기열 한도에 도달했습니다.",
  lastSession: "",
  ...over,
});

const session = (over: Partial<Session> = {}): Session => ({
  key: "p~s1",
  native: "s1",
  provider: "p",
  project: "proj",
  workspace: "ws",
  title: "결제 리팩터링",
  status: "idle",
  agent: "",
  updated: 1,
  attention: { known: true, permissions: 0, questions: 0 },
  ...over,
});

const task = (over: Partial<ListedTask> = {}): ListedTask => ({
  id: "t1", number: 12, title: "로그인 토큰 만료 처리", status: "doing", priority: 0, author: "user", revision: 1, created: 1, updated: 1, links: [], project: "proj", ...over,
});

const project: Project = { id: "proj", name: "ez-code", directory: "/w/ez-code", workspaces: [{ id: "ws", host: "h", directory: "/w/ez-code" }], order: 0, favorite: false };

const noop = () => {};
function render(over: Partial<SchedulesListProps> = {}) {
  const html = renderToStaticMarkup(
    <SchedulesList
      schedules={[schedule()]}
      daemon={SEOUL}
      browser={SEOUL}
      now={NOW}
      sessionsByKey={{ "p~s1": session() }}
      projects={[project]}
      tasks={[]}
      busy=""
      onToggle={noop}
      onRun={noop}
      onEdit={noop}
      onDelete={noop}
      onOpenSession={noop}
      onOpenTask={noop}
      {...over}
    />,
  );
  return html.replace(/<!-- -->/g, "");
}

describe("the schedule list", () => {
  it("distinguishes automatic skips from queued runs and manual attempts", () => {
    for (const repeat of ["once", "daily", "weekdays", "weekly"] as const) {
      expect(schedulePolicy({ kind: "message", target: "session", repeat })).toContain("대기열");
      expect(schedulePolicy({ kind: "message", target: "new", repeat })).toContain("새 세션");
      if (repeat !== "once") expect(schedulePolicy({ kind: "task", target: "new", repeat })).toContain("보류 중");
    }
    expect(schedulePolicy({ kind: "task", target: "session", repeat: "once" })).toContain("끝난 뒤");
    expect(schedulePolicy({ kind: "task", target: "session", repeat: "interval" })).toContain("작업을 맡은 세션");
    expect(schedulePolicy({ kind: "message", target: "new", repeat: "interval" })).toContain("직전 실행");
    expect(schedulePolicy({ kind: "message", target: "session", repeat: "interval" })).toMatch(/대상 세션.+건너뜁니다/);
    const interval = schedule({ repeat: "interval", every: 30, lastStatus: "passed", lastDetail: "세션이 아직 실행 중이라 건너뛰었습니다." });
    expect(render({ schedules: [interval] })).toMatch(/건너뜀.+아직 실행 중.+지금 실행은 세션이 실행 중이어도 대기열/);
    expect(render({ schedules: [schedule({ session: "", task: "t1" })] })).toContain("이전 실행이 끝나기 전에도 새 세션");
  });

  it("says on the card when the schedule's target is gone, and not otherwise", () => {
    const gone = render({ schedules: [schedule({ attention: { code: "deleted", message: "대상 세션이 삭제되었습니다." } })] });
    expect(gone).toContain('data-schedule-field="attention"');
    expect(gone).toContain("대상 세션이 삭제되었습니다. 대상을 되돌리거나, 예약을 편집해 다른 대상을 고르거나, 예약을 삭제하세요.");
    expect(render()).not.toContain('data-schedule-field="attention"');
  });

  it("shows the name, repeat, target, next run, last result and actions", () => {
    const html = render();
    for (const text of ["아침 빌드 확인", "매주 월·수 07:00", "기존 세션 · ez-code · ez-code", "12월 14일 (월) 07:00", "실패", "대기열 한도에 도달했습니다.", "지금 실행", "편집", "삭제"]) {
      expect(html).toContain(text);
    }
    expect(html).toContain('role="switch" aria-checked="true" aria-label="예약 끄기"');
    // Same zone: no second time.
    expect(html).not.toContain("Daemon 시간");
  });

  it("adds the Daemon's time when its clock reads differently", () => {
    const html = render({ browser: NEW_YORK });
    expect(html).toContain("12월 13일 (일) 17:00");
    expect(html).toContain("Daemon 시간 12월 14일 07:00 (Asia/Seoul)");
  });

  it("shows an off schedule as off, and a new-session target", () => {
    const html = render({
      schedules: [schedule({ enabled: false, next: 0, session: "", provider: "p", model: "fixture/local", agent: "build", title: "", lastStatus: "", lastAt: 0, lastDetail: "" })],
    });
    expect(html).toContain("꺼짐");
    expect(html).toContain('aria-label="예약 켜기"');
    expect(html).toContain("새 세션 · ez-code · ez-code · fixture/local");
    expect(html).toContain("빌드 상태를 확인해 줘");
    expect(html).toContain("아직 실행하지 않음");
  });

  it("has a line for its own session and one for the last, each once and only while listed", () => {
    const own = 'data-schedule-field="session"';
    const last = 'data-schedule-field="last-session"';
    const lines = (over: Partial<Schedule>) => {
      const html = render({ schedules: [schedule({ lastStatus: "queued", lastDetail: "", ...over })], sessionsByKey: { "p~s1": session(), "p~s2": session({ key: "p~s2" }) } });
      return [html.includes(own), html.includes(last)];
    };
    expect(lines({})).toEqual([true, false]);
    expect(lines({ lastSession: "p~s1" })).toEqual([true, false]);
    expect(lines({ lastSession: "p~s2" })).toEqual([true, true]);
    expect(lines({ session: "", lastSession: "p~s2" })).toEqual([false, true]);
    expect(lines({ session: "", lastSession: "p~gone" })).toEqual([false, false]);
    expect(lines({ session: "p~gone", lastSession: "p~gone" })).toEqual([false, false]);
    expect(render({ schedules: [schedule({ session: "p~gone" })] })).toContain("목록에 없는 세션 · ez-code");
  });

  it("shows the task it gives, by its own name when the schedule has none", () => {
    const sc = schedule({ task: "t1", title: "", text: "", session: "" });
    const html = render({ schedules: [sc], tasks: [task()] });
    expect(html).toContain('aria-label="#12 로그인 토큰 만료 처리"');
    expect(html).toContain('data-schedule-field="task"');
    expect(html).toContain("진행 중");
    expect(render({ schedules: [{ ...sc, title: "아침 점검" }], tasks: [task()] })).toContain('aria-label="아침 점검"');
    // Until the tasks are read, and for one that is gone.
    const unknown = render({ schedules: [sc] });
    expect(unknown).toContain('aria-label="작업 맡기기"');
    expect(unknown).not.toContain('data-schedule-field="task"');
  });

  it("says until when it repeats, and that it has come to its end", () => {
    const sc = schedule({ repeat: "interval", every: 90, maxRuns: 10, runs: 3, until: "2027-01-31" });
    const html = render({ schedules: [sc] });
    for (const text of ["1시간 30분마다", "10번 중 3번 실행함, 2027년 1월 31일까지"]) expect(html).toContain(text);
    const over = render({ schedules: [{ ...sc, runs: 10, enabled: false, next: 0 }] });
    expect(over).toMatch(/data-schedule-field="next"[^>]*><span[^>]*>끝남</);
    expect(render()).not.toContain('data-schedule-field="end"');
  });

  it("says there are none", () => {
    expect(render({ schedules: [] })).toContain("예약이 없습니다");
  });
});

describe("the dialog's choices", () => {
  const provider = (over: Partial<Provider>): Provider =>
    ({ id: "p", name: "OpenCode", lifecycle: "running", health: { api: true }, models: ["a/one", "a/two"], agents: ["build", "plan"], epoch: "e", ...over }) as Provider;

  it("only offers what the chosen Provider reports, the project's defaults first", () => {
    const projects: Project[] = [{ ...project, defaultProvider: "q", defaultModel: "b/two", defaultAgent: "plan" }];
    const providers = [provider({}), provider({ id: "q", models: ["b/one", "b/two"], agents: ["plan"] })];
    const form = settleChoices({ ...blankForm(SEOUL, NOW), project: "", provider: "" }, providers, projects);
    expect(form).toMatchObject({ project: "proj", workspace: "ws", provider: "q", model: "b/two", agent: "plan" });
    // A model the Provider does not report is replaced.
    expect(settleChoices({ ...form, provider: "p", model: "b/two", agent: "nope" }, providers, projects)).toMatchObject({ provider: "p", model: "a/one", agent: "plan" });
    // A choice it reports is kept.
    expect(settleChoices({ ...form, provider: "p", model: "a/two", agent: "plan" }, providers, projects)).toMatchObject({ model: "a/two", agent: "plan" });
  });

  it("keeps the effort to the model's, and a Worktree to a folder of Git", () => {
    const git: Project = { ...project, workspaces: [...project.workspaces, { id: "git", host: "h", directory: "/w/git", branch: "main" }] };
    const providers = [provider({ variants: { "a/two": ["low", "high"] } })];
    const form = { ...blankForm(SEOUL, NOW), project: "proj", workspace: "git", provider: "p", model: "a/two", variant: "high", worktree: true };
    expect(settleChoices(form, providers, [git])).toMatchObject({ variant: "high", worktree: true });
    expect(settleChoices({ ...form, model: "a/one", workspace: "ws" }, providers, [git])).toMatchObject({ variant: "", worktree: false });
    // While editing, one that is no longer offered stays until the model or the effort is changed.
    const stored = { ...form, variant: "max" };
    expect(settleEdit(stored, providers, [git], stored)).toMatchObject({ shown: { variant: "max" }, unavailable: { model: false, variant: true } });
    expect(settleEdit({ ...stored, model: "a/one" }, providers, [git], stored)).toMatchObject({ shown: { variant: "" }, unavailable: { variant: false } });
  });

  it("goes to the Project of the task that is picked", () => {
    const form = { ...blankForm(SEOUL, NOW), project: "proj", workspace: "ws", session: "p~s1" };
    expect(taskPatch(form, task())).toEqual({ task: "t1" });
    expect(taskPatch(form, task({ project: "other" }))).toEqual({ task: "t1", project: "other", workspace: "", session: "" });
    expect(taskPatch(form, undefined)).toEqual({ task: "" });
  });

  it("targets root sessions that are not archived or read-only reviews", () => {
    const keys = schedulableSessions([
      session({ key: "a" }),
      session({ key: "b", archived: true }),
      session({ key: "c", readOnlyReview: true }),
      session({ key: "d", parentNative: "s1" }),
    ]).map((s) => s.key);
    expect(keys).toEqual(["a"]);
  });

  describe("editing a schedule that starts a new session", () => {
    const other = provider({ id: "q", name: "Codex", models: ["b/one", "b/two"], agents: ["plan"] });
    const stored = (over: Partial<Schedule> = {}) =>
      formFromSchedule(schedule({ session: "", provider: "p", model: "x/old", agent: "build", repeat: "daily", minute: 7 * 60, ...over }), SEOUL, NOW);
    const target = (b: ReturnType<typeof formBody>) => ({ project: b.project, workspace: b.workspace, session: b.session, provider: b.provider, model: b.model, agent: b.agent });
    const unchanged = { project: "proj", workspace: "ws", session: "", provider: "p", model: "x/old", agent: "build" };

    it("keeps the stored target when its Provider is not online, and sends it unchanged", () => {
      const form = { ...stored(), time: "09:30" };
      const { shown, unavailable } = settleEdit(form, [other], [project], stored());
      expect(unavailable).toEqual({ provider: true, model: true, agent: true, variant: false });
      expect(shown).toMatchObject({ provider: "p", model: "x/old", agent: "build" });
      expect(target(formBody(shown, SEOUL))).toEqual(unchanged);
      expect(formBody(shown, SEOUL).minute).toBe(9 * 60 + 30);
    });

    it("keeps a stored model or agent the Provider no longer lists, and marks only that one", () => {
      const form = stored({ agent: "plan" });
      const { shown, unavailable } = settleEdit(form, [provider({})], [project], form);
      expect(unavailable).toEqual({ ...ALL_AVAILABLE, model: true });
      expect(shown).toMatchObject({ provider: "p", model: "x/old", agent: "plan" });
      expect(target(formBody(shown, SEOUL))).toEqual({ ...unchanged, agent: "plan" });
    });

    it("settles the model and agent to the Provider the user picks instead", () => {
      const form = { ...stored(), provider: "q" };
      const { shown, unavailable } = settleEdit(form, [provider({}), other], [project], stored());
      expect(unavailable).toEqual(ALL_AVAILABLE);
      expect(shown).toMatchObject({ provider: "q", model: "b/one", agent: "plan" });
    });

    it("does not block a time-only edit when no Provider is online", () => {
      const form = { ...stored(), time: "10:00" };
      const { shown } = settleEdit(form, [], [project], stored());
      expect(formProblem(shown, SEOUL, NOW)).toBeUndefined();
      expect(target(formBody(shown, SEOUL))).toEqual(unchanged);
      // Creating still needs an online Provider.
      expect(formProblem(settleEdit({ ...blankForm(SEOUL, NOW), target: "new", text: "t" }, [], [project]).shown, SEOUL, NOW)).toBe("사용 가능한 모델과 Agent 모드를 다시 선택하세요.");
    });

    it("settles a new schedule to the online defaults, with nothing marked unavailable", () => {
      const form = { ...blankForm(SEOUL, NOW), target: "new" as const, provider: "gone", model: "x/old", agent: "build" };
      const { shown, unavailable } = settleEdit(form, [provider({})], [project]);
      expect(shown).toMatchObject({ provider: "p", model: "a/one", agent: "build" });
      expect(unavailable).toEqual(ALL_AVAILABLE);
      // Not even when the form happens to equal a stored schedule: only editing passes one.
      expect(settleEdit(stored(), [provider({})], [project]).shown.model).toBe("a/one");
    });

    it("names a stopped Provider by its name, and only an unregistered one by its ID", () => {
      // What the Daemon lists, stopped Providers included; only running ones can be chosen.
      const stopped = provider({ lifecycle: "stopped", health: { process: true, api: false, stream: false } });
      expect(unavailableProviderLabel("p", [other, stopped])).toBe("OpenCode (지금 사용할 수 없음)");
      expect(unavailableProviderLabel("gone", [other, stopped])).toBe("gone (지금 사용할 수 없음)");
    });

    it("words the notice by what is unavailable", () => {
      expect(unavailableNotes({ provider: true, model: true, agent: true, variant: true })).toEqual([
        "이 예약의 Provider가 지금 실행 중이 아닙니다. 그대로 저장하면 Provider·모델·에이전트 설정은 바뀌지 않습니다.",
      ]);
      expect(unavailableNotes({ provider: false, model: true, agent: true, variant: false })).toHaveLength(2);
      expect(unavailableNotes({ ...ALL_AVAILABLE, variant: true })).toEqual(["이 예약의 추론 강도가 모델의 목록에 더 이상 없습니다. 그대로 저장하면 추론 강도는 바뀌지 않습니다."]);
      expect(unavailableNotes(ALL_AVAILABLE)).toEqual([]);
    });
  });
});
