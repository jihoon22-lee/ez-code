// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, session, type Call } from "../../../tests/component-fixture";
import { hookRunOf, hooksOf } from "../../../tests/hooks-fixture";
import type { GitHooks, HookRun } from "../../lib/wire.gen";
import { useAppStore } from "../../store/app-store";
import { closeHookRun, gitHooks, overHooks } from "../../store/hook-runs";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { HookRunBox, SkippedHooks } from "./HookRunBox";

let hooks: GitHooks | Response;
let stop: (call: Call) => unknown;
const { render, get, button, click, writes } = componentFixture((call) => {
  if (call.url.endsWith("/git/hooks")) return hooks instanceof Response ? hooks.clone() : hooks;
  if (call.url.endsWith("/stop")) return stop(call);
  if (call.url.endsWith("/git/commit")) return { ok: true, hookRun: runOf("done", { output: "3 files left unchanged\n" }) };
  // Nobody here waits for the end.
  return call.url.includes("/git/hook-runs/") ? new Promise(() => {}) : undefined;
});
const box = () => document.querySelector<HTMLElement>("[data-hook-run]");
const status = () => get("[data-hook-run] [role=status]").textContent;
// Each test has a run of its own, later than the one before: what is put away stays away.
let n = 0;
const id = () => `box-${n}`;
const at = () => n * 1_000_000;
const runOf = (state: HookRun["state"], over: Partial<HookRun> = {}) => hookRunOf(state, { id: id(), started: at(), ...over });
const show = async (found: GitHooks | Response) => {
  hooks = found;
  await act(async () => void (await gitHooks.reload("w")));
  await render(<HookRunBox workspace="w" session={session.key} />);
};

beforeEach(() => {
  n += 1;
  stop = () => new Response(null, { status: 204 });
  vi.useFakeTimers({ now: at() + 65_000 });
});
afterEach(() => [id(), `${id()}-b`].forEach((each) => closeHookRun({ id: each })));

it("shows what runs, for how long and what it prints, and stops it once", async () => {
  await show(hooksOf({ run: runOf("running", { output: "lint…\n" }) }));
  expect(status()).toBe("커밋하면서 Hook을 실행하는 중");
  expect(box()!.textContent).toContain("1분 5초");
  // The time runs on without being read out each second.
  expect(get("[role=status]").textContent).not.toContain("초");
  expect(get("[role=region][aria-label=출력]").textContent).toBe("lint…\n");
  const sent = pending<unknown>();
  stop = () => sent.promise;
  await click("중지");
  expect(button("중지하는 중…").disabled).toBe(true);
  expect(writes()).toMatchObject([{ url: `/api/workspaces/w/git/hook-runs/${id()}/stop` }]);
  await act(async () => sent.resolve(new Response("중지하지 못했습니다.", { status: 503 })));
  expect(useToasts.getState().items).toMatchObject([{ kind: "error", title: "중지하지 못했습니다" }]);
  expect(button("중지").disabled).toBe(false);
});

it("names each step, and stops nothing GitHub was asked for", async () => {
  await show(hooksOf({ run: runOf("running", { kind: "pull", step: "push" }) }));
  expect(status()).toBe("푸시하면서 Hook을 실행하는 중");
  button("중지");
  expect(document.querySelector("[role=region]")).toBeNull();
  await show(hooksOf({ run: runOf("running", { id: `${id()}-b`, started: at() + 1, kind: "pull", step: "github" }) }));
  expect(status()).toBe("GitHub에 PR을 만드는 중");
  expect(box()!.querySelector("button")).toBeNull();
});

it("says why it failed, with the output, and has a session mend it", async () => {
  const run = runOf("failed", { step: "push", kind: "push", ended: at() + 5_000, output: "1 test failed\n", cut: true, message: "푸시하지 못했습니다. 출력을 확인하세요." });
  await show(hooksOf({ enabled: true, run }));
  expect(status()).toBe("푸시하지 못했습니다. 출력을 확인하세요.");
  expect(box()!.textContent).toContain("1분 전");
  expect(box()!.textContent).toContain("앞부분은 생략했습니다.");
  await click("푸시 Hook 고치게 하기");
  expect(useUI.getState().flowDialog).toMatchObject({ kind: "failure", workspace: "w", session: session.key, failed: { hook: { id: id(), step: "push" } } });
  await click("Hook 출력 닫기");
  expect(box()).toBeNull();
});

