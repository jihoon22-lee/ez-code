// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import { PROJECT_TRUST_FEATURE } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { progressArrived } from "../../store/progress";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { SchedulesView } from "./SchedulesView";

const clock = Date.UTC(2026, 9, 8, 4);
const schedule = {
  id: "weekly", project: session.project, workspace: session.workspace, session: session.key,
  title: "주간 검사", text: "결과 확인", repeat: "weekly", days: 2, minute: 540, at: 0, enabled: true,
  next: clock + 86400000, lastSession: session.key, lastStatus: "failed", lastDetail: "실패 사유", lastAt: clock - 86400000,
};
const list = { timezone: "Asia/Seoul", offset: 540, now: clock, schedules: [schedule] };
let reply: (call: Call) => unknown;
// All actions end at this fixture. Nothing is scheduled outside the component.
const { button, click, render, get, calls, writes } = componentFixture(req => {
  if (req.method === "PATCH" && req.url === "/api/projects/p") return { ...project, ...req.body };
  if (!req.url.startsWith("/api/schedules")) return;
  return reply(req);
});
beforeEach(() => {
  useUI.getState().openSchedules();
  reply = () => list;
});
const dialog = () => get('[role="dialog"]');
const message = () => get<HTMLTextAreaElement>('[aria-label="예약할 메시지"]');
const reads = () => calls.filter(c => c.url === "/api/schedules" && c.method === "GET");

it("recovers from a failed first read and keeps the last known data on refresh failure", async () => {
  let n = 0;
  reply = () => ++n === 2 ? list : new Response("일시 중단", { status: 503 });
  await render(<SchedulesView />);
  expect(button("예약 만들기").disabled).toBe(true);
  await click("다시 시도");
  expect(get("h2").textContent).toContain(schedule.title);
  await click("새로고침");
  expect(get('[role="alert"]').textContent).toContain("일시 중단");
  expect(get("h2").textContent).toContain(schedule.title);
  expect(writes()).toHaveLength(0);
});

it("retains a newer result when an older read finishes and suspends refreshes in the background", async () => {
  vi.useFakeTimers();
  const old = pending<unknown>();
  let readsStarted = 0;
  reply = () => ++readsStarted === 1 ? old.promise : list;
  await render(<SchedulesView />);
  await click("새로고침");
  await act(async () => { old.resolve({ ...list, schedules: [] }); });
  expect(reads()[0].signal?.aborted).toBe(true);
  expect(get("h2").textContent).toContain(schedule.title);
  const state = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
  const later = () => act(async () => { await vi.advanceTimersByTimeAsync(15001); });
  await later();
  expect(reads()).toHaveLength(2);
  state.mockReturnValue("visible");
  await later();
  expect(reads()).toHaveLength(3);
  await render(null);
  await later();
  expect(reads()).toHaveLength(3);
});

it("shows a denied action, prevents a duplicate run while pending and asks before deletion", async () => {
  const delayed = pending<unknown>();
  reply = ({ url, method }) => {
    if (method === "PATCH") return new Response("보류됨", { status: 409 });
    if (url.endsWith("/run")) return delayed.promise;
    return list;
  };
  await render(<SchedulesView />);
  await click("예약 끄기");
  expect(useToasts.getState().items.at(-1)?.detail).toBe("보류됨");
  await click("지금 실행");
  expect(button("지금 실행").disabled).toBe(true);
  expect(button("삭제").disabled).toBe(true);
  await act(async () => { delayed.resolve({ schedule, session: session.key }); });
  expect(useToasts.getState().items.at(-1)?.title).toContain("대기열");
  await click("삭제");
  expect(dialog().textContent).toContain(schedule.title);
  expect(writes()).toHaveLength(2);
  await click(button("삭제", dialog()));
  expect(writes().map(c => [c.url, c.method])).toEqual([
    ["/api/schedules/weekly", "PATCH"], ["/api/schedules/weekly/run", "POST"], ["/api/schedules/weekly", "DELETE"],
  ]);
  expect(writes()[0].body).toEqual({ enabled: false });
});

it("shows what the last session is at, follows it, and opens it", async () => {
  const last = { ...session, key: "fixture~ses_2", title: "밤새 돌린 검사" };
  useAppStore.setState((s) => ({ sessions: [...s.sessions, last], sessionsByKey: { ...s.sessionsByKey, [last.key]: last } }));
  const left = { ...schedule, session: "", provider: "fixture", lastSession: last.key, lastStatus: "passed", lastDetail: "세션이 응답을 기다리고 있어 건너뛰었습니다." };
  reply = () => ({ ...list, schedules: [left] });
  await act(async () => progressArrived(last.key, { state: "reply", asks: 1, ask: { kind: "permission", text: "pnpm test" } }));
  await render(<SchedulesView />);
  expect(get('[data-schedule-field="last"]').textContent).toContain("응답을 기다리고 있어 건너뛰었습니다.");
  const line = () => get('[data-schedule-field="last-session"]');
  expect(line().textContent).toContain("밤새 돌린 검사");
  expect(line().textContent).toContain("응답 필요");
  await act(async () => progressArrived(last.key, { state: "working", started: clock, tool: { name: "bash", kind: "shell", target: "pnpm test" }, phase: "tool" }));
  expect(line().textContent).toContain("실행 중");
  await click(line().querySelector("button")!);
  expect(useUI.getState().mainView).toBe("session");
  expect(useUI.getState().layout.left.active).toBe(last.key);
});

