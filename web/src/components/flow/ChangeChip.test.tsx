// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project, session } from "../../../tests/component-fixture";
import { answer, ciOf, flowOf, forgetFlows, pullOf } from "../../../tests/flow-fixture";
import type { PullUpdate, WorkspaceFlow } from "../../lib/flow";
import { resolveToolsWorkspace } from "../../lib/tools-workspace";
import { useAppStore } from "../../store/app-store";
import { pullsArrived, workspaceFlow } from "../../store/flow";
import { useUI } from "../../store/ui-store";
import { toolsWorkspaceInput } from "../../store/ui/panels";
import { workspaceGit, type GitStatus } from "../../store/workspace-git";
import { ChangeChip } from "./ChangeChip";
import { FlowFold } from "./FlowFold";

let git: GitStatus;
let flow: WorkspaceFlow | undefined;
let pulls: PullUpdate[];
const { render, click, get, calls } = componentFixture(({ url }) => (url.endsWith("/git") ? git : url.endsWith("/flow") ? flow : url === "/api/pulls" ? pulls : undefined));
const chip = () => document.querySelector<HTMLElement>("[data-change-chip]");
const files = (...paths: string[]) => paths.map((path) => ({ path, status: "modified" }));
const read = () => act(() => workspaceGit.reload("w"));

const readFlow = () => act(() => workspaceFlow.reload("w"));

beforeEach(async () => {
  git = { available: true, changes: [] };
  flow = undefined;
  pulls = [];
  workspaceGit.invalidateAll();
  // What the tests before have read.
  await workspaceFlow.reload("w");
  forgetFlows();
});

it("counts each file that is not committed once, and is not there when there is none", async () => {
  await render(<ChangeChip session={session} />);
  expect(chip()).toBeNull();
  git = { available: true, staged: files("a", "b"), unstaged: files("b"), changes: files("a", "b", "b") };
  await read();
  expect(chip()!.textContent).toBe("변경 2");
  expect(chip()!.title).toBe("커밋하지 않은 파일 2개\n변경 도구에서 보기");
  git = { available: true, truncated: true, changes: files(...Array.from({ length: 2000 }, (_, i) => String(i))) };
  await read();
  expect([chip()!.textContent, chip()!.title]).toEqual(["변경 2,000+", "커밋하지 않은 파일 2,000개 이상\n변경 도구에서 보기"]);
  git = { available: false, changes: files("a") };
  await read();
  expect(chip()).toBeNull();
});

it("opens the changes of the folder its session works in, whatever the tools showed before", async () => {
  const two = { ...project, workspaces: [...project.workspaces, { id: "t", host: "h", directory: "/fixture-t", branch: "feat" }] };
  const beside = { ...session, key: "fixture~ses_2", native: "ses_2", workspace: "t" };
  useAppStore.setState((s) => ({ projects: [two], sessionsByKey: { ...s.sessionsByKey, [beside.key]: beside } }));
  useUI.getState().openSession(beside.key);
  useUI.getState().pickToolsWorkspace("p", "w");
  useUI.getState().setRightTab("usage");
  useUI.getState().setRightSidebarOpen(false);
  git = { available: true, changes: files("a") };
  await render(<ChangeChip session={beside} />);
  await click(get("[data-change-chip]"));
  const ui = useUI.getState();
  expect([ui.rightTab, ui.rightSidebarOpen, ui.mobileToolsOpen]).toEqual(["git", true, true]);
  expect(resolveToolsWorkspace(toolsWorkspaceInput(ui)).workspace?.id).toBe("t");
  // The row of names tells of another folder than the session's with a way back; there is none to go.
  expect(ui.toolsScope).toMatchObject({ projectId: "p", workspaceId: "t" });
});

const row = (name: string) => get(`[data-flow-row="${name}"]`);

it("says what comes next, from the files to the merge, and shows the row that has it", async () => {
  git = { available: true, changes: files("a", "b") };
  flow = flowOf({ changed: { files: 2, added: 9 }, open: { files: 2, added: 9, deleted: 1 } });
  await render(<><ChangeChip session={session} /><FlowFold workspace="w" /></>);
  await vi.waitFor(() => expect(chip()!.textContent).toBe("변경 2 +9 −1"));
  expect(chip()!.title).toBe("커밋하지 않은 파일 2개, 9줄 추가, 1줄 삭제\n변경 도구에서 보기");
  await click("변경과 PR");
  expect(document.querySelector("[data-flow-row]")).toBeNull();
  // The list of the files is in the tool itself.
  await click(chip()!);
  expect(document.querySelector("[data-flow-row]")).toBeNull();

  git = { available: true, changes: [] };
  flow = flowOf({ changed: { files: 2, added: 9 }, ahead: 1, unpushed: 1 });
  await read();
  await readFlow();
  expect(chip()!.textContent).toBe("커밋 1");
  await act(async () => pullsArrived(answer()));
  expect(chip()!.textContent).toBe("커밋 1 · PR 만들기");
  await click(chip()!);
  await vi.waitFor(() => expect(document.activeElement).toBe(row("PR")));
  expect(row("PR").dataset.found).toBe("");
  expect(useUI.getState().flowTarget).toBeNull();

  // The pull request does not have the commit yet, so that its checks say nothing about it.
  await act(async () => pullsArrived(answer(pullOf({ checks: "failed", runs: [ciOf("failed"), ciOf("passed")] }))));
  expect(chip()!.textContent).toBe("PR #12 · 커밋 1 · 푸시");
  flow = { ...flow, unpushed: 0 };
  await readFlow();
  expect(chip()!.textContent).toBe("PR #12 · CI 실패");
  expect(chip()!.title).toBe("검사 2개 중 1개 실패\n변경 도구에서 보기");
  await click(chip()!);
  await vi.waitFor(() => expect(document.activeElement).toBe(row("CI")));
  await act(async () => pullsArrived(answer(pullOf({ state: "merged" }))));
  expect(chip()).toBeNull();
});

it("says the same for two sessions in one folder, and reads it once", async () => {
  flow = flowOf({ ahead: 3, login: false });
  const beside = { ...session, key: "fixture~ses_2" };
  calls.length = 0;
  await render(<><ChangeChip session={session} /><ChangeChip session={beside} /></>);
  await vi.waitFor(() => expect(Array.from(document.querySelectorAll("[data-change-chip]"), (el) => el.textContent)).toEqual(["커밋 3", "커밋 3"]));
  expect(calls.filter((c) => c.url.endsWith("/flow"))).toHaveLength(1);
});
