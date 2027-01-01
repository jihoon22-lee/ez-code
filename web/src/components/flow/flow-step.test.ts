import { describe, expect, it } from "vitest";
import { ciOf as ci, flowOf as flow, pullOf, repositoryOf as repository } from "../../../tests/flow-fixture";
import type { PullRequest, PullView, WorkspaceFlow } from "../../lib/flow";
import type { ChangeCount } from "../../store/workspace-git";
import { ACT_LABEL, flowStep, type FlowStep } from "./flow-step";

const files = (n: number, more = false): ChangeCount => ({ files: n, more, count: `${n}${more ? "+" : ""}`, says: `${n}개${more ? " 이상" : ""}` });
/** What GitHub said: with no pull request, that there is none. */
const view = (pull?: Partial<PullRequest>): PullView => ({ repository: "o/r", branch: "task/x", read: 1, pull: pull && pullOf(pull) });
const commits = (...hashes: string[]) => hashes.map((hash) => ({ hash, subject: hash }));
/** As the title line has it. */
const words = (step: FlowStep | undefined) =>
  step && [step.pull && `PR #${step.pull}`, [step.text, step.lines && `+${step.lines.added} −${step.lines.deleted}`].filter(Boolean).join(" "), step.act && step.act !== "merge" && ACT_LABEL[step.act]].filter(Boolean).join(" · ");
/** `seen`: null where nothing came from GitHub. */
const at = (changes: number, over: Partial<WorkspaceFlow>, seen: PullView | null = view(), at = repository()) => flowStep(changes ? files(changes) : undefined, flow(over), seen ?? undefined, at);

describe("what is not committed", () => {
  it("is there before anything else is known, and before anything else", () => {
    expect(flowStep(files(2), undefined, undefined, undefined)).toEqual({ text: "변경 2", says: "커밋하지 않은 파일 2개" });
    expect(words(at(2, { ahead: 3, open: { files: 2, added: 9, deleted: 1 } }))).toBe("변경 2 +9 −1");
    expect(at(2, { open: { files: 2, added: 1200 } })).not.toHaveProperty("row");
    expect(at(2, { open: { files: 2, added: 1200 } })).toMatchObject({ lines: { added: 1200, deleted: 0 }, says: "커밋하지 않은 파일 2개, 1,200줄 추가" });
    expect(words(at(2, { open: { files: 2, added: 9 } }, view({ runs: [ci("failed")], checks: "failed" })))).toBe("PR #12 · 변경 2 +9 −0");
  });
  it("has the lines only when both readings are of the same files", () => {
    expect(at(2, { open: { files: 1, added: 9 } })?.lines).toBeUndefined();
    expect(at(2, { open: { files: 2, added: 9, more: true } })?.lines).toBeUndefined();
    expect(flowStep(files(2000, true), flow({ open: { files: 2000, added: 9 } }), view(), repository())).toMatchObject({ text: "변경 2000+", lines: undefined });
    // Two files that are no text.
    expect(at(2, { open: { files: 2 } })?.lines).toBeUndefined();
  });
});

describe("commits without a pull request", () => {
  const work = { ahead: 3, unpushed: 3, commits: commits("a1", "a0", "9") };
  it("offers one when GitHub said there is none", () => {
    expect(at(0, work)).toMatchObject({ row: "PR", act: "pull", says: "main 브랜치에 없는 커밋 3개" });
    expect(words(at(0, work))).toBe("커밋 3 · PR 만들기");
  });
  it.each<[string, Partial<WorkspaceFlow>, PullView | null]>([
    ["GitHub has not answered", {}, null],
    ["GitHub was not asked yet", {}, { ...view(), read: 0 }],
    ["the connection is off", { login: false }, view()],
    ["origin is not on GitHub", { login: false, repository: "" }, null],
    ["no branch is checked out", { branch: "" }, view()],
    ["the user closed the last one", {}, view({ state: "closed" })],
  ])("does not when %s", (_, over, seen) => {
    const step = at(0, { ...work, ...over }, seen);
    expect([words(step), step?.row]).toEqual(["커밋 3", "변경"]);
  });
  it("is done when the default branch is pushed", () => {
    const main = { ...work, branch: "main" };
    expect(words(at(0, { ...main, pushed: "90" }, null))).toBe("커밋 3 · 푸시");
    expect(at(0, { ...main, pushed: "90" }, null)).toMatchObject({ row: "변경", says: "origin에 푸시하지 않은 커밋 3개" });
    // A pull request of this name would be of somebody else's branch.
    expect(words(at(0, { ...main, pushed: "90" }, view({})))).toBe("커밋 3 · 푸시");
    expect(words(at(0, main, null))).toBe("커밋 3");
    expect(at(0, { ...main, ahead: 0, unpushed: 0, pushed: "a1" }, null)).toBeUndefined();
  });
  it("is nothing without one, or outside a repository", () => {
    expect(at(0, {})).toBeUndefined();
    expect(at(0, { ...work, git: false })).toBeUndefined();
    expect(flowStep(undefined, undefined, undefined, undefined)).toBeUndefined();
  });
});