it("opens the requested edit only once and retains the changed text after a save error", async () => {
  useUI.getState().editSchedule(schedule.id);
  let fail = true;
  reply = ({ method }) => method === "PATCH" && fail ? new Response("저장하지 못함", { status: 409 }) : list;
  await render(<SchedulesView />);
  expect(useUI.getState().scheduleEdit).toBe("");
  expect(message().value).toBe(schedule.text);
  await input(message(), "수정된 메시지");
  await click("저장");
  expect(dialog().textContent).toContain("저장하지 못함");
  expect(message().value).toBe("수정된 메시지");
  fail = false;
  await click("저장");
  expect(writes()[1]).toMatchObject({ method: "PATCH", body: { session: session.key, text: "수정된 메시지", project: "p", workspace: "w" } });
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  await click("편집");
  expect(message().value).toBe(schedule.text);
  await click("취소");
});

it("keeps dirty drafts through a cancelled close and never copies them to another schedule", async () => {
  const other = { ...schedule, id: "other", title: "야간", text: "추가 메시지" };
  reply = () => ({ ...list, schedules: [schedule, other] });
  useUI.getState().editSchedule(schedule.id);
  await render(<SchedulesView />);
  const read = () => document.querySelectorAll('[role="dialog"]').length;
  await input(message(), "임시 입력");
  await click("취소");
  expect(read()).toBe(2);
  await click("계속 편집");
  expect(message().value).toBe("임시 입력");
  await input(message(), schedule.text);
  await click("취소");
  expect(read()).toBe(0);
  await act(async () => { useUI.getState().editSchedule(other.id); });
  expect(message().value).toBe(other.text);
  await click("간격");
  expect(dialog().textContent).toContain("건너뜁니다");
  expect(dialog().textContent).not.toContain("끝난 뒤에");
  await click("취소");
  await click("변경사항 버리기");
  expect(read()).toBe(0);
  await click("예약 만들기");
  expect(message().value).toBe("");
  await input(message(), "저장 전");
  await click("취소");
  await click("변경사항 버리기");
  expect(read()).toBe(0);
  expect(writes()).toHaveLength(0);
});

it("honours the session target and never posts an empty message", async () => {
  useUI.getState().openSchedules(session.key);
  await render(<SchedulesView />);
  expect(useUI.getState().scheduleFor).toBe("");
  expect(get<HTMLSelectElement>('[aria-label="세션 선택"]').value).toBe(session.key);
  // Nobody may be there to answer at that time.
  expect(get("[data-scheduled-approvals]").textContent).toContain("이 프로젝트는 승인을 묻습니다.");
  await click(button("묻지 않고 진행…", dialog()));
  expect(useUI.getState().autoProjectId).toBe(session.project);
  expect(message().value).toBe("");
  await click(button("예약 만들기", dialog()));
  expect(writes()).toHaveLength(0);
  await input(message(), "새 확인");
  await input(get<HTMLInputElement>('input[placeholder*="메시지 첫 줄"]'), "대상 확인");
  await click(button("예약 만들기", dialog()));
  expect(writes()[0]).toMatchObject({ method: "POST", url: "/api/schedules", body: { text: "새 확인", session: session.key, title: "대상 확인" } });
});

it("says that every run would fail without the trust, takes it there, and saves either way", async () => {
  const claude = { ...provider, id: "cc", name: "Claude Code", protocol: "claude-code", lifecycle: "stopped" as const };
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE], projects: [{ ...project, configTrusted: false }], providers: [provider, claude] });
  const notice = () => document.querySelector<HTMLElement>("[data-project-trust=notice]");
  await render(<SchedulesView />);
  await click("예약 만들기");
  // For a new session by what is chosen, for one that is there by where it is.
  expect(notice()?.dataset.trustQuestion).toBe("both");
  await click("기존 세션");
  expect(notice()).toBeNull();
  const field = get<HTMLSelectElement>('[aria-label="세션 선택"]');
  await act(async () => { field.value = session.key; field.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(notice()?.dataset.trustQuestion).toBe("both");
  await input(message(), "변경을 확인해 줘");
  expect(button("예약 만들기", dialog()).disabled).toBe(false);
  await click("저장소 설정 신뢰");
  expect(notice()).toBeNull();
  await click(button("예약 만들기", dialog()));
  expect(writes().map(c => [c.method, c.url])).toEqual([["PATCH", "/api/projects/p"], ["POST", "/api/schedules"]]);
  expect(writes()[0].body).toEqual({ configTrusted: true, configTrustClaude: true });
});

it("notifies a stale edit and does not show native controls after the provider goes offline", async () => {
  useUI.getState().editSchedule("removed");
  useAppStore.setState({ features: ["opencode-media-v2"] });
  await render(<SchedulesView />);
  expect(useToasts.getState().items.at(-1)?.title).toContain("예약을 찾을 수 없습니다");
  await click("OpenCode 자동화");
  expect(button("OpenCode 자동화").getAttribute("aria-selected")).toBe("true");
  await click("ez-code 예약 실행");
  act(() => useAppStore.setState({ providers: [] }));
  expect(document.querySelector('[role="tablist"]')).toBeNull();
  await click("예약 만들기");
  expect(dialog().textContent).toContain("예약 만들기");
  await click("취소");
  expect(writes()).toHaveLength(0);
});
