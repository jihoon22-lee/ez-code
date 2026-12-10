import { beforeEach, describe, expect, it, vi } from "vitest";
import { useToasts } from "../store/toast-store";
import { ApiError } from "./api";
import { isRefusal, reportFailure } from "./refusal";

beforeEach(() => {
  vi.useFakeTimers();
  useToasts.setState({ items: [] });
});

describe("reportFailure", () => {
  it("keeps a 409 refusal on screen until it is closed, because its reason must be read", () => {
    const reason = "경로 a.txt는 Git 필터(lfs)를 거칩니다. 터미널의 Git으로 실행하세요.";
    reportFailure("Git push 실패", new ApiError(409, reason));
    vi.advanceTimersByTime(60_000);
    const [item] = useToasts.getState().items;
    expect(item).toMatchObject({ kind: "error", title: "Git push 실패", detail: reason });
  });

  it("lets any other failure expire as before", () => {
    reportFailure("커밋 실패", new ApiError(500, "서버 오류"));
    reportFailure("커밋 실패", new Error("boom"));
    expect(useToasts.getState().items).toHaveLength(2);
    expect(useToasts.getState().items[0].detail).toBe("서버 오류");
    expect(useToasts.getState().items[1].detail).toBeUndefined();
    vi.advanceTimersByTime(6_001);
    expect(useToasts.getState().items).toHaveLength(0);
  });

  it("recognises refusals by status only", () => {
    expect(isRefusal(new ApiError(409, "x"))).toBe(true);
    expect(isRefusal(new ApiError(400, "x"))).toBe(false);
    expect(isRefusal(new Error("x"))).toBe(false);
  });
});
