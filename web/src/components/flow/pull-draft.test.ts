import { expect, it } from "vitest";
import { flowOf } from "../../../tests/flow-fixture";
import { basesOf, bodyOfTask, noPull, stepsText } from "./pull-draft";

it("writes what the task says with its criteria as a list", () => {
  expect(bodyOfTask({ body: "만료를 봅니다.\n", criteria: [{ id: "c1", text: "만료를\n판정한다", met: true }, { id: "c2", text: "남긴다", met: false }] })).toBe(
    "만료를 봅니다.\n\n## 완료 조건\n\n- [x] 만료를 판정한다\n- [ ] 남긴다",
  );
  expect(bodyOfTask({ body: "", criteria: [] })).toBe("");
});

it("offers the branch the work began from first, and never its own", () => {
  expect(basesOf(flowOf({ baseBranch: "release", default: "main" }), ["main", "task/x", "old"])).toEqual(["release", "main", "old"]);
});

it("says what keeps a pull request from being made", () => {
  expect(noPull(flowOf({ ahead: 1 }))).toBe("");
  expect(noPull(flowOf({ open: { files: 2 } }))).toBe("");
  expect(noPull(flowOf())).toContain("올릴 변경이 없습니다");
  expect(noPull(flowOf({ branch: "main", ahead: 1 }))).toContain("main 브랜치에서는");
  expect(noPull(flowOf({ branch: "", ahead: 1 }))).toContain("체크아웃한 브랜치가 없습니다");
  expect(noPull(flowOf({ repository: "", ahead: 1 }))).toContain("GitHub 저장소가 아니어서");
});

it("says what will happen", () => {
  expect(stepsText({}, { commit: true, draft: false })).toBe("커밋하고 origin에 올린 뒤 PR을 만듭니다.");
  expect(stepsText({ unpushed: 2 }, { commit: false, draft: true })).toBe("커밋 2개를 origin에 올린 뒤 초안 PR을 만듭니다.");
  expect(stepsText({}, { commit: false, draft: false })).toBe("PR을 만듭니다.");
});
