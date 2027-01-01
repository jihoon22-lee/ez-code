// @vitest-environment happy-dom
import { act, StrictMode } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, session, type Call } from "../../../tests/component-fixture";
import { checkOf, flowOf, forgetFlows } from "../../../tests/flow-fixture";
import type { CommandOutput, CommandRun } from "../../lib/flow";
import { workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { FlowDialogs } from "./FlowDialogs";

const run = (over: Partial<CommandRun> = {}): CommandRun => ({
  id: "r1", project: "p", workspace: "w", command: "c1", kind: "check", name: "단위 시험", state: "running", created: 1, started: Date.now() - 8_000, ...over,
});
const ended = (over: Partial<CommandRun> = {}) => run({ state: "failed", exit: 2, started: 1000, ended: 13_000, ...over });
let answer: (call: Call) => unknown;
let flow = flowOf();
const { render, get, click, calls, writes } = componentFixture((call) => (call.url.endsWith("/flow") ? flow : answer(call)));
const reads = () => calls.filter(({ method, url }) => method === "GET" && url === "/api/command-runs/r1").length;
const later = (ms: number) => act(async () => vi.advanceTimersByTimeAsync(ms));
const open = async (id = "r1", from?: string) => {
  useUI.setState({ flowDialog: { kind: "output", run: id, session: from } });
  await render(<FlowDialogs />);
};
const dialog = () => get("[role=dialog]").textContent!;
const said = (out: Partial<CommandOutput> & { run: CommandRun }): CommandOutput => ({ output: "", ...out });

beforeEach(() => {
  vi.useFakeTimers({ now: 1_800_000_000_000 });
  forgetFlows();
  flow = flowOf();
});

it("reads the output again while the run goes on, and no more after its end", async () => {
  answer = () => said({ run: run(), output: "하나" });
  await open();
  expect(dialog()).toContain("실행 중8초");
  answer = () => new Response("안 됨", { status: 503 });
  await later(1500);
  // What was read stays, with the reason why it may be old.
  expect(get("pre").textContent).toBe("하나");
  expect(get("[role=alert]").textContent).toBe("안 됨");
  answer = () => said({ run: ended(), output: "하나\n둘", cut: true });
  await later(1500);
  expect(reads()).toBe(3);
  expect(dialog()).toContain("실패12초 걸림");
  expect(dialog()).toContain("종료 코드는 2입니다.");
  expect(dialog()).toContain("앞부분은 생략했습니다.");
  expect(document.querySelector("[role=alert]")).toBeNull();
  await later(60_000);
  expect(reads()).toBe(3);
});

it("still reads when its effects are started a second time", async () => {
  answer = () => said({ run: ended(), output: "하나" });
  useUI.setState({ flowDialog: { kind: "output", run: "r1" } });
  await render(<StrictMode><FlowDialogs /></StrictMode>);
  expect(get("pre").textContent).toBe("하나");
});

it("shows the output as it is, and follows its end until the user scrolls up", async () => {
  let output = "<b>굵게</b> [링크](https://example.com)";
  answer = () => said({ run: run(), output });
  await open();
  const box = get("pre");
  expect(box.children).toHaveLength(0);
  expect(box.textContent).toBe(output);
  Object.defineProperties(box, { scrollHeight: { get: () => 100 * output.split("\n").length }, clientHeight: { value: 100 } });
  output += "\n둘\n셋";
  await later(1500);
  expect(box.scrollTop).toBe(300);
  await act(async () => {
    box.scrollTop = 50;
    box.dispatchEvent(new Event("scroll"));
  });
  output += "\n넷";
  await later(1500);
  expect(box.scrollTop).toBe(50);
});

it("stops a run, and goes on to the next one when it is run again", async () => {
  let now = run();
  answer = ({ method, url }) => {
    if (method === "GET") return said({ run: url.endsWith("r2") ? run({ id: "r2" }) : now });
    if (url.endsWith("/stop")) now = ended({ state: "cancelled", exit: 0 });
    return url.endsWith("/run") ? run({ id: "r2" }) : new Response(null, { status: 204 });
  };
  await open("r1", session.key);
  expect(dialog()).toContain("아직 출력이 없습니다.");
  await click("멈추기");
  expect(dialog()).toContain("멈춤12초 걸림");
  await click("다시 실행");
  expect(writes().map(({ url }) => url)).toEqual(["/api/command-runs/r1/stop", "/api/workspaces/w/commands/c1/run"]);
  expect(useUI.getState().flowDialog).toEqual({ kind: "output", run: "r2", session: session.key });
  expect(dialog()).toContain("실행 중");
});

it("prepares the Worktree again for a preparation, and says why that is refused", async () => {
  answer = ({ method }) => (method === "GET" ? said({ run: ended({ kind: "prepare" }) }) : new Response("준비 명령이 없습니다.", { status: 404 }));
  await open();
  await click("다시 실행");
  expect(writes()[0]).toMatchObject({ url: "/api/workspaces/w/prepare", body: { action: "again" } });
  expect(get("[role=alert]").textContent).toBe("준비 명령이 없습니다.");
});

it("says that a run is gone, and offers to read again only after another failure", async () => {
  answer = () => new Response("찾을 수 없습니다.", { status: 404 });
  await open();
  expect(get("[role=alert]").textContent).toContain("출력은 남아 있지 않습니다");
  expect(dialog()).not.toContain("다시 시도");
  answer = () => new Response("안 됨", { status: 503 });
  await open("r3");
  answer = () => said({ run: ended({ workspace: "gone" }), output: "ok" });
  await click("다시 시도");
  expect(get("pre").textContent).toBe("ok");
  // Its Workspace is not registered any more: there is nowhere to run it.
  expect(dialog()).not.toContain("다시 실행");
});

it("has the last failure of a check put right, unless the automatic retry sees to it", async () => {
  const now = async (...checks: ReturnType<typeof checkOf>[]) => {
    flow = flowOf({ checks });
    await act(() => workspaceFlow.reload("w"));
  };
  answer = () => said({ run: ended(), output: "FAIL" });
  await now(checkOf("단위 시험", { run: run() }));
  await open("r1", session.key);
  // Read while it ran: what becomes of it is not known.
  expect(dialog()).not.toContain("고치게 하기");
  await now(checkOf("단위 시험", { run: ended(), retry: { state: "sent", try: 1, of: 3 } }));
  expect(dialog()).toContain("맡은 세션에 돌려보냈습니다 (3번 중 1번째).");
  expect(dialog()).not.toContain("고치게 하기");
  await now(checkOf("단위 시험", { run: ended({ id: "r2" }) }));
  expect(dialog()).not.toContain("고치게 하기");
  await now(checkOf("단위 시험", { run: ended() }));
  await click("단위 시험 고치게 하기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "failure", workspace: "w", failed: { run: ended() }, session: session.key });
});

it("offers that for no preparation", async () => {
  answer = () => said({ run: ended({ kind: "prepare" }), output: "FAIL" });
  await open();
  expect(get("pre").textContent).toBe("FAIL");
  expect(calls.some(({ url }) => url.endsWith("/flow"))).toBe(false);
  expect(dialog()).not.toContain("고치게 하기");
});
