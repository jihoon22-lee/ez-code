// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, session, type Call } from "../../../tests/component-fixture";
import type { CommandRun } from "../../lib/flow";
import { streamBus } from "../../store/app-store";
import { projectCommands, workspaceFlow } from "../../store/flow";
import { progressArrived } from "../../store/progress";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { usePreparation } from "./use-preparation";
import { PrepareStrip } from "./PrepareStrip";

const run = (over: Partial<CommandRun> = {}): CommandRun => ({
  id: "r1", project: "p", workspace: "w", command: "c", kind: "prepare", name: "준비", state: "running", created: 1, started: Date.now() - 8_000, ...over,
});
let prepare: CommandRun | undefined;
let worktree: object | undefined;
let registered: object[];
let step: (call: Call) => unknown;
const { render, get, click, calls, writes } = componentFixture((call) => {
  if (call.method === "POST") return step(call);
  if (call.url === "/api/projects/p/commands") return { version: "v", commands: registered };
  if (call.url === "/api/workspaces/w/flow") return { git: true, checks: [], prepare, worktree };
});
const flowReads = () => calls.filter(({ url }) => url.endsWith("/flow")).length;
const strip = () => document.querySelector("[data-prepare]");
let told: (run: CommandRun) => Promise<void>;

beforeEach(async () => {
  prepare = run();
  worktree = { id: "t", source: "s", status: "ready" };
  registered = [{ id: "c", kind: "prepare", name: "준비", script: "make", minutes: 10 }];
  step = () => new Response(null, { status: 204 });
  projectCommands.invalidateAll();
  workspaceFlow.invalidateAll();
  const heard: Parameters<typeof streamBus.onCommandRun>[0][] = [];
  vi.spyOn(streamBus, "onCommandRun").mockImplementation((fn) => (heard.push(fn), () => {}));
  told = async (now) => {
    prepare = now;
    await act(async () => {
      for (const fn of heard) fn(now);
      await workspaceFlow.reload("w");
    });
  };
});
function Preparation() {
  return <PrepareStrip workspace="w" session={session.key} run={usePreparation("p", "w")} />;
}
const show = () => render(<Preparation />);

it("says what the first message waits for, and stops it", async () => {
  progressArrived(session.key, { state: "waiting", since: 1, queued: 1, wait: { kind: "prepare" } });
  await show();
  expect(get("[role=status]").textContent).toBe("Worktree 준비 명령을 실행하고 있습니다. 끝나면 첫 메시지를 보냅니다. 8초");
  await click("출력 보기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "output", run: "r1" });
  step = () => {
    prepare = run({ state: "cancelled", ended: Date.now() });
    return new Response(null, { status: 204 });
  };
  await click("멈추기");
  expect(writes().at(-1)?.url).toBe("/api/command-runs/r1/stop");
  expect(strip()?.textContent).toContain("Worktree 준비 명령을 멈췄습니다.");
});

it("says why it failed and lets the user try again or go without, and is gone after that", async () => {
  progressArrived(session.key, { state: "failed", since: 1, queued: 1, wait: { kind: "prepare" } });
  prepare = run({ state: "failed", exit: 2, ended: Date.now() });
  await show();
  expect(get("[role=status]").textContent).toBe("Worktree 준비 명령이 실패했습니다. 종료 코드는 2입니다. 첫 메시지는 아직 보내지 않았습니다.");
  step = () => new Response("준비 명령을 찾을 수 없습니다.", { status: 404 });
  await click("다시 실행");
  expect(writes().at(-1)).toMatchObject({ url: "/api/workspaces/w/prepare", body: { action: "again" } });
  expect(useToasts.getState().items[0]).toMatchObject({ kind: "error", detail: "준비 명령을 찾을 수 없습니다." });
  step = () => (prepare = run({ id: "r2", state: "skipped" }));
  await click("건너뛰고 보내기");
  expect(writes().at(-1)?.body).toEqual({ action: "skip" });
  expect(strip()).toBeNull();
});

it("does not read the flow where nothing is prepared, nor once that is settled, until it begins again", async () => {
  registered = [];
  await projectCommands.reload("p");
  await show();
  expect(strip()).toBeNull();
  expect(flowReads()).toBe(0);
  registered = [{ id: "c", kind: "prepare", name: "준비", script: "make", minutes: 10 }];
  prepare = run({ state: "passed" });
  await act(async () => projectCommands.reload("p"));
  expect(strip()).toBeNull();
  expect(flowReads()).toBe(1);
  vi.useFakeTimers();
  workspaceFlow.invalidate("w");
  await act(async () => vi.advanceTimersByTimeAsync(1000));
  expect(flowReads()).toBe(1);
  await told(run({ id: "r2", state: "waiting", started: undefined }));
  expect(strip()?.textContent).toContain("차례를 기다리고 있습니다. 끝나면 메시지를 보낼 수 있습니다.");
});

it("says nothing in a folder ez-code did not make", async () => {
  worktree = undefined;
  prepare = run({ state: "failed" });
  await show();
  expect(strip()).toBeNull();
});
