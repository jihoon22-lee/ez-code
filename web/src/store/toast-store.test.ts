import { beforeEach, describe, expect, it, vi } from "vitest";
import { useToasts } from "./toast-store";

describe("toasts", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    useToasts.setState({ items: [] });
  });

  it("a toast with the key of an earlier one replaces it instead of stacking", () => {
    const { push, update } = useToasts.getState();
    const first = push({ kind: "info", title: "불러오는 중", key: "conversation:a" }, true);
    update(first, { kind: "success", title: "저장했습니다" });
    push({ kind: "success", title: "다른 세션", key: "conversation:b" });
    push({ kind: "info", title: "다시 불러오는 중", key: "conversation:a" }, true);
    expect(useToasts.getState().items.map((t) => t.title)).toEqual(["다른 세션", "다시 불러오는 중"]);
    // The replaced toast's timer does not take the new one away.
    vi.advanceTimersByTime(10_000);
    expect(useToasts.getState().items.map((t) => t.title)).toEqual(["다시 불러오는 중"]);
  });

  it("toasts without a key still stack", () => {
    const { push } = useToasts.getState();
    push({ kind: "success", title: "A" });
    push({ kind: "success", title: "A" });
    expect(useToasts.getState().items).toHaveLength(2);
  });
});
