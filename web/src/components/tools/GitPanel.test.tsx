// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending, type Call } from "../../../tests/component-fixture";
import { answer, flowOf, forgetFlows, pullOf } from "../../../tests/flow-fixture";
import { hookRunOf, hooksOf, kept } from "../../../tests/hooks-fixture";
import { pullsArrived } from "../../store/flow";
import { gitHooks } from "../../store/hook-runs";
import { useToasts } from "../../store/toast-store";
import { workspaceGit, type GitStatus } from "../../store/workspace-git";
import { GitPanel } from "./GitPanel";
import { commitDrafts } from "./git-panel-state";

const staged = { path: "one.txt", status: "modified", staged: true };
const unstaged = { path: "two.txt", status: "modified", staged: false };
const commit = { hash: "abcdef1234", subject: "기록 수정", author: "test", date: "2026-01-01" };
const status: GitStatus = { available: true, branch: "main", branches: ["main", "work"], ahead: 1, behind: 2,
  staged: [staged], unstaged: [unstaged], commits: [commit] };
const diff = (name: string) => ({ path: name, diff: "@@ -1,2 +1,2 @@\n context\n-before\n+" + name + " added\n", staged: false });
let override: (req: Call) => unknown;
const { button, calls, get, render, click, writes } = componentFixture(req => {
  const next = override(req);
  if (next !== undefined) return next;
  if (req.url.endsWith("/git")) return status;
  if (req.url.endsWith("/flow")) return flowOf({ login: false });
  if (req.url.endsWith("/git/hooks")) return hooksOf();
  if (req.url.includes("/diff?")) return diff(new URL(req.url, "http://localhost").searchParams.get("path")!);
  if (req.url.endsWith("/git/stash")) return { items: [{ ref: "stash@{0}", oid: "a".repeat(40), message: "임시", date: "2026-01-01" }] };
  if (req.url.endsWith(commit.hash)) return { ...diff("committed"), hash: commit.hash };
  return {};
});
beforeEach(() => {
  forgetFlows();
  workspaceGit.invalidate("w");
  gitHooks.invalidate("w");
  commitDrafts.set("w", "");
  override = () => undefined;
});
const field = () => get<HTMLInputElement>('input[placeholder*="커밋"]');
const show = (mobile = false) => render(<GitPanel workspaceId="w" mobile={mobile} />);

it("removes the old diff while waiting for a different file and identifies partial results", async () => {
  const next = pending<unknown>();
  override = ({ url }) => url.includes("path=two.txt") ? next.promise : url.endsWith("/git") ? { ...status, truncated: true } : undefined;
  await show();
  await click(staged.path);
  expect(document.body.textContent).toContain("one.txt added");
  await click(unstaged.path);
  expect(document.body.textContent).not.toContain("one.txt added");
  expect(document.body.textContent).toContain("불러오는 중");
  await act(async () => { next.resolve({ ...diff("two.txt"), truncated: true }); });
  expect(document.body.textContent).toContain("변경 목록의 일부");
  expect(document.body.textContent).toContain("차이의 일부");
  await click("Unified");
  expect(get("table").textContent).toContain("two.txt added");
  await click("Split");
  expect(get("table").querySelector("td[colspan='4']")).toBeNull();
});

it("ignores the failure of a superseded request and distinguishes a failed read from an empty diff", async () => {
  const first = pending<Response>();
  override = ({ url }) => url.includes("path=one.txt") ? first.promise : undefined;
  await show();
  await click(staged.path);
  await click(unstaged.path);
  await act(async () => { first.resolve(new Response("오래된 요청", { status: 500 })); });
  expect(document.body.textContent).toContain("two.txt added");
  await click(staged.path);
  expect(document.body.textContent).toContain("차이를 읽지 못했습니다");
  expect(document.body.textContent).not.toContain("표시할 diff가 없습니다");
});

it("respects user edits during message generation and during commit", async () => {
  const message = pending<unknown>();
  const submitted = pending<unknown>();
  override = ({ url }) => url.endsWith("commit-message") ? message.promise : url.endsWith("/commit") ? submitted.promise : undefined;
  await show();
  await click("커밋 메시지 자동 생성");
  await input(field(), "확인 후 저장");
  await act(async () => { message.resolve({ message: "오래된 제안" }); });
  expect(field().value).toBe("확인 후 저장");
  await click("커밋");
  expect(button("커밋").disabled).toBe(true);
  await input(field(), "다음 커밋");
  await act(async () => { submitted.resolve({}); });
  expect(field().value).toBe("다음 커밋");
  expect(writes().filter(r => r.url.endsWith("/commit")).map(r => r.body)).toEqual([{ message: "확인 후 저장", follow: true }]);
});

