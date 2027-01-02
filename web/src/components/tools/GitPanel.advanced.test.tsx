// @vitest-environment happy-dom
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, session, type Call } from "../../../tests/component-fixture";
import { flowOf, forgetFlows } from "../../../tests/flow-fixture";
import { useUI } from "../../store/ui-store";
import { workspaceGit, type GitStatus } from "../../store/workspace-git";
import { GitPanel } from "./GitPanel";
import { commitDrafts } from "./git-panel-state";

const multiHunkDiff = [
  "diff --git a/app.ts b/app.ts",
  "index 111..222 100644",
  "--- a/app.ts",
  "+++ b/app.ts",
  "@@ -1,2 +1,2 @@",
  " line1",
  "-old1",
  "+new1",
  "@@ -20,2 +20,2 @@",
  " line20",
  "-old20",
  "+new20",
  "",
].join("\n");

let statusOverride: Partial<GitStatus> = {};
let customResponder: ((req: Call) => unknown) | undefined;

const { button, calls, get, render, click, writes } = componentFixture((req) => {
  const custom = customResponder?.(req);
  if (custom !== undefined) return custom;
  if (req.url.endsWith("/git")) {
    return {
      available: true,
      branch: "main",
      branches: ["main", "feat/old"],
      staged: [],
      unstaged: [{ path: "app.ts", status: "modified", staged: false }],
      commits: [{ hash: "1111111111", subject: "first", author: "dev", date: "2026-01-01" }],
      ...statusOverride,
    } satisfies GitStatus;
  }
  if (req.url.endsWith("/flow")) return flowOf({ login: false });
  if (req.url.includes("/diff?")) return { path: "app.ts", diff: multiHunkDiff, staged: false };
  if (req.url.includes("/git/conflicts/file")) {
    return {
      path: "conflict.ts",
      base: "base",
      hasBase: true,
      ours: "ours code",
      hasOurs: true,
      theirs: "theirs code",
      hasTheirs: true,
      working: "top\n<<<<<<< HEAD\nours code\n=======\ntheirs code\n>>>>>>> incoming\nbottom",
      etag: "etag-c1",
      binary: false,
      truncated: false,
    };
  }
  if (req.url.endsWith("/git/conflicts/resolve")) return { ok: true, remainingConflicts: 0 };
  if (req.url.includes("/git/log")) {
    return {
      commits: [
        { hash: "1111111111", shortHash: "1111111", subject: "first", author: "dev", date: "2026-01-01" },
        { hash: "2222222222", shortHash: "2222222", subject: "second expanded", author: "dev", date: "2026-01-02" },
      ],
      hasMore: false,
    };
  }
  return {};
});

beforeEach(() => {
  forgetFlows();
  workspaceGit.invalidate("w");
  commitDrafts.set("w", "");
  statusOverride = {};
  customResponder = undefined;
});

const blocks = (label: string) => Array.from(document.querySelectorAll("button")).filter((b) => b.textContent === label);

it("stages one block of a file", async () => {
  await render(<GitPanel workspaceId="w" quoteSessionKey={session.key} />);
  await click("app.ts");
  const stageBtns = blocks("블록 스테이징");
  expect(stageBtns).toHaveLength(2);
  await click(stageBtns[1]);
  const hunkWrite = writes().find((w) => w.url.endsWith("/git/hunk"));
  expect(hunkWrite?.body).toMatchObject({ action: "stage" });
  expect(String(hunkWrite?.body.patch)).toContain("@@ -20,2 +20,2 @@");
  expect(String(hunkWrite?.body.patch)).not.toContain("@@ -1,2 +1,2 @@");
});

it("throws a block away only after a question, and only as it was shown", async () => {
  await render(<GitPanel workspaceId="w" quoteSessionKey={session.key} />);
  await click("app.ts");
  await click(blocks("블록 되돌리기")[1]);
  const asked = () => document.querySelector("[role=dialog]");
  expect(asked()?.textContent).toContain("app.ts의 @@ -20,2 +20,2 @@ 구간에서 스테이징하지 않은 변경(+1 −1)을 버립니다.");
  expect(writes()).toEqual([]);
  await click("취소");
  expect(writes()).toEqual([]);

  await click(blocks("블록 되돌리기")[1]);
  await click("되돌리기");
  const [write] = writes();
  expect(write).toMatchObject({ url: "/api/workspaces/w/git/hunk", body: { action: "discard" } });
  expect(String(write.body.patch)).toContain("@@ -20,2 +20,2 @@");
});

it("opens 3-way conflict resolver, delegates to agent, and saves resolution", async () => {
  statusOverride = { conflicts: ["conflict.ts"] };
  await render(<GitPanel workspaceId="w" quoteSessionKey={session.key} />);
  expect(document.body.textContent).toContain("병합 충돌 파일 1개");
  await click("충돌 해결기 열기");
  expect(document.body.textContent).toContain("충돌 블록");
  await click("에이전트에게 맡기기");
  expect(useUI.getState().pendingQuote?.text).toContain("@conflict.ts");

  // Save is disabled until conflict block is chosen.
  expect(button("해결 저장 및 스테이징").disabled).toBe(true);
  await click("상대(Theirs)");
  expect(button("해결 저장 및 스테이징").disabled).toBe(false);
  await click("해결 저장 및 스테이징");

  const resolveWrite = writes().find((w) => w.url.endsWith("/git/conflicts/resolve"));
  expect(resolveWrite?.body).toEqual({
    path: "conflict.ts",
    content: "top\ntheirs code\nbottom",
    etag: "etag-c1",
    stage: true,
  });
});

it("creates branches, deletes branches, and loads extended commit history", async () => {
  await render(<GitPanel workspaceId="w" quoteSessionKey={session.key} />);
  await click("브랜치 관리");
  await input(get<HTMLInputElement>('input[aria-label="새 브랜치 이름"]'), "feat/new-tab");
  await click("생성");
  expect(writes().find((w) => w.url.endsWith("/git/branches"))?.body).toEqual({
    name: "feat/new-tab",
    checkout: true,
  });

  await click("브랜치 관리");
  await click("feat/old 브랜치 삭제");
  await click("브랜치 삭제");
  expect(calls.some((c) => c.method === "DELETE" && c.url.includes("/git/branches?name=feat%2Fold"))).toBe(true);

  await click("더 보기 (60)");
  expect(document.body.textContent).toContain("second expanded");
});
