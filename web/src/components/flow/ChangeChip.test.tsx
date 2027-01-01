// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, project, session } from "../../../tests/component-fixture";
import { resolveToolsWorkspace } from "../../lib/tools-workspace";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { toolsWorkspaceInput } from "../../store/ui/panels";
import { workspaceGit, type GitStatus } from "../../store/workspace-git";
import { ChangeChip } from "./ChangeChip";

let git: GitStatus;
const { render, click, get } = componentFixture(({ url }) => (url.endsWith("/git") ? git : undefined));
const chip = () => document.querySelector<HTMLElement>("[data-change-chip]");
const files = (...paths: string[]) => paths.map((path) => ({ path, status: "modified" }));
const read = () => act(() => workspaceGit.reload("w"));

beforeEach(() => {
  git = { available: true, changes: [] };
  workspaceGit.invalidateAll();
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
