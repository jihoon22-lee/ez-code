import { describe, expect, it } from "vitest";
import { upsert, type Session } from "./state";
describe("통합 세션 목록", () => {
  it("두 Provider가 같은 Native ID를 쓸 때 각각 유지하고 재생한 갱신은 한 번 반영한다", () => {
    const first: Session = {
      key: "one~id",
      project: "demo",
      native: "id",
      provider: "one",
      title: "데모",
      status: "busy",
      updated: 1,
      agent: "build",
    };
    const second = { ...first, key: "two~id", provider: "two" };
    const next = { ...first, status: "idle", updated: 2 };
    expect(upsert(upsert([first, second], next), next)).toEqual([next, second]);
  });
});
