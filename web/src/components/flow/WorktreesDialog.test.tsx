// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, session, type Call } from "../../../tests/component-fixture";
import { flowOf, forgetFlows } from "../../../tests/flow-fixture";
import type { ProjectWorktree } from "../../lib/flow";
import { getFocusedSessionKey, useUI } from "../../store/ui-store";
import { ReclaimDialog, WorktreesDialog } from "./WorktreesDialog";

const tree = (over: Partial<ProjectWorktree> = {}): ProjectWorktree => ({ id: "0a1b2c3d4e", source: "w", workspace: "w", directory: "/data/managed-worktrees/0a1b", status: "ready", branch: "task/x", ...over });
const revision = "a".repeat(64);
let answers: (call: Call) => unknown;
const { render, button, click, calls, writes } = componentFixture((call) => answers(call));
const onClose = vi.fn();
const text = () => document.body.textContent ?? "";
/** The Daemon with this answer to 정리. */
const daemon =
  (reclaim: () => unknown = () => ({ directory: "/data/archived-worktrees/0a1b" })) =>
  ({ url, method }: Call) =>
    method === "POST" ? reclaim() : url.endsWith("/review") ? { revision, patch: "", applicable: true } : url.endsWith("/flow") ? flowOf({ open: { files: 2 }, unpushed: 1 }) : url === "/api/pulls" ? [] : undefined;

beforeEach(() => {
  forgetFlows();
  onClose.mockClear();
});

it("lists those in use, and folds those that were put away", async () => {
  const trees = [tree({ task: { id: "t1", number: 7, title: "만료 처리", status: "doing" } }), tree({ id: "ff", status: "archived", workspace: undefined, branch: "task/old", directory: "/data/archived-worktrees/ff" })];
  answers = ({ url }) => (url === "/api/projects/p/worktrees" ? trees : undefined);
  await render(<WorktreesDialog project="p" onClose={onClose} />);
  await vi.waitFor(() => expect(text()).toContain("task/x"));
  expect(text()).toContain("#7 만료 처리");
  expect(text()).not.toContain("task/old");
  await click("정리한 Worktree 1개");
  expect(text()).toContain("/data/archived-worktrees/ff");
  expect(document.querySelector('[aria-label="task/old 정리"]')).toBeNull();
  await click("task/x 정리");
  expect(useUI.getState().flowDialog).toEqual({ kind: "reclaim", worktree: trees[0] });
});

it("opens the conversation of a Worktree, and leaves what the list was opened over", async () => {
  answers = () => [tree()];
  useUI.getState().setProjectSettingsId("p");
  await render(<WorktreesDialog project="p" onClose={onClose} />);
  await vi.waitFor(() => button("task/x 열기"));
  await click("task/x 열기");
  expect(getFocusedSessionKey(useUI.getState())).toBe(session.key);
  expect(useUI.getState().projectSettingsId).toBeNull();
});

it("says why the list could not be read", async () => {
  answers = () => Response.json({ error: "Worktree 목록을 읽을 수 없습니다." }, { status: 500 });
  await render(<WorktreesDialog project="p" onClose={onClose} />);
  await vi.waitFor(() => button("다시 시도"));
  answers = () => [];
  await click("다시 시도");
  await vi.waitFor(() => expect(text()).toContain("사용 중인 Worktree가 없습니다."));
});

it("says what is only in the folder before it is put away, and afterwards where it is", async () => {
  answers = daemon();
  await render(<ReclaimDialog worktree={tree()} onClose={onClose} />);
  await vi.waitFor(() => expect(text()).toContain("이 폴더에만 있는 내용: 커밋하지 않은 파일 2개, 푸시하지 않은 커밋 1개."));
  expect(text()).toContain("세션 1개가 ez-code의 목록에서 사라집니다.");
  expect(writes()).toEqual([]);
  await click("정리");
  expect(writes()).toMatchObject([{ url: "/api/workspaces/w/managed-worktrees/0a1b2c3d4e/reclaim", body: { revision } }]);
  expect(text()).toContain("/data/archived-worktrees/0a1b");
});

it("finishes a cleanup that had moved the folder already", async () => {
  answers = (call) => (call.url.endsWith("/review") ? { moved: true } : daemon()(call));
  await render(<ReclaimDialog worktree={tree({ status: "reclaiming" })} onClose={onClose} />);
  await vi.waitFor(() => expect(text()).toContain("이미 옮겼습니다"));
  await click("정리");
  expect(writes()).toMatchObject([{ body: { revision: "" } }]);
  expect(text()).toContain("/data/archived-worktrees/0a1b");
});

it("goes on with what was looked at when the answer got lost and there is nothing to look at any more", async () => {
  answers = daemon(() => {
    // It was put away all the same: its changes cannot be read any more.
    answers = (call) => (call.url.endsWith("/review") ? Response.json({ error: "이 Worktree의 변경을 읽을 수 없습니다." }, { status: 409 }) : daemon()(call));
    throw new TypeError("connection lost");
  });
  await render(<ReclaimDialog worktree={tree()} onClose={onClose} />);
  await vi.waitFor(() => expect(button("정리").hasAttribute("disabled")).toBe(false));
  await click("정리");
  await vi.waitFor(() => expect(text()).toContain("응답을 받지 못했습니다."));
  await vi.waitFor(() => expect(button("정리").hasAttribute("disabled")).toBe(false));
  await click("정리");
  await vi.waitFor(() => expect(text()).toContain("/data/archived-worktrees/0a1b"));
  expect(calls.filter((c) => c.method === "POST").map((c) => c.body.revision)).toEqual([revision, revision]);
});
