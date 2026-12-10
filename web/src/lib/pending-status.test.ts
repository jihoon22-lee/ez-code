import { describe, expect, it } from "vitest";
import { pendingOffersResend, pendingStatusLabel } from "./pending-status";

describe("pending prompt status", () => {
  it("keeps checking delivery while the receipt is uncertain, even once history was read without it", () => {
    expect(pendingStatusLabel("uncertain", false, false)).toBe("전달 확인 중…");
    expect(pendingStatusLabel("uncertain", false, true)).toContain("전달 확인 중");
    expect(pendingStatusLabel("uncertain", false, true)).not.toContain("처리하지 않았을 수");
  });

  it("offers another send only for an accepted prompt that history lacks", () => {
    expect(pendingOffersResend("accepted", true)).toBe(true);
    // The first copy may still land: a second would go out under a new request ID.
    expect(pendingOffersResend("uncertain", true)).toBe(false);
    expect(pendingOffersResend("accepted", false)).toBe(false);
    expect(pendingOffersResend("failed", true)).toBe(false);
    expect(pendingOffersResend("sending", true)).toBe(false);
  });

  it("says why an accepted prompt is not in history and what a failure was", () => {
    expect(pendingStatusLabel("accepted", false, true)).toContain("대화 기록에 없습니다");
    expect(pendingStatusLabel("failed", false, true, "거절됨")).toBe("전송 실패 · 거절됨");
    expect(pendingStatusLabel("accepted", true, false)).toContain("현재 응답이 끝나면");
    expect(pendingStatusLabel("sending", false, false)).toBe("보내는 중…");
  });
});
