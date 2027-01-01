import { describe, expect, it } from "vitest";
import { checkOf as check, ciOf as ci, flowOf as flow, pullOf as pull, runOf as run } from "../../../tests/flow-fixture";
import type { PullRequest } from "../../lib/flow";
import { checksText, checkWarnings, ciText, flowLine, goneOn, mergeState, mergeWarnings, problemText, retryText, runState, sortedChecks } from "./flow-words";

const writes = { writes: true };

describe("mergeState", () => {
  it("offers a merge that GitHub would do, with what speaks against it", () => {
    expect(mergeState(pull({ checks: "passed" }), writes)).toEqual({ can: true, mark: "ok", text: "main 브랜치에 병합할 수 있습니다." });
    // The rules of the repository do not ask for this check.
    expect(mergeState(pull({ checks: "failed" }), writes)).toMatchObject({ can: true, mark: "look", text: expect.stringContaining("실패한 CI 검사가 있습니다.") });
    expect(mergeState(pull({ checks: "running" }), undefined).can).toBe(true);
  });
  it.each([
    [{ draft: true, merge: "blocked" }, "초안"],
    [{ conflict: true, merge: "blocked" }, "충돌"],
    [{ merge: "behind" }, "새 커밋"],
    [{ merge: "blocked", checks: "running", review: "required" }, "CI가 끝나기를"],
    [{ merge: "blocked", checks: "failed" }, "고쳐야"],
    [{ merge: "blocked", checks: "passed", review: "required" }, "검토 필요"],
    [{ merge: "blocked", review: "changes" }, "변경을 요청"],
    [{ merge: "blocked" }, "규칙"],
    [{ merge: "unknown" }, "확인하고 있습니다"],
  ] as [Partial<PullRequest>, string][])("does not for %o", (over, says) => {
    const state = mergeState(pull(over), writes);
    expect(state.can).toBe(false);
    expect(state.text).toContain(says);
  });
  it("does not without the right to", () => {
    expect(mergeState(pull(), { writes: false })).toMatchObject({ can: false, text: expect.stringContaining("권한") });
  });
});

it("says what of the Workspace the pull request does not have", () => {
  expect(mergeWarnings(flow(), pull())).toEqual([]);
  expect(mergeWarnings(flow({ head: "b2", unpushed: 1, open: { files: 2 } }), pull())).toEqual(["이 작업 경로에만 있어 병합에 들어가지 않는 내용: 푸시하지 않은 커밋 1개, 커밋하지 않은 파일 2개"]);
  expect(mergeWarnings(flow({ head: "b2" }), pull())).toEqual([expect.stringContaining("그 커밋도 함께 병합됩니다.")]);
});

it("knows whether work went on after the merge, also when the branch was deleted on GitHub", () => {
  expect(goneOn(flow({ unpushed: 3 }), pull())).toBe(false);
  expect(goneOn(flow({ open: { files: 1 } }), pull())).toBe(true);
  expect(goneOn(flow({ head: "b2" }), pull())).toBe(true);
  // GitHub brought the pull request up to date with its base. All that is here was pushed before.
  expect(goneOn(flow({ head: "b2", pushed: "b2" }), pull())).toBe(false);
  expect(goneOn(flow({ head: "b2", pushed: "b1", unpushed: 1 }), pull())).toBe(true);
});

it("warns of every check that says nothing good about these files", () => {
  const checks = [
    check("하나", { run: run("passed") }),
    check("둘", { run: run("passed"), stale: true }),
    check("셋", { run: run("failed") }),
    check("넷", { run: run("running"), stale: true }),
    check("다섯"),
  ];
  expect(checkWarnings(checks)).toEqual([
    "‘둘’ 검사를 통과한 뒤로 파일이 바뀌었습니다.",
    "‘셋’ 검사가 통과하지 못했습니다.",
    "‘넷’ 검사가 아직 끝나지 않았습니다.",
    "‘다섯’ 검사를 아직 실행하지 않았습니다.",
  ]);
});

it("counts the checks", () => {
  const ok = check("하나", { run: run("passed") });
  expect(checksText([ok, ok])).toBe("2개 모두 통과");
  expect(checksText([ok, check("둘", { run: run("timeout") }), check("셋", { run: run("waiting") }), check("넷")])).toBe("4개 중 1개 실패, 1개 실행 중, 1개 결과 없음");
});

it("says what becomes of a failed check without the user", () => {
  expect(retryText({ state: "checking", try: 2, of: 3 })).toBe("검사가 모두 끝나면 맡은 세션에 돌려보냅니다 (3번 중 2번째).");
  expect(retryText({ state: "sent", try: 2, of: 3 })).toBe("맡은 세션에 돌려보냈습니다 (3번 중 2번째).");
});

it("counts the checks of a pull request, the ones to look at first", () => {
  expect(ciText({ runs: [] })).toBe("이 PR에는 CI 검사가 없습니다.");
  expect(ciText({ runs: [ci("passed"), ci("skipped")] })).toBe("검사 2개 모두 통과");
  expect(ciText({ runs: [ci("passed"), ci("failed"), ci("waiting"), ci("running")] })).toBe("검사 4개 중 1개 실패, 2개 진행 중");
  expect(ciText({ runs: [ci("passed")], more: 5 })).toBe("검사 6개 가운데 확인한 1개 모두 통과");
  expect(sortedChecks([ci("passed"), ci("running"), ci("failed")]).map((c) => c.state)).toEqual(["failed", "running", "passed"]);
});

it("says how a run ended", () => {
  expect(runState(undefined).mark).toBe("none");
  expect(runState(run("failed", { exit: 2 }))).toEqual({ mark: "bad", text: "실패, 종료 코드 2" });
  expect(runState(run("cancelled")).mark).toBe("none");
});

it("has a sentence for every problem with GitHub", () => {
  expect(problemText({})).toBe("");
  expect(problemText({ problem: "limited" })).toContain("잠시 뒤");
  expect(problemText({ problem: "refused", message: "Not allowed" })).toBe("GitHub가 요청을 거절했습니다: Not allowed");
});

it("puts all of it in one line", () => {
  const view = (over: Partial<PullRequest>) => ({ repository: "o/r", branch: "task/x", read: 1, pull: pull(over) });
  expect(flowLine(flow(), undefined)).toBe("변경 없음");
  expect(flowLine(flow({ changed: { files: 1200, more: true }, checks: [check("하나", { run: run("failed") })] }), view({ checks: "failed" }))).toBe("파일 1,200개 이상 변경, 검사 1개 실패, PR #12, CI 실패");
  expect(flowLine(flow({ checks: [check("하나", { run: run("passed") })] }), view({ state: "merged", checks: "passed" }))).toBe("변경 없음, 검사 통과, PR #12 병합됨");
});
