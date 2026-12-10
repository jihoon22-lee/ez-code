import { describe, expect, it } from "vitest";
import { autoRestartNotice, autoRestartWaiting } from "./provider-restart";

const at = (ms: number) => `T${ms}`;

describe("automatic Provider restart", () => {
  it("names the next attempt and its time while waiting", () => {
    const p = { lifecycle: "restarting" as const, restarts: 2, nextRestartAt: 1000 };
    expect(autoRestartWaiting(p)).toBe(true);
    expect(autoRestartNotice(p, at)).toBe("예기치 않게 종료되어 자동으로 다시 시작합니다 · 3번째 시도 T1000");
  });

  it("counts the first attempt from zero restarts", () => {
    expect(autoRestartNotice({ lifecycle: "restarting", nextRestartAt: 5 }, at)).toContain("1번째 시도 T5");
  });

  it("shows the attempt in progress without a time", () => {
    const p = { lifecycle: "restarting" as const, restarts: 1 };
    expect(autoRestartWaiting(p)).toBe(false);
    expect(autoRestartNotice(p, at)).toBe("자동 재시작 중 · 1번째 시도");
  });

  it("says nothing for a manual restart, a running Provider or one at the limit", () => {
    expect(autoRestartNotice({ lifecycle: "restarting" }, at)).toBeNull();
    expect(autoRestartNotice({ lifecycle: "running", restarts: 1 }, at)).toBeNull();
    expect(autoRestartNotice({ lifecycle: "failed", restarts: 5 }, at)).toBeNull();
    expect(autoRestartWaiting({ lifecycle: "failed", restarts: 5 })).toBe(false);
  });
});
