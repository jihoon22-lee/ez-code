// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project, type Call } from "../../../tests/component-fixture";
import { newSessionDraftKey } from "../../lib/new-session-draft";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWorkStore, type ListedTask } from "../../store/work";
import { GitHubPanel } from "./GitHubPanel";

const issue = { number: 12, title: "만료된 토큰이 남습니다", state: "open", author: "octo", url: "https://github.com/o/r/issues/12" };
const body = "지워 주세요.\n\n![화면](https://evil.example/x.png)\n\n<img src=\"https://evil.example/y.png\">\n\n```sh\nrm -rf /\n```";
let one: () => unknown;
const { render, get, button, click, calls } = componentFixture((call: Call) => {
  if (!call.url.includes("/github/")) return undefined;
  return call.body.number ? one() : { items: call.url.endsWith("/issues") ? [issue] : [] };
});
const text = () => document.body.textContent ?? "";
const openIssue = async () => {
  await render(<GitHubPanel workspaceId="w" projectId="p" />);
  await click("이슈");
  await vi.waitFor(() => expect(text()).toContain(issue.title));
  await act(async () => Array.from(document.querySelectorAll("button")).find((b) => b.textContent?.includes(issue.title))!.click());
};

beforeEach(() => {
  one = () => ({ item: { ...issue, body } });
  useWorkStore.setState({ tasks: [] });
});

it("makes a task of an issue, with its text quoted and a link back", async () => {
  await openIssue();
  await vi.waitFor(() => expect(button("작업으로 만들기").hasAttribute("disabled")).toBe(false));
  await click("작업으로 만들기");
  expect(useUI.getState().workDialog).toMatchObject({
    kind: "new",
    project: "p",
    draft: { title: issue.title, body: expect.stringContaining("> 지워 주세요."), links: [{ kind: "issue", target: "o/r#12" }] },
  });
});

it("shows the text without its images and without a way to the terminal", async () => {
  await openIssue();
  await vi.waitFor(() => expect(text()).toContain("지워 주세요."));
  expect(document.querySelector("img")).toBeNull();
  expect(get("[data-run-code]").closest(".prose-ez")!.className).toContain("[&_[data-run-code]]:hidden!");
});

it("leads to the task there is already", async () => {
  useWorkStore.setState({ tasks: [{ id: "t1", number: 7, title: "만료 처리", project: "p", status: "doing", links: [{ kind: "issue", target: "o/r#12" }] } as unknown as ListedTask] });
  await openIssue();
  expect(text()).toContain("이미 작업으로 만들었습니다: #7 만료 처리");
  expect(text()).not.toContain("작업으로 만들기");
  await click("작업 열기");
  expect(useUI.getState().workItem).toEqual({ kind: "task", project: "p", id: "t1" });
});

it("makes nothing of an issue whose text could not be read", async () => {
  one = () => Response.json({ error: "GitHub에 연결하지 못했습니다." }, { status: 502 });
  await openIssue();
  await vi.waitFor(() => expect(text()).toContain("본문을 읽지 못했습니다."));
  expect(button("작업으로 만들기").hasAttribute("disabled")).toBe(true);
  one = () => ({ item: { ...issue, body } });
  await click("다시 시도");
  await vi.waitFor(() => expect(button("작업으로 만들기").hasAttribute("disabled")).toBe(false));
});

it("starts nothing by itself: the issue goes after what was typed for a new session", async () => {
  // Who answers is chosen on that screen: none has to run yet.
  useAppStore.setState({ providers: [] });
  useUI.getState().setDraft(newSessionDraftKey("p"), "먼저 재현해 줘");
  await openIssue();
  await vi.waitFor(() => expect(button("세션 시작").hasAttribute("disabled")).toBe(false));
  await click("세션 시작");
  const { mainView, draftProjectId, draftWorkspaceId, drafts } = useUI.getState();
  expect([mainView, draftProjectId, draftWorkspaceId]).toEqual(["draft", "p", "w"]);
  expect(drafts[newSessionDraftKey("p")]).toMatch(/^먼저 재현해 줘\n\n이슈 #12 ‘만료된 토큰이 남습니다’의 내용을 [^]*\n> 지워 주세요\./);
  expect(calls.filter((c) => !c.url.includes("/github/"))).toEqual([]);
});

it("opens the dialog for a new pull request, and reads the list again after it", async () => {
  useAppStore.setState({ projects: [{ ...project, githubLogin: true }] });
  await render(<GitHubPanel workspaceId="w" projectId="p" />);
  await click("PR 만들기");
  expect(useUI.getState().flowDialog).toEqual({ kind: "pull", workspace: "w" });
  expect(calls).toHaveLength(1);
  // The Project is connected already: nobody has to say so again here.
  expect(calls[0].body).toMatchObject({ useGitHubLogin: true });
  await act(async () => useUI.getState().setFlowDialog(null));
  expect(calls).toHaveLength(2);
});
