import { describe, expect, test } from "vitest";
import { mergeDraft } from "./draft-merge";

describe("mergeDraft", () => {
  test("an empty composer takes the restored prompt as it is", () => {
    expect(mergeDraft("", "다시 보낼 요청")).toBe("다시 보낼 요청");
    // Only spaces or blank lines count as empty.
    expect(mergeDraft("  \n", "다시 보낼 요청")).toBe("다시 보낼 요청");
  });

  test("what the user typed since stays, and the restored prompt goes after it", () => {
    expect(mergeDraft("새로 쓰던 메시지", "이전 요청")).toBe("새로 쓰던 메시지\n이전 요청");
  });

  test("the user's own text is never trimmed or reflowed", () => {
    expect(mergeDraft("  들여쓴 줄\n", "이전 요청")).toBe("  들여쓴 줄\n이전 요청");
    expect(mergeDraft("끝에 공백 ", "이전 요청")).toBe("끝에 공백 \n이전 요청");
  });

  test("a prompt already in the composer is not added twice", () => {
    expect(mergeDraft("이전 요청", "이전 요청")).toBe("이전 요청");
    expect(mergeDraft("메모\n이전 요청", "이전 요청")).toBe("메모\n이전 요청");
    expect(mergeDraft("이전 요청\n메모", "이전 요청")).toBe("이전 요청\n메모");
    expect(mergeDraft("  이전 요청  ", "이전 요청")).toBe("  이전 요청  ");
    // Retrying twice leaves one copy.
    const once = mergeDraft("메모", "이전 요청");
    expect(mergeDraft(once, "이전 요청")).toBe(once);
  });

  test("only a whole block counts as already there, not a piece of a longer line", () => {
    expect(mergeDraft("yesterday", "yes")).toBe("yesterday\nyes");
    expect(mergeDraft("이전 요청을 고쳐서", "이전 요청")).toBe("이전 요청을 고쳐서\n이전 요청");
  });

  test("a multi-line prompt counts as there only when all of it is", () => {
    expect(mergeDraft("앞\n첫 줄\n둘째 줄\n뒤", "첫 줄\n둘째 줄")).toBe("앞\n첫 줄\n둘째 줄\n뒤");
    expect(mergeDraft("첫 줄", "첫 줄\n둘째 줄")).toBe("첫 줄\n첫 줄\n둘째 줄");
  });

  test("nothing to restore leaves the composer unchanged", () => {
    expect(mergeDraft("쓰던 메시지", "")).toBe("쓰던 메시지");
    expect(mergeDraft("쓰던 메시지", "  ")).toBe("쓰던 메시지");
  });
});
