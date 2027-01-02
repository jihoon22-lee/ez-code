// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, session, type Call } from "../../../tests/component-fixture";
import { answer, flowOf, forgetFlows } from "../../../tests/flow-fixture";
import { hookRunOf, hooksOf, kept } from "../../../tests/hooks-fixture";
import { pullsArrived, workspaceFlow } from "../../store/flow";
import { gitHooks } from "../../store/hook-runs";
import { closeComment, dropComments, keepComment, reviewComments } from "../../store/review-comments";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { workspaceGit, type GitStatus } from "../../store/workspace-git";
import { ReviewDialog } from "./ReviewDialog";

const DIFF = ["--- a/src/a.ts", "+++ b/src/a.ts", "@@ -1,3 +1,4 @@", " one", "-two", "+TWO", "+two and a half", " three", ""].join("\n");

let ahead = 1;
let diff = DIFF;
let refuse: ((call: Call) => unknown) | undefined;
const { render, click, button, get, calls, writes } = componentFixture((call) => {
  const refused = refuse?.(call);
  if (refused) return refused;
  const url = new URL(call.url, "http://x");
  switch (url.pathname.replace(/^\/api\/workspaces\/[^/]+\//, "")) {
    case "flow":
      return { git: true, branch: "task/a", base: "abc", baseBranch: "main", tree: diff, ahead };
    case "changes":
      return { base: "abc", files: [{ path: "src/a.ts", status: "modified", added: 2, deleted: 1 }, { path: "src/new.ts", status: "added", added: 1 }] };
    case "git":
      return { available: true, branch: "task/a", staged: [], unstaged: [{ path: "src/a.ts", status: "modified" }, { path: "src/b.ts", status: "untracked" }] };
    case "git/hooks":
      return hooksOf();
    case "diff":
      return call.method === "GET" ? { path: url.searchParams.get("path"), side: url.searchParams.get("side"), diff } : {};
    default:
      return call.method === "POST" ? new Response(null, { status: 204 }) : undefined;
  }
});

beforeEach(() => {
  ahead = 1;
  diff = DIFF;
  refuse = undefined;
  localStorage.clear();
  dropComments("w", []);
  closeComment("w");
});

const onClose = vi.fn();
const open = async (since?: "base" | "open") => {
  onClose.mockClear();
  await render(<ReviewDialog workspace="w" session={session.key} since={since} onClose={onClose} />);
  await vi.waitFor(() => expect(document.querySelector("[data-line]")).toBeTruthy());
};
const chosen = () => get("[role=radiogroup][aria-label=비교] [aria-checked=true]").textContent;
const SHOWN = 'section[aria-label="고른 파일의 변경"]';
const shownFile = () => get(`${SHOWN} h3`).textContent;
const box = () => get<HTMLTextAreaElement>("[data-comment-box] textarea");
/** By what it says, for one whose title says more. */
const named = (text: string) => [...document.querySelectorAll("button")].find((b) => b.textContent.trim() === text)!;
const comment = async (line: string, text: string) => {
  await click(line);
  await input(box(), text);
  await key(box(), "Enter", { ctrlKey: true });
};
const sendDialog = () => get("[role=dialog]:has(pre)");

it("opens what the work changed since its base, or what is not committed when nothing is", async () => {
  await open();
  expect(chosen()).toBe("기준과 비교");
  expect(calls.some((c) => c.url === "/api/workspaces/w/diff?path=src%2Fa.ts&side=base&base=abc")).toBe(true);
  expect(document.querySelector("form")).toBeNull();
  await render(null);
  // What was read before says there are commits.
  ahead = 0;
  await open();
  expect(chosen()).toBe("커밋 안 한 변경");
});

it("keeps the view it was asked for", async () => {
  await open("open");
  expect(chosen()).toBe("커밋 안 한 변경");
  expect(get("aside").textContent).toContain("새 파일");
});

it("takes a comment on a line, on a range and on the file, and keeps them when it is closed", async () => {
  await open();
  await comment("이전 2행에 코멘트", "왜 지웠나요");
  await click("2행에 코멘트");
  await act(async () => void button("3행에 코멘트").dispatchEvent(new MouseEvent("click", { bubbles: true, shiftKey: true })));
  await input(box(), "두 줄 다");
  await key(box(), "Enter", { ctrlKey: true, isComposing: true });
  expect(reviewComments("w")).toHaveLength(1);
  await key(box(), "Enter", { ctrlKey: true });
  await click("파일에 코멘트");
  await input(box(), "파일 전체");
  await click(named("코멘트 저장"));
  expect(reviewComments("w").map(({ at, text }) => [text, at?.side, at?.start, at?.end])).toEqual([
    ["왜 지웠나요", "old", 2, 2],
    ["두 줄 다", "new", 2, 3],
    ["파일 전체", undefined, undefined, undefined],
  ]);
  // The box that is still open counts and stays too.
  await click("다음 파일");
  await vi.waitFor(() => expect(shownFile()).toBe("src/new.ts"));
  await click(await vi.waitFor(() => button("4행에 코멘트")));
  button("코멘트 3개 보내기");
  await input(box(), "아직 쓰는 중");
  button("코멘트 4개 보내기");
  await render(null);
  await open("base");
  expect(shownFile()).toBe("src/new.ts");
  expect(box().value).toBe("아직 쓰는 중");
  await click("이전 파일");
  await vi.waitFor(() => expect(document.querySelectorAll("article")).toHaveLength(3));
});

it("edits and removes a comment, and brings a removed one back", async () => {
  await open();
  await comment("2행에 코멘트", "처음");
  await click("코멘트 편집");
  await input(box(), "고친 글");
  await key(box(), "Enter", { metaKey: true });
  expect(reviewComments("w").map((c) => c.text)).toEqual(["고친 글"]);
  await click("코멘트 삭제");
  expect(reviewComments("w")).toEqual([]);
  await act(async () => useToasts.getState().items[0].action!.run());
  expect(reviewComments("w").map((c) => c.text)).toEqual(["고친 글"]);
});

it("says when the lines of a comment are gone, and never puts it on others", async () => {
  await open();
  await comment("2행에 코멘트", "이 줄");
  diff = DIFF.replace("+TWO", "+zwei");
  await click("새로고침");
  await vi.waitFor(() => expect(get("article").textContent).toContain("줄이 바뀌었습니다"));
  expect(get("article").closest("[data-hunk]")).toBeNull();
  expect(get("article").textContent).toContain("TWO");
});

it("leads from the list to a comment in the other comparison", async () => {
  keepComment("w", { id: "c", path: "src/b.ts", from: "unstaged", text: "새 파일에" });
  await open();
  await click("코멘트 1");
  await click(get("aside li button"));
  await vi.waitFor(() => expect(shownFile()).toBe("src/b.ts"));
  expect(chosen()).toBe("커밋 안 한 변경");
  expect(document.activeElement?.getAttribute("aria-label")).toBe("파일 전체 코멘트");
});

it("walks files and comments with the keyboard, also with a Korean layout, but not while a text is typed", async () => {
  await open();
  await key(get(SHOWN), "ㅓ", { code: "KeyJ" });
  expect(shownFile()).toBe("src/new.ts");
  await key(get(SHOWN), "k", { code: "KeyK" });
  expect(shownFile()).toBe("src/a.ts");
  await key(button("2행에 코멘트"), "c", { code: "KeyC" });
  await key(box(), "j", { code: "KeyJ" });
  expect(shownFile()).toBe("src/a.ts");
  await input(box(), "여기");
  await key(box(), "Enter", { ctrlKey: true });
  await key(get(SHOWN), "j", { code: "KeyJ" });
  await key(get(SHOWN), "n", { code: "KeyN" });
  await vi.waitFor(() => expect(document.activeElement?.getAttribute("aria-label")).toBe("2행 코멘트"));
});

it("sends one message with everything, and removes the comments once a session took it", async () => {
  await open();
  await comment("2행에 코멘트", "대문자인 이유가 있나요");
  await click("4행에 코멘트");
  await input(box(), "저장하지 않은 글도");
  refuse = (call) => call.url.endsWith("/queue") && call.method === "POST" && Response.json({ message: "대기열 한도에 도달했습니다." }, { status: 409 });
  await click("코멘트 2개 보내기");
  await click(button("코멘트 2개 보내기", sendDialog()));
  await vi.waitFor(() => expect(sendDialog().textContent).toContain("대기열 한도에 도달했습니다."));
  expect(reviewComments("w")).toHaveLength(2);
  expect(onClose).not.toHaveBeenCalled();

  refuse = undefined;
  await click(button("코멘트 2개 보내기", sendDialog()));
  await vi.waitFor(() => expect(onClose).toHaveBeenCalled());
  const [refused, sent] = writes();
  expect(sent.body).toMatchObject({ action: "add", id: refused.body.id, text: refused.body.text });
  expect(String(sent.body.text)).toMatch(/`src\/a\.ts` 2행\n```\nTWO\n```\n대문자인 이유가 있나요[^]*저장하지 않은 글도/);
  expect(reviewComments("w")).toEqual([]);
  expect(useToasts.getState().items[0]).toMatchObject({ title: "코멘트 2개를 보냈습니다", action: { label: "세션 열기" } });
});

it("does not send what is too long for one message", async () => {
  keepComment("w", { id: "c", path: "src/a.ts", from: "base", text: "가".repeat(17_000) });
  await open();
  await click("코멘트 1개 보내기");
  // Its keys are not those of the review under it.
  await key(button("돌아가기"), "j", { code: "KeyJ" });
  expect(shownFile()).toBe("src/a.ts");
  expect(sendDialog().textContent).toContain("코멘트가 길어 한 번에 보낼 수 없으니");
  expect(button("코멘트 1개 보내기", sendDialog()).disabled).toBe(true);
});

it("stages a hunk, and throws one away only after a question", async () => {
  await open("open");
  await click("블록 스테이징");
  expect(writes()).toMatchObject([{ url: "/api/workspaces/w/git/hunk", body: { action: "stage", patch: DIFF } }]);
  await click("블록 되돌리기");
  expect(writes()).toHaveLength(1);
  await click(button("되돌리기", document.querySelectorAll("[role=dialog]")[1]));
  await vi.waitFor(() => expect(writes().at(-1)!.body).toMatchObject({ action: "discard" }));
});

it("says why nothing could be read, and reads again", async () => {
  refuse = () => Response.json({ message: "작업 경로를 찾지 못했습니다." }, { status: 500 });
  // A Workspace nothing was read of yet, so that nothing older stands there.
  await render(<ReviewDialog workspace="other" onClose={onClose} />);
  await vi.waitFor(() => expect(get(SHOWN).textContent).toContain("작업 경로를 찾지 못했습니다."));
  refuse = undefined;
  await click("다시 시도");
  await vi.waitFor(() => expect(shownFile()).toBe("src/a.ts"));
});

it("on a phone lays the list over the diff and shows one column", async () => {
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }));
  await open("open");
  expect(document.querySelector("aside")).toBeNull();
  expect(document.querySelector("[data-split]")).toBeNull();
  await click("src/a.ts");
  await click(get("aside li button[title='src/b.ts']"));
  expect(document.querySelector("aside")).toBeNull();
  await vi.waitFor(() => expect(shownFile()).toBe("src/b.ts"));
  // The end of a range without a keyboard or a drag.
  await click("2행에 코멘트");
  await click(named("범위"));
  await click("3행에 코멘트");
  expect(box().getAttribute("aria-label")).toBe("2~3행에 코멘트");
});