it("keeps what was printed by one that went through for whoever wants to see it", async () => {
  await show(hooksOf({ enabled: true }));
  await act(async () => void (await overHooks("w", "git/commit", { message: "fix" })));
  expect(button("Hook 출력").getAttribute("aria-expanded")).toBe("false");
  expect(box()!.textContent).not.toContain("unchanged");
  await click("Hook 출력");
  expect(get("[role=region][aria-label=출력]").textContent).toBe("3 files left unchanged\n");
  await click("Hook 출력 닫기");
  expect(box()).toBeNull();
});

it("comes into view in a long form when hooks begin and when they end", async () => {
  const seen: unknown[] = [];
  const scroll = vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element) {
    seen.push((this as HTMLElement).dataset.hookRun);
  });
  const next = (found: GitHooks) => {
    hooks = found;
    return act(async () => void (await gitHooks.reload("w")));
  };
  await next(hooksOf({ run: runOf("running") }));
  await render(<HookRunBox workspace="w" reveal />);
  // What it prints does not move the page under the reader.
  await next(hooksOf({ run: runOf("running", { output: "lint…\n" }) }));
  expect(seen).toEqual(["running"]);
  await next(hooksOf({ run: runOf("failed", { id: `${id()}-b`, started: at() + 1, ended: at() + 5_000, message: "커밋하지 못했습니다. 출력을 확인하세요." }) }));
  expect(seen).toEqual(["running", "failed"]);
  await render(<HookRunBox key="other" workspace="w" />);
  expect(seen).toHaveLength(2);
  scroll.mockRestore();
});

it("says nothing of hooks that do not run or were stopped", async () => {
  await show(hooksOf({ commit: ["pre-commit"] }));
  expect(box()).toBeNull();
  await show(hooksOf({ run: runOf("stopped") }));
  expect(box()).toBeNull();
});

it("says before a commit which hooks will not run, and where to change that", async () => {
  const before = async (found: GitHooks | Response, gitHooksOn?: boolean) => {
    hooks = found;
    useAppStore.setState({ projects: [{ ...project, gitHooks: gitHooksOn }] });
    await act(async () => void (await gitHooks.reload("w")));
    await render(
      <div id="notice">
        <SkippedHooks workspace="w" />
      </div>,
    );
    return get("#notice").textContent;
  };
  expect(await before(hooksOf())).toBe("");
  expect(await before(hooksOf({ push: ["pre-push"] }))).toBe("");
  expect(await before(hooksOf({ commit: ["pre-commit", "commit-msg"] }), true)).toBe("");
  expect(await before(hooksOf({ commit: ["pre-commit", "commit-msg"] }))).toBe("커밋 Hook(pre-commit, commit-msg)은 실행하지 않습니다.Hook 켜기");
  await click("Hook 켜기");
  expect(useUI.getState().hooksQuestion).toEqual({ project: project.id });
});

it("says that it does not know which hooks there are", async () => {
  hooks = new Response("Git 설정을 읽지 못했습니다.", { status: 503 });
  await render(<SkippedHooks workspace="elsewhere" />);
  // Of a Workspace nobody knows nothing is said.
  expect(document.body.textContent).toBe("");
  useAppStore.setState({ projects: [{ ...project, workspaces: [{ id: "unread", host: "h", directory: "/fixture", branch: "main" }] }] });
  await render(<SkippedHooks workspace="unread" />);
  await vi.waitFor(() => expect(document.body.textContent).toContain("저장소의 Git Hook을 확인하지 못했습니다. 있어도 실행하지 않습니다."));
  button("Hook 켜기");
});
