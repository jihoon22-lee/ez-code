// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, session, type Call } from "../../../tests/component-fixture";
import { answer, checkOf, ciOf, flowOf, forgetFlows, pullOf, runOf } from "../../../tests/flow-fixture";
import { workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { failureSent } from "./failed-check";
import { FlowCard } from "./FlowCard";

let answers: (call: Call) => unknown;
const { render, get, button, click, calls, writes } = componentFixture((call) => answers(call));
const asked = () => calls.filter((c) => c.url.startsWith("/api/workspaces/w/pull")).map((c) => c.url);
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-flow-row]"), (r) => r.dataset.flowRow);
const row = (name: string) => get(`[data-flow-row="${name}"]`);

/** The Daemon with this flow and this answer of GitHub. */
const daemon =
  (flow: ReturnType<typeof flowOf>, pull?: Parameters<typeof answer>[0]) =>
  ({ url }: Call) =>
    url === "/api/pulls" ? [] : url.endsWith("/flow") ? flow : url.includes("/pull") ? answer(pull) : undefined;

beforeEach(forgetFlows);

it("asks GitHub once when it opens, and freshly when the user wants to know", async () => {
  answers = daemon(flowOf({ changed: { files: 3, added: 42, deleted: 7 }, ahead: 2 }), pullOf({ checks: "passed", runs: [ciOf("passed")] }));
  await render(<FlowCard workspace="w" />);
  await vi.waitFor(() => expect(rows()).toEqual(["변경", "검사", "PR", "CI", "병합"]));
  expect(row("변경").textContent).toContain("파일 3개+42 −7, 커밋 2개");
  expect(asked()).toEqual(["/api/workspaces/w/pull"]);
  await click("GitHub에서 새로고침");
  expect(asked().at(-1)).toBe("/api/workspaces/w/pull?fresh=1");
});

it("leads to the review of the work, and of what of it is not committed", async () => {
  answers = daemon(flowOf({ changed: { files: 3 }, open: { files: 1 }, ahead: 2 }));
  await render(<FlowCard workspace="w" session={session.key} />);
  await vi.waitFor(() => expect(row("변경").textContent).toContain("파일 3개, 커밋 2개"));
  const review = { kind: "review", workspace: "w", session: session.key };
  await click(row("변경").querySelector("button")!);
  expect(useUI.getState().flowDialog).toEqual({ ...review, since: "open" });
  await click("검토");
  expect(useUI.getState().flowDialog).toEqual(review);
});

it("leads from a failed CI check to the session, and offers no merge that GitHub refuses", async () => {
  const pull = pullOf({ checks: "failed", merge: "blocked", runs: [ciOf("passed", "lint"), ciOf("failed", "test")] });
  answers = daemon(flowOf({ changed: { files: 1 }, ahead: 1 }), pull);
  await render(<FlowCard workspace="w" session={session.key} />);
  await vi.waitFor(() => expect(row("CI").textContent).toContain("검사 2개 중 1개 실패"));
  expect(row("병합").querySelector("button")).toBeNull();
  await click("test 고치게 하기");
  const failed = { pull, check: ciOf("failed", "test") };
  expect(useUI.getState().flowDialog).toEqual({ kind: "failure", workspace: "w", failed, session: session.key });
  await act(async () => failureSent(failed));
  expect(row("CI").textContent).toContain("세션에 보냈습니다.");
  button("test 다시 보내기");
});

it("has a failed check of the app put right, and never beside the automatic retry", async () => {
  const failed = (name: string, over: Parameters<typeof checkOf>[1] = {}) => checkOf(name, { run: runOf("failed", { id: `run-${name}`, name, exit: 1, ended: 1 }), ...over });
  let flow = flowOf({
    checks: [
      failed("시험"),
      failed("린트", { retry: { state: "sent", try: 1, of: 3 } }),
      checkOf("빌드", { run: runOf("timeout", { id: "run-빌드", name: "빌드" }) }),
      // It could not be started, which is nothing the session has done.
      checkOf("형식", { run: runOf("failed", { id: "run-형식", name: "형식" }) }),
      checkOf("문서", { run: runOf("passed") }),
    ],
  });
  answers = (call) => daemon(flow)(call);
  await act(() => workspaceFlow.reload("w"));
  await render(<FlowCard workspace="w" session={session.key} />);
  const offers = () => Array.from(row("검사").querySelectorAll("button"), (b) => b.getAttribute("aria-label") ?? "").filter((label) => /(고치게 하기|다시 보내기)$/.test(label));
  expect(offers()).toEqual(["시험 고치게 하기", "빌드 고치게 하기"]);
  expect(row("검사").textContent).toContain("맡은 세션에 돌려보냈습니다 (3번 중 1번째).");
  await click("시험 고치게 하기");
  const { run } = flow.checks[0];
  expect(useUI.getState().flowDialog).toEqual({ kind: "failure", workspace: "w", failed: { run }, session: session.key });
  await act(async () => failureSent({ run: run! }));
  expect(offers()).toEqual(["시험 다시 보내기", "빌드 고치게 하기"]);
  expect(row("검사").textContent).toContain("세션에 보냈습니다.");
  // The next time it fails is another failure, which the retry takes.
  flow = flowOf({ checks: [checkOf("시험", { run: { ...run!, id: "next" }, retry: { state: "checking", try: 2, of: 3 } })] });
  await act(() => workspaceFlow.reload("w"));
  expect(offers()).toEqual([]);
  expect(row("검사").textContent).toContain("검사가 모두 끝나면 맡은 세션에 돌려보냅니다 (3번 중 2번째).");
  expect(row("검사").textContent).not.toContain("세션에 보냈습니다.");
});

it("asks GitHub nothing before the user connects the Project", async () => {
  answers = daemon(flowOf({ login: false, changed: { files: 1 }, ahead: 1 }));
  await workspaceFlow.reload("w"); // or it would begin with what the test before has read
  await render(<FlowCard workspace="w" />);
  await vi.waitFor(() => expect(row("PR").textContent).toContain("GitHub 연결이 꺼져 있습니다."));
  expect(asked()).toEqual([]);
  await click("연결 켜기");
  expect(writes()).toMatchObject([{ url: "/api/projects/p", method: "PATCH", body: { githubLogin: true } }]);
});

it("reads the state again after a check whose answer got lost", async () => {
  let flow = flowOf({ checks: [checkOf("시험")] });
  answers = (call) => {
    if (!call.url.endsWith("/run")) return daemon(flow)(call);
    flow = flowOf({ checks: [checkOf("시험", { run: runOf("running", { started: Date.now() }) })] });
    throw new TypeError("connection lost");
  };
  await render(<FlowCard workspace="w" />);
  await vi.waitFor(() => button("시험 실행"));
  await click("시험 실행");
  await vi.waitFor(() => expect(row("검사").textContent).toContain("1개 실행 중"));
  expect(document.querySelector('[aria-label="시험 실행"]')).toBeNull();
});

it("says why there is nothing to show, with the way to try again", async () => {
  let fails = true;
  answers = (call) => (fails && call.url.endsWith("/flow") ? Response.json({ error: "등록하지 않은 작업 경로입니다." }, { status: 404 }) : daemon(flowOf())(call));
  await render(<FlowCard workspace="w" />);
  await vi.waitFor(() => expect(document.body.textContent).toContain("등록하지 않은 작업 경로입니다."));
  fails = false;
  await act(async () => button("다시 시도").click());
  await vi.waitFor(() => expect(rows()).toContain("변경"));
});