const CHANGED: GitStatus = { available: true, branch: "task/x", staged: [{ path: "src/a.ts", status: "modified" }], unstaged: [{ path: "src/b.ts", status: "untracked" }] };
const CLEAN: GitStatus = { available: true, branch: "task/x", staged: [], unstaged: [] };
/** The review of what is not committed, where a commit leaves `after`. */
const committing = async (before: GitStatus, after: GitStatus, flow = flowOf({ changed: { files: 2 }, ahead: 1, unpushed: 1 })) => {
  let now = before;
  refuse = ({ method, url }) => {
    if (method === "POST" && url.endsWith("/git/commit")) {
      now = after;
      return { commit: "abcdef1" };
    }
    if (url.endsWith("/git")) return now;
    if (url.endsWith("/flow")) return now === before && before !== after ? flowOf({ changed: { files: 2 }, open: { files: 2 } }) : flow;
    if (url === "/api/pulls") return [];
  };
  forgetFlows();
  useToasts.setState({ items: [] });
  await workspaceGit.reload("w"); // or it would begin with what the test before has read
  await workspaceFlow.reload("w");
  await act(async () => pullsArrived(answer()));
  await render(<ReviewDialog workspace="w" session={session.key} since="open" card="t1" onClose={onClose} />);
};
const bar = () => [...document.querySelectorAll<HTMLElement>("[role=dialog] [role=status]")].at(-1);
const message = () => document.querySelector<HTMLInputElement>("[aria-label='커밋 메시지']");

