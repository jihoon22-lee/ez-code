import { expect, it } from "vitest";
import { flowOf as flow, pullOf as pull } from "../../../tests/flow-fixture";
import { fullSources, onlyHere, worktreeState } from "./worktree-words";

it("offers to put away what is registered and rests in a state that can be looked at", () => {
  expect(worktreeState({ status: "ready", workspace: "w" })).toEqual({ text: "사용 중", can: true });
  expect(worktreeState({ status: "applied", workspace: "w" }).can).toBe(true);
  expect(worktreeState({ status: "ready" })).toMatchObject({ text: "등록 해제됨", can: false, why: expect.stringContaining("다시 추가") });
  expect(worktreeState({ status: "reclaiming" })).toMatchObject({ can: true, why: expect.stringContaining("다시 정리") });
  for (const status of ["creating", "archived"] as const) expect(worktreeState({ status, workspace: "w" }).can, status).toBe(false);
});

it("counts the open ones of each source as the Daemon does", () => {
  const of = (source: string, n: number, status: "ready" | "archived" = "ready") => Array.from({ length: n }, () => ({ source, status }));
  expect(fullSources([...of("a", 7), ...of("a", 5, "archived"), ...of("b", 8)])).toEqual(["b"]);
});

it("names what is in no other place", () => {
  const left = flow({ open: { files: 2 }, unpushed: 3 });
  expect(onlyHere(left, undefined)).toEqual(["커밋하지 않은 파일 2개", "푸시하지 않은 커밋 3개"]);
  // Merged, and the branch was deleted on GitHub: origin lacks the commits, and nothing is lost.
  expect(onlyHere(left, pull({ state: "merged" }))).toEqual(["커밋하지 않은 파일 2개"]);
  // Work went on after the merge.
  expect(onlyHere(flow({ unpushed: 1, head: "b2" }), pull({ state: "merged" }))).toEqual(["푸시하지 않은 커밋 1개"]);
});