describe("an open pull request", () => {
  const ahead = { ahead: 2, pushed: "a1" };
  it.each<[string, FlowStep["row"], FlowStep["tone"], Partial<PullRequest>, Partial<WorkspaceFlow>?]>([
    ["PR #12 · 커밋 2 · 푸시", "PR", undefined, { checks: "failed" }, { unpushed: 2, pushed: "90" }],
    ["PR #12 · 충돌", "병합", "bad", { conflict: true, checks: "failed", merge: "blocked" }],
    ["PR #12 · CI 실패", "CI", "bad", { checks: "failed", draft: true }],
    ["PR #12 · CI 실행 중", "CI", "run", { checks: "running" }],
    ["PR #12 · 초안", "PR", undefined, { checks: "passed", draft: true }],
    ["PR #12 · 업데이트 필요", "병합", undefined, { checks: "passed", merge: "behind" }],
    ["PR #12 · 변경 요청", "병합", undefined, { review: "changes" }],
    ["PR #12 · 검토 필요", "병합", undefined, { review: "required", merge: "blocked" }],
    ["PR #12 · 병합 가능", "병합", "ok", { checks: "passed" }],
    ["PR #12 · CI 통과", "CI", "ok", { checks: "passed", merge: "blocked" }],
    ["PR #12", "PR", undefined, { merge: "unknown" }],
  ])("%s", (text, row, tone, pull, over) => {
    const step = at(0, { ...ahead, ...over }, view(pull));
    expect([words(step), step?.row, step?.tone]).toEqual([text, row, tone]);
    expect(step?.says).toBeTruthy();
  });
  it("is not merged by an account without the right to", () => {
    expect(words(at(0, ahead, view({ checks: "passed" }), repository({ writes: false })))).toBe("PR #12 · CI 통과");
  });
});

describe("a merged pull request", () => {
  const merged = view({ state: "merged" });
  const worktree = { id: "wt", source: "w0", status: "ready" };
  it("leaves the Worktree that was made for it", () => {
    expect(at(0, { ahead: 3, worktree }, merged)).toMatchObject({ row: "정리", text: "병합됨", act: "clean", says: "병합한 PR #12의 Worktree가 남아 있습니다." });
    expect(at(0, { ahead: 3 }, merged)).toBeUndefined();
    expect(words(at(1, { ahead: 3, worktree, open: { files: 1, added: 1 } }, merged))).toBe("변경 1 +1 −0");
  });
  it("counts what was committed since, and nothing it cannot count", () => {
    expect(words(at(0, { ahead: 5, head: "c", worktree, commits: commits("c", "b", "a1", "a0", "9") }, merged))).toBe("커밋 2 · PR 만들기");
    // The commits it had were rewritten here, or are further back than the list goes.
    expect(at(0, { ahead: 2, unpushed: 2, head: "c", worktree, commits: commits("c", "b") }, merged)).toBeUndefined();
  });
  it("counts nothing when only GitHub added to it", () => {
    expect(words(at(0, { ahead: 2, head: "c", pushed: "c", worktree, commits: commits("c", "b") }, merged))).toBe("병합됨 · Worktree 정리");
  });
});