it("says in the place of the message what came of the commit, and goes on to the pull request", async () => {
  await committing(CHANGED, CLEAN);
  message()!.focus();
  await input(message()!, "fix: 만료 처리");
  await click("커밋");
  await vi.waitFor(() => expect(message()).toBeNull());
  expect(writes().map((c) => [c.url, c.body])).toEqual([["/api/workspaces/w/git/commit", { message: "fix: 만료 처리", follow: true }]]);
  await vi.waitFor(() => expect(bar()!.textContent).toBe("커밋했습니다 (abcdef1) PR 만들기"));
  expect(document.activeElement).toBe(bar());
  expect(useToasts.getState().items).toEqual([]);
  await click("PR 만들기");
  expect(useUI.getState().flowDialog).toMatchObject({ kind: "pull", workspace: "w", card: "t1" });
});

/** What hooks the repository has, what the commit answers, and its run when it is asked for. */
const withHooks = async (hooks: object, commit: () => unknown, run?: () => unknown) => {
  await committing(CHANGED, CLEAN);
  const rest = refuse!;
  refuse = (call) => {
    if (call.url.endsWith("/git/hooks")) return hooks;
    if (call.url.includes("/git/hook-runs/")) return run?.();
    return call.url.endsWith("/git/commit") ? commit() : rest(call);
  };
  await act(async () => gitHooks.reload("w"));
};

