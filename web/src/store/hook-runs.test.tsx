// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, type Call } from "../../tests/component-fixture";
import { hookRunOf, hooksOf, kept } from "../../tests/hooks-fixture";
import { ApiError } from "../lib/api";
import type { GitHooks, HookRun } from "../lib/wire.gen";
import { connectEventStream, disconnectEventStream } from "./app-store";
import { closeHookRun, gitHooks, overHooks, useHookRun } from "./hook-runs";

let answer: (call: Call) => unknown;
let hooks: GitHooks;
const { render, calls, writes } = componentFixture((call) => {
  const own = answer(call);
  return own !== undefined ? own : call.url.endsWith("/git/hooks") ? hooks : undefined;
});
/** How the run stands at each question, the last answer again for those after it. */
const standing = (...answers: unknown[]) => {
  let asked = 0;
  return ({ url }: Call) => (url.includes("/git/hook-runs/") ? answers[Math.min(asked++, answers.length - 1)] : undefined);
};
const asks = () => calls.filter((c) => c.url.includes("/git/hook-runs/"));
const Shown = () => {
  const run = useHookRun("w");
  return <output>{run && `${run.id} ${run.state} ${run.output}`}</output>;
};
const shown = () => document.querySelector("output")!.textContent;
const later = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const commit = () => overHooks<{ commit?: string }>("w", "git/commit", { message: "fix" });
// Each test has a run of its own, later than the one before: what is put away stays away.
let run = 0;
const id = () => `run-${run}`;
const at = () => run * 1_000_000;
const runOf = (state: HookRun["state"], over: Partial<HookRun> = {}) => hookRunOf(state, { id: id(), started: at(), ...over });
/** For what the Daemon tells by itself. */
const listening = () => {
  let stream!: EventTarget;
  vi.stubGlobal("EventSource", class extends EventTarget {
    readyState = 1;
    constructor() {
      super();
      stream = this;
    }
    close() {}
  });
  connectEventStream([]);
  return async (type: string, data: unknown) => {
    await act(async () => void stream.dispatchEvent(new MessageEvent(type, { data: JSON.stringify(data) })));
    await later(200);
  };
};

beforeEach(async () => {
  run += 1;
  vi.useFakeTimers({ now: at() });
  hooks = hooksOf();
  answer = () => undefined;
  await gitHooks.reload("w");
  calls.length = 0;
});
afterEach(disconnectEventStream);

it("hands on the answer of a commit that ran no hooks, or was through at once", async () => {
  answer = ({ url }) => (url.endsWith("/git/commit") ? { ok: true, commit: "a1b2c3d" } : undefined);
  await render(<Shown />);
  await expect(commit()).resolves.toMatchObject({ commit: "a1b2c3d" });
  expect(writes()).toMatchObject([{ url: "/api/workspaces/w/git/commit", body: { message: "fix", follow: true } }]);
  answer = ({ url }) => (url.endsWith("/git/commit") ? { ok: true, commit: "b2", hookRun: runOf("done", { output: "3 files left unchanged\n" }) } : undefined);
  await act(async () => void (await commit()));
  expect(shown()).toBe(`${id()} done 3 files left unchanged\n`);
  expect(asks()).toEqual([]);
});

it("asks until there is an answer, shows meanwhile what is printed, and hands on that answer as if it had come at once", async () => {
  const going = (output: string) => ({ hookRun: runOf("running", { output }) });
  const begun = ({ url }: Call) => (url.endsWith("/git/commit") ? Response.json(going(""), { status: 202 }) : undefined);
  const stands = standing(going("lint…\n"), { ...going("lint…\nok\n"), ...kept(200, { ok: true, commit: "a1b2c3d" }), hookRun: runOf("done", { output: "" }) });
  answer = (call) => begun(call) ?? stands(call);
  await render(<Shown />);
  let came: unknown;
  await act(async () => void commit().then((value) => (came = value)));
  expect(shown()).toBe(`${id()} running `);
  await later(600);
  expect(shown()).toBe(`${id()} running lint…\n`);
  expect(came).toBeUndefined();
  await later(600);
  expect(came).toEqual({ ok: true, commit: "a1b2c3d" });
  // It printed nothing, and there is nothing to see of it.
  expect(shown()).toBe("");
  expect(asks()).toHaveLength(2);
});

it("throws a refusal that came later as one that comes at once, and keeps what a hook that failed had printed", async () => {
  const failed = runOf("failed", { output: "1 test failed\n", message: "커밋하지 못했습니다. 출력을 확인하세요." });
  const begun = ({ url }: Call) => (url.endsWith("/git/commit") ? Response.json({ hookRun: runOf("running") }, { status: 202 }) : undefined);
  const stands = standing({ hookRun: failed, ...kept(409, { message: failed.message, hookRun: failed }, "hook-failed") });
  answer = (call) => begun(call) ?? stands(call);
  await render(<Shown />);
  let why: unknown;
  await act(async () => void commit().catch((err: unknown) => (why = err)));
  await later(600);
  expect(why).toBeInstanceOf(ApiError);
  expect(why).toMatchObject({ status: 409, code: "hook-failed", message: failed.message });
  expect(shown()).toBe(`${id()} failed 1 test failed\n`);
  // One that fails within the moment the request waits is a refusal at once.
  await act(async () => closeHookRun(failed));
  expect(shown()).toBe("");
  const next = { ...failed, id: `${id()}-again`, started: failed.started + 1 };
  answer = ({ url }) => (url.endsWith("/git/commit") ? Response.json({ message: next.message, hookRun: next }, { status: 409, headers: { "Ez-Error": "hook-failed" } }) : undefined);
  await act(async () => void (await commit().catch(() => {})));
  expect(shown()).toBe(`${next.id} failed 1 test failed\n`);
});