it("shows the hooks of a commit while they run and why they refused it, and keeps its message", async () => {
  const end = pending<unknown>();
  const run = hookRunOf("running", { id: "panel-1", output: "lint…\n" });
  override = ({ url }) =>
    url.endsWith("/git/commit") ? Response.json({ hookRun: run }, { status: 202 })
    : url.includes("/git/hook-runs/") ? end.promise
    : url.endsWith("/git/hooks") ? hooksOf({ enabled: true, commit: ["pre-commit"] })
    : undefined;
  await show();
  await input(field(), "fix: 만료");
  await click("커밋");
  await vi.waitFor(() => expect(get("[data-hook-run=running]").textContent).toContain("커밋하면서 Hook을 실행하는 중"));
  expect(get("[data-hook-run] pre").textContent).toBe("lint…\n");
  // Nothing else begins in the working tree meanwhile.
  for (const label of ["커밋", "원격으로 푸시", "원격 변경 받기 (pull --ff-only)"]) expect(button(label).disabled, label).toBe(true);
  const failed = hookRunOf("failed", { id: "panel-1", output: "1 problem\n", message: "커밋하지 못했습니다. 출력을 확인하세요." });
  await act(async () => end.resolve({ hookRun: failed, ...kept(409, { message: failed.message, hookRun: failed }, "hook-failed") }));
  await vi.waitFor(() => expect(get("[data-hook-run=failed]").textContent).toContain("커밋하지 못했습니다. 출력을 확인하세요."));
  // It is said once.
  expect(useToasts.getState().items).toEqual([]);
  expect(field().value).toBe("fix: 만료");
  expect(button("커밋").disabled).toBe(false);
  button("커밋 Hook 고치게 하기");
});

it("changes nothing while hooks run there, whoever began them", async () => {
  await act(async () => pullsArrived(answer(pullOf())));
  const end = pending<unknown>();
  const run = hookRunOf("running", { id: "panel-2", started: 2_000_000 });
  override = ({ url }) =>
    url.includes("/git/hook-runs/") ? end.promise
    : url.endsWith("/git/hooks") ? hooksOf({ enabled: true, run })
    : url.endsWith("/flow") ? flowOf({ ahead: 2, unpushed: 2 })
    : url.includes("/pull") ? answer(pullOf())
    : undefined;
  await show();
  await input(field(), "fix: 만료");
  await vi.waitFor(() => get("[data-hook-run=running]"));
  await vi.waitFor(() => button("푸시"));
  for (const label of ["커밋", "푸시", "원격으로 푸시"]) expect(button(label).disabled, label).toBe(true);
  await act(async () => end.resolve({ hookRun: { ...run, state: "done" }, ...kept(200, { ok: true, commit: "a1b2c3d" }) }));
  await vi.waitFor(() => expect(button("커밋").disabled).toBe(false));
  expect(button("푸시").disabled).toBe(false);
});

it("asks about no hooks where there is no Git", async () => {
  override = ({ url }) => url.endsWith("/git") ? { available: false } : undefined;
  await workspaceGit.reload("w"); // or it would begin with what the test before has read
  await show();
  await act(async () => { await new Promise((done) => setTimeout(done, 20)); });
  expect(calls.filter(({ url }) => url.endsWith("/git/hooks"))).toEqual([]);
});

it("says before a commit which hooks will not run", async () => {
  override = ({ url }) => url.endsWith("/git/hooks") ? hooksOf({ commit: ["pre-commit"] }) : undefined;
  await show();
  await vi.waitFor(() => expect(document.body.textContent).toContain("커밋 Hook(pre-commit)은 실행하지 않습니다."));
  await render(null);
  // There is no commit to make.
  override = ({ url }) => url.endsWith("/git/hooks") ? hooksOf({ commit: ["pre-commit"] }) : url.endsWith("/git") ? { ...status, staged: [] } : undefined;
  workspaceGit.invalidate("w");
  await show();
  expect(document.body.textContent).not.toContain("커밋 Hook");
});

