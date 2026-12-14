import { describe, expect, it } from "vitest";
import { pendingOffersResend, pendingStatusLabel } from "./pending-status";

describe("pending prompt status", () => {
  it("keeps checking delivery while the receipt is uncertain, even once history was read without it", () => {
    expect(pendingStatusLabel("uncertain", false, false)).toBe("전달 확인 중…");
    expect(pendingStatusLabel("uncertain", false, true)).toContain("전달 확인 중");
    expect(pendingStatusLabel("uncertain", false, true)).not.toContain("처리하지 않았을 수");
  });

  it("says that nothing more can be told once the Daemon no longer follows an uncertain send", () => {
    expect(pendingStatusLabel("uncertain", false, false, undefined, { unresolved: true })).toBe("Provider가 받았는지 확인할 수 없습니다 · 대화 기록을 확인하세요");
    expect(pendingStatusLabel("uncertain", false, true, undefined, { unresolved: true, command: true })).toBe(
      "명령이 실행됐는지 확인할 수 없습니다 · 대화 기록을 확인하세요",
    );
    // A Daemon before prompt-receipt-unresolved-v1 never says so: still checking.
    expect(pendingStatusLabel("uncertain", false, false, undefined, { command: true })).toBe("전달 확인 중…");
    // Only an uncertain send reads so.
    expect(pendingStatusLabel("accepted", false, false, undefined, { unresolved: true })).toBe("전달됨");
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