it("minds no trouble on the way, and says so when the Daemon does not know the run any more", async () => {
  const begun = ({ url }: Call) => (url.endsWith("/git/commit") ? Response.json({ hookRun: runOf("running") }, { status: 202 }) : undefined);
  const gone = () => new Response("이 실행이 어떻게 끝났는지 알 수 없습니다.", { status: 410 });
  let asked = 0;
  answer = (call) => {
    if (!call.url.includes("/git/hook-runs/")) return begun(call);
    asked += 1;
    if (asked === 1) return new Response("Daemon에 연결할 수 없습니다.", { status: 502 });
    if (asked === 2) throw new TypeError("connection lost");
    return gone();
  };
  await render(<Shown />);
  let why: unknown;
  await act(async () => void commit().catch((err: unknown) => (why = err)));
  await later(7_400);
  expect(asked).toBe(2);
  expect(why).toBeUndefined();
  expect(shown()).toBe(`${id()} running `);
  await later(1_000);
  expect(why).toMatchObject({ status: 410 });
  expect(shown()).toBe("");
});

it("finds the run again when the answer to the request was lost, but takes none for it that had begun before", async () => {
  const lost = ({ url }: Call) => {
    if (url.endsWith("/git/commit")) throw new TypeError("connection lost");
  };
  hooks = hooksOf({ enabled: true, run: runOf("running", { started: at() + 500 }) });
  const stands = standing({ hookRun: runOf("done", { output: "" }), ...kept(200, { ok: true, commit: "a1b2c3d" }) });
  answer = (call) => lost(call) ?? stands(call);
  let came: unknown;
  await act(async () => void commit().then((value) => (came = value)));
  await later(600);
  expect(came).toMatchObject({ commit: "a1b2c3d" });
  // Nothing goes on: whether it was made is not known.
  hooks = hooksOf({ enabled: true });
  await expect(act(commit)).rejects.toMatchObject({ status: 0 });
  hooks = hooksOf({ enabled: true, run: hookRunOf("running", { id: `${id()}-old`, started: at() - 100_000 }) });
  await expect(act(commit)).rejects.toMatchObject({ status: 0 });
  hooks = hooksOf();
  await act(async () => void (await gitHooks.reload("w")));
});

it("follows one that another page began, or this one before it was loaded anew, and asks once for everybody", async () => {
  hooks = hooksOf({ enabled: true, run: runOf("running", { output: "lint…\n" }) });
  const end = pending<unknown>();
  answer = ({ url }) => (url.includes("/git/hook-runs/") ? end.promise : undefined);
  await gitHooks.reload("w");
  await render(
    <>
      <Shown />
      <Shown />
    </>,
  );
  expect(shown()).toBe(`${id()} running lint…\n`);
  await later(600);
  expect(asks()).toHaveLength(1);
  const failed = runOf("failed", { output: "lint failed\n", message: "커밋하지 못했습니다." });
  await act(async () => end.resolve({ hookRun: failed, ...kept(409, { message: failed.message, hookRun: failed }, "hook-failed") }));
  expect(shown()).toBe(`${id()} failed lint failed\n`);
});

it("shows one that failed until it is put away or a later one went through", async () => {
  const tell = listening();
  const changed = () => tell("workspace-changed", { workspace: "w", kinds: ["git"] });
  const failed = runOf("failed", { output: "lint failed\n" });
  hooks = hooksOf({ enabled: true, run: failed });
  await gitHooks.reload("w");
  await render(<Shown />);
  expect(shown()).toBe(`${id()} failed lint failed\n`);
  await act(async () => closeHookRun(failed));
  expect(shown()).toBe("");
  const next = { ...failed, id: `${id()}-next`, started: failed.started + 1 };
  hooks = hooksOf({ enabled: true, run: next });
  await changed();
  expect(shown()).toBe(`${next.id} failed lint failed\n`);
  // On another device it went through since.
  hooks = hooksOf({ enabled: true });
  await changed();
  expect(shown()).toBe("");
});

it("keeps one that failed here as long as it is the last there was, and asks again after a break in the connection", async () => {
  const tell = listening();
  const failed = runOf("failed", { output: "lint failed\n", message: "커밋하지 못했습니다." });
  answer = ({ url }) => (url.endsWith("/git/commit") ? Response.json({ message: failed.message, hookRun: failed }, { status: 409, headers: { "Ez-Error": "hook-failed" } }) : undefined);
  hooks = hooksOf({ enabled: true, run: failed });
  await render(<Shown />);
  await act(async () => void (await commit().catch(() => {})));
  await tell("workspace-changed", { workspace: "w", kinds: ["git"] });
  expect(shown()).toBe(`${id()} failed lint failed\n`);
  // What went through on another device meanwhile was told while nobody here listened.
  hooks = hooksOf({ enabled: true });
  await tell("resync", null);
  expect(shown()).toBe("");
});