it("refreshes status after stage, unstage or checkout and asks before discarding a file", async () => {
  await show();
  await click(unstaged.path);
  await click("스테이징");
  expect(calls.some(c => c.url.endsWith("diff?path=two.txt&staged=1"))).toBe(true);
  await click("스테이징 해제");
  await click("모두 해제");
  await click("모두 스테이징");
  expect(writes().map(c => c.body)).toEqual([
    { path: "two.txt", action: "stage" }, { path: "one.txt", action: "unstage" }, { action: "unstage" }, { action: "stage" },
  ]);
  const branch = get<HTMLSelectElement>("select");
  await act(async () => { branch.value = "work"; branch.dispatchEvent(new Event("change", { bubbles: true })); });
  expect(writes().at(-1)?.body).toEqual({ branch: "work" });
  await click("변경 되돌리기");
  expect(get('[role="dialog"]').textContent).toContain(unstaged.path);
  expect(calls.some(c => c.url.includes("discard"))).toBe(false);
  await click("되돌리기");
  expect(writes().at(-1)).toMatchObject({ url: "/api/workspaces/w/git/discard", body: { path: "two.txt" } });
  expect(calls.filter(c => c.url.endsWith("/git")).length).toBeGreaterThan(5);
});

it("keeps the stash reference on confirmation and drops the confirmation when changing workspaces", async () => {
  await show();
  await click("스태시 관리");
  await click("현재 변경 저장");
  await click("복원");
  await click("삭제");
  expect(get('[role="dialog"]').textContent).toContain("stash@{0}");
  await click("스태시 삭제");
  expect(writes().filter(c => c.body.action !== "list").map(c => c.body)).toEqual([
    { action: "push", ref: "" }, { action: "pop", ref: "stash@{0}", oid: "a".repeat(40) }, { action: "drop", ref: "stash@{0}", oid: "a".repeat(40) },
  ]);
  await click("삭제");
  await render(<GitPanel workspaceId="next" />);
  expect(document.querySelector('[role="dialog"]')).toBeNull();
});

it("returns to the list on mobile, distinguishes binary content and shows a committed diff", async () => {
  override = ({ url }) => url.includes("/diff?") ? { ...diff("binary"), binary: true } : undefined;
  await show(true);
  await click(staged.path);
  expect(document.body.textContent).toContain("바이너리 변경 사항");
  await click("목록");
  const entry = Array.from(document.querySelectorAll("button")).find(b => b.textContent?.includes(commit.subject));
  await click(entry!);
  expect(document.body.textContent).toContain("committed added");
  expect(writes()).toEqual([]);
});

it("keeps the previous list with a warning after a failed refresh and unlocks remote actions after errors", async () => {
  await show();
  override = () => new Response("처리 실패", { status: 503 });
  await click("원격으로 푸시");
  expect(button("원격 변경 받기 (pull --ff-only)").disabled).toBe(false);
  expect(useToasts.getState().items.at(-1)?.title).toContain("푸시하지 못했습니다");
  await click("새로고침");
  expect(document.body.textContent).toContain("이전 상태일 수 있습니다");
  expect(button(staged.path)).toBeTruthy();
  override = () => undefined;
  await click("원격 변경 받기 (pull --ff-only)");
  expect(writes().map(c => c.body.action)).toEqual(["push", "pull"]);
  expect(document.body.textContent).not.toContain("이전 상태일 수 있습니다");
});

it("does not navigate back to an earlier selection once a stage operation finishes", async () => {
  const done = pending<unknown>();
  override = ({ method, url }) => method === "POST" && url.endsWith("/diff") ? done.promise : undefined;
  await show();
  await click(unstaged.path);
  await click("스테이징");
  await click(staged.path);
  await act(async () => { done.resolve({}); });
  expect(document.body.textContent).toContain("one.txt added");
  expect(calls.filter(c => c.url.includes("/diff?"))).toHaveLength(2);
});

it("keeps the newest generated proposal and clears its draft only after a successful commit", async () => {
  const delayed = pending<unknown>();
  let asks = 0;
  override = ({ url }) => {
    if (url.endsWith("/commit-message")) return ++asks === 1 ? delayed.promise : { message: "두 번째 제안" };
    if (url.endsWith("/commit")) return new Response("실패", { status: 409 });
  };
  await show();
  await click("커밋 메시지 자동 생성");
  await click("커밋 메시지 자동 생성");
  await act(async () => { delayed.resolve({ message: "첫 번째 제안" }); });
  expect(field().value).toBe("두 번째 제안");
  await click("커밋");
  expect(field().value).toBe("두 번째 제안");
  override = () => undefined;
  await click("커밋");
  expect(field().value).toBe("");
});