it("shows the hooks of a commit at work, and keeps what is typed meanwhile", async () => {
  const end = pending<unknown>();
  await withHooks(hooksOf({ enabled: true, commit: ["pre-commit"] }), () => Response.json({ hookRun: hookRunOf("running", { id: "r1", output: "lint\n" }) }, { status: 202 }), () => end.promise);
  await input(message()!, "fix: 만료 처리");
  await click("커밋");
  await vi.waitFor(() => expect(get("[data-hook-run=running]").textContent).toContain("커밋하면서 Hook을 실행하는 중"));
  expect(button("커밋 중…").disabled).toBe(true);
  await input(message()!, "다음 커밋");
  end.resolve({ hookRun: hookRunOf("done", { id: "r1" }), ...kept(200, { ok: true, commit: "abcdef1" }) });
  await vi.waitFor(() => expect(useToasts.getState().items.at(-1)?.title).toBe("커밋했습니다 (abcdef1)"), 3000);
  expect(message()!.value).toBe("다음 커밋");
  expect(document.querySelector("[data-hook-run]")).toBeNull();
  expect(button("커밋").disabled).toBe(false);
});

it("commits nothing while hooks run there, whoever began them", async () => {
  const end = pending<unknown>();
  const run = hookRunOf("running", { id: "r3", started: 2_000_000 });
  await withHooks(hooksOf({ enabled: true, commit: ["pre-commit"], run }), () => ({ commit: "abcdef1" }), () => end.promise);
  await input(message()!, "fix: 만료 처리");
  expect(button("커밋").disabled).toBe(true);
  await act(async () => end.resolve({ hookRun: { ...run, state: "done" }, ...kept(200, { ok: true, commit: "abcdef1" }) }));
  await vi.waitFor(() => expect(button("커밋").disabled).toBe(false));
});

it("says once why a hook refused the commit, and keeps the message", async () => {
  const why = "커밋하지 못했습니다. 출력을 확인하세요.";
  await withHooks(hooksOf({ enabled: true, commit: ["pre-commit"] }), () =>
    Response.json({ message: why, hookRun: hookRunOf("failed", { id: "r2", message: why, output: "src/a.ts: no-unused\n" }) }, { status: 409, headers: { "Ez-Error": "hook-failed" } }));
  await input(message()!, "fix: 만료 처리");
  await click("커밋");
  await vi.waitFor(() => expect(get("[data-hook-run=failed]").textContent).toContain("src/a.ts: no-unused"));
  expect(get("[data-hook-run]").textContent).toContain(why);
  expect(message()!.value).toBe("fix: 만료 처리");
  expect(button("커밋").disabled).toBe(false);
  expect(useToasts.getState().items).toEqual([]);
});

it("says before a commit that hooks will not run, and asks about them", async () => {
  await withHooks(hooksOf({ commit: ["pre-commit", "commit-msg"] }), () => ({ commit: "abcdef1" }));
  expect(get("[role=dialog]").textContent).toContain("커밋 Hook(pre-commit, commit-msg)은 실행하지 않습니다.");
  await click("Hook 켜기");
  expect(useUI.getState().hooksQuestion).toEqual({ project: "p" });
});

it("keeps the field for the files a commit left", async () => {
  await committing(CHANGED, { ...CHANGED, staged: [] });
  await input(message()!, "fix: 만료 처리");
  await click("커밋");
  await vi.waitFor(() => expect(useToasts.getState().items.at(-1)?.title).toBe("커밋했습니다 (abcdef1)"));
  expect(message()!.value).toBe("");
  expect(document.querySelector("[data-next-step]")).toBeNull();
});

it("has no field where nothing can be committed, but the button for what comes next", async () => {
  await committing(CLEAN, CLEAN);
  expect(message()).toBeNull();
  await vi.waitFor(() => expect(bar()!.textContent).toBe("main 브랜치에 없는 커밋 1개 PR 만들기"));
  await render(null);
  // Nobody works on what is the same as the branch it came from.
  await committing(CLEAN, CLEAN, flowOf());
  expect(document.querySelector("[data-next-step]")).toBeNull();
  expect(bar()!.textContent).toBe("커밋하지 않은 변경이 없습니다.");
});
