// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, session, type Call } from "../../../tests/component-fixture";
import { answer, checkOf, ciOf, flowOf, forgetFlows, pullOf, runOf } from "../../../tests/flow-fixture";
import { workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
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
  answers = daemon(flowOf({ changed: { files: 1 }, ahead: 1 }), pullOf({ checks: "failed", merge: "blocked", runs: [ciOf("passed", "lint"), ciOf("failed", "test")] }));
  await render(<FlowCard workspace="w" session={session.key} />);
  await vi.waitFor(() => expect(row("CI").textContent).toContain("검사 2개 중 1개 실패"));
  expect(row("병합").querySelector("button")).toBeNull();
  await click("test 고치게 하기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "failure", workspace: "w", repository: pullOf({}).repository, number: 12, check: ciOf("failed", "test"), session: session.key });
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