/** What Git and the flow say before and after `step` was asked for. */
const changing = (step: string, before: [Partial<GitStatus>, ReturnType<typeof flowOf>], after: typeof before) => {
  let now = before;
  override = ({ method, url }) => {
    if (method === "POST" && url.endsWith(step)) {
      now = after;
      return { commit: "abcdef1" };
    }
    if (url.endsWith("/git")) return { ...status, ...now[0] };
    if (url.endsWith("/flow")) return now[1];
  };
};
const nextSteps = () => Array.from(document.querySelectorAll<HTMLElement>("[data-next-step]"), (b) => b.textContent?.trim());

it("leads from a commit to the pull request, with the focus that went with the message", async () => {
  await act(async () => pullsArrived(answer()));
  const open = flowOf({ open: { files: 1 }, changed: { files: 1 } });
  changing("/commit", [{ unstaged: [] }, open], [{ staged: [], unstaged: [] }, flowOf({ changed: { files: 1 }, ahead: 1, unpushed: 1 })]);
  await show();
  await input(field(), "fix: 만료 처리");
  field().focus();
  await click("커밋");
  expect(useToasts.getState().items.at(-1)?.title).toBe("커밋했습니다 (abcdef1)");
  await vi.waitFor(() => expect(document.activeElement?.textContent?.trim()).toBe("PR 만들기"));
  expect(nextSteps()).toEqual(["PR 만들기"]);
  // Folded, the heading has it in the place of the row.
  const heading = get("[data-flow-fold]");
  await click(heading);
  expect(document.querySelector("[data-flow-row]")).toBeNull();
  expect(nextSteps()).toEqual(["PR 만들기"]);
  await click(heading);
  expect(nextSteps()).toEqual(["PR 만들기"]);
});

it("keeps the focus at the files that are left after a commit", async () => {
  const open = flowOf({ open: { files: 2 }, changed: { files: 2 } });
  changing("/commit", [{}, open], [{ staged: [] }, flowOf({ open: { files: 1 }, changed: { files: 2 }, ahead: 1 })]);
  await show();
  await input(field(), "fix: 만료 처리");
  field().focus();
  await click("커밋");
  await vi.waitFor(() => expect(document.activeElement?.textContent).toContain("변경됨 (1)"));
  expect(nextSteps()).toEqual([]);
});

it("pushes the same way from the row and from the bar, once at a time, and asks GitHub what came of it", async () => {
  await act(async () => pullsArrived(answer(pullOf())));
  const gate = pending<unknown>();
  let unpushed = 2;
  override = ({ method, url }) => {
    if (method === "POST" && url.endsWith("/git/remote")) return gate.promise;
    if (url.endsWith("/git")) return { ...status, staged: [], unstaged: [] };
    if (url.endsWith("/flow")) return flowOf({ ahead: 2, unpushed });
    if (url.includes("/pull")) return answer(pullOf({ checks: "running" }));
  };
  await show();
  const row = get('[data-flow-row="PR"]');
  await vi.waitFor(() => expect(row.textContent).toContain("푸시하지 않은 커밋 2개"));
  button("푸시").focus();
  await click("푸시");
  expect(button("푸시하는 중…").disabled).toBe(true);
  expect(button("원격으로 푸시").disabled).toBe(true);
  unpushed = 0;
  calls.length = 0;
  await act(async () => gate.resolve({}));
  await vi.waitFor(() => expect(row.textContent).not.toContain("푸시하지 않은 커밋"));
  expect(calls.map((c) => c.url)).toContain("/api/workspaces/w/pull?fresh=1");
  expect(useToasts.getState().items.at(-1)?.title).toBe("푸시했습니다");
  await vi.waitFor(() => expect(document.activeElement).toBe(row));
});

it("distinguishes a failed stash read from empty, refreshes with status and disables stale operations", async () => {
  let mode = "fail";
  override = ({ url }) => !url.endsWith("/git/stash") ? undefined :
    mode === "fail" ? new Response("offline", { status: 503 }) : mode === "empty" ? { items: [] } : undefined;
  await show();
  await click("스태시 관리");
  expect(get('[role=alert]').textContent).toContain("스태시 목록을 불러오지 못했습니다");
  expect(document.body.textContent).not.toContain("저장된 스태시가 없습니다");
  mode="ready";
  await click("다시 시도");
  expect(button("복원").disabled).toBe(false);
  mode="fail";
  await click("새로고침");
  expect(get('[role=alert]').textContent).toContain("마지막 확인");
  expect(document.body.textContent).toContain("임시");
  expect(button("복원").disabled && button("삭제").disabled).toBe(true);
  await click("삭제");
  expect(writes().filter((c) => c.body.action !== "list")).toHaveLength(0);
  mode="empty";
  await click("다시 시도");
  expect(document.body.textContent).toContain("저장된 스태시가 없습니다.");
});
