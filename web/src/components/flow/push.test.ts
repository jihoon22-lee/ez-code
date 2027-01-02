// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, type Call } from "../../../tests/component-fixture";
import { flowOf, forgetFlows } from "../../../tests/flow-fixture";
import { ApiError } from "../../lib/api";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { gitOperations } from "../tools/git-panel-state";
import { reportGitFailure } from "./git-failure";
import { pushCommits } from "./push";

let push: (call: Call) => unknown;
const { writes } = componentFixture((call) => {
  if (call.url.endsWith("/git/remote")) return push(call);
  if (call.url.endsWith("/flow")) return flowOf({ login: false });
  return call.url.endsWith("/git") ? { available: true, branch: "main" } : undefined;
});
const hook = () => Response.json({ error: "저장소에 pre-push Hook이 있어 푸시하지 않았습니다." }, { status: 409, headers: { "Ez-Error": "push-hook" } });
const question = () => useUI.getState().hooksQuestion;
const said = () => useToasts.getState().items;
const bodies = () => writes().map((c) => c.body);

beforeEach(() => {
  forgetFlows();
  useUI.getState().askHooks(null);
});

it("asks nothing where there is no hook, or where it is to run", async () => {
  push = () => ({ ok: true, output: "" });
  await pushCommits("w");
  expect(bodies()).toEqual([{ action: "push", follow: true }]);
  expect(said()).toMatchObject([{ kind: "success", title: "푸시했습니다" }]);
  expect(question()).toBeNull();
});

it("has the user say how a push with a hook goes on, and holds other pushes until then", async () => {
  push = ({ body }) => (body.skipHooks ? { ok: true } : hook());
  const skipped = pushCommits("w");
  await vi.waitFor(() => expect(question()).toMatchObject({ project: "p", push: { workspace: "w" } }));
  expect(gitOperations.get("w").remote).toBe("push");
  expect(said()).toEqual([]);
  question()!.push!.go("skip");
  await skipped;
  expect(bodies()).toEqual([{ action: "push", follow: true }, { action: "push", follow: true, skipHooks: true }]);
  expect(said()).toMatchObject([{ kind: "success", title: "푸시했습니다" }]);
  expect(gitOperations.get("w").remote).toBe("");
});

it("sends it once more as it was when the hooks were turned on", async () => {
  let on = false;
  push = () => (on ? { ok: true } : hook());
  const pushed = pushCommits("w");
  await vi.waitFor(() => expect(question()).not.toBeNull());
  on = true;
  question()!.push!.go("on");
  await pushed;
  expect(bodies()).toEqual([{ action: "push", follow: true }, { action: "push", follow: true }]);
  expect(said()).toMatchObject([{ kind: "success", title: "푸시했습니다" }]);
});

it("pushes nothing and reports nothing when the user would rather not", async () => {
  push = hook;
  const pushed = pushCommits("w");
  await vi.waitFor(() => expect(question()).not.toBeNull());
  useUI.getState().askHooks(null);
  await pushed;
  expect(bodies()).toHaveLength(1);
  expect(said()).toEqual([]);
  expect(gitOperations.get("w").remote).toBe("");
});

it("hands on the refusal of a push in a Project nobody can ask about", async () => {
  push = hook;
  useAppStore.setState({ projects: [] });
  await pushCommits("w");
  expect(question()).toBeNull();
  expect(said()).toMatchObject([{ kind: "error", title: "푸시하지 못했습니다", detail: "저장소에 pre-push Hook이 있어 푸시하지 않았습니다." }]);
});

it("says where the output of a hook is that failed out of sight, and only that one was stopped", () => {
  const ended = (code: string, message: string) => new ApiError(409, message, undefined, code);
  reportGitFailure("w", "커밋 실패", ended("hook-stopped", "커밋을 중지했습니다."));
  expect(said()).toMatchObject([{ kind: "info", title: "커밋을 중지했습니다." }]);
  reportGitFailure("w", "커밋 실패", ended("hook-failed", "커밋하지 못했습니다. 출력을 확인하세요."));
  const failed = said().at(-1)!;
  expect(failed).toMatchObject({ kind: "error", title: "커밋 실패", detail: "커밋하지 못했습니다. 출력을 확인하세요.", action: { label: "출력 보기" } });
  failed.action!.run();
  expect(useUI.getState()).toMatchObject({ rightTab: "git", rightSidebarOpen: true, toolsScope: { projectId: "p", workspaceId: "w" } });
  reportGitFailure("w", "커밋 실패", ended("git-busy", "이 작업 경로에서 커밋이나 푸시가 Git Hook을 실행하고 있습니다."));
  expect(said().at(-1)).toMatchObject({ kind: "error", title: "커밋 실패", detail: "이 작업 경로에서 커밋이나 푸시가 Git Hook을 실행하고 있습니다." });
  expect(said().at(-1)!.action).toBeUndefined();
});
