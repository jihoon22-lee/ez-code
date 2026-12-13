import { describe, expect, test } from "vitest";
import {
  dispositionFilename,
  EXPORT_FEATURE,
  exportCapability,
  exportUrl,
  copiedMessage,
  formatBytes,
} from "./conversation-actions";


describe("export requests", () => {
  test("builds the export URL with only the options given", () => {
    expect(exportUrl("p~ses_1")).toBe("/api/sessions/p~ses_1/export?format=markdown");
    expect(exportUrl("a/b", { format: "json", tools: true, from: "msg_1", to: "msg_9" })).toBe(
      "/api/sessions/a%2Fb/export?format=json&tools=1&from=msg_1&to=msg_9",
    );
  });

  test("reads the Korean filename from Content-Disposition", () => {
    const header = `attachment; filename="conversation-20261209-1403.md"; filename*=UTF-8''${encodeURIComponent("설치 정리-20261209-1403.md")}`;
    expect(dispositionFilename(header)).toBe("설치 정리-20261209-1403.md");
    expect(dispositionFilename('attachment; filename="a.md"')).toBe("a.md");
    expect(dispositionFilename(null)).toBe("");
  });

  test("formats sizes", () => {
    expect(formatBytes(512)).toBe("512B");
    expect(formatBytes(2048)).toBe("2KB");
    expect(formatBytes(4300)).toBe("4.2KB");
    expect(formatBytes(40_000)).toBe("39KB");
    expect(formatBytes(3 * 1024 * 1024 + 200_000)).toBe("3.2MB");
    expect(formatBytes(48 * 1024 ** 3 + 300 * 1024 ** 2)).toBe("48.3GB");
  });

  test("feedback names what was copied, the format and the size", () => {
    expect(copiedMessage("메시지 3개를", "markdown", 4300)).toBe("메시지 3개를 Markdown으로 복사했습니다 · 4.2KB");
    expect(copiedMessage("응답을", "text", 120)).toBe("응답을 텍스트로 복사했습니다 · 120B");
    expect(copiedMessage("대화 전체를", "tools", 2048)).toBe("대화 전체를 Markdown(도구 단계 포함)으로 복사했습니다 · 2KB");
  });
});

describe("capabilities", () => {
  test("an old Daemon or an offline provider disables whole-conversation actions with a reason", () => {
    expect(exportCapability([EXPORT_FEATURE], true)).toEqual({ available: true });
    expect(exportCapability([], true).reason).toContain("Daemon을 업데이트");
    expect(exportCapability([EXPORT_FEATURE], false).reason).toContain("오프라인");
  });
});

describe("session named in whole-conversation toasts", () => {
  test("quotes the title, truncated, or names an untitled session", async () => {
    const { sessionLabel } = await import("./conversation-actions");
    expect(sessionLabel("라우트 검토")).toBe("‘라우트 검토’");
    expect(sessionLabel("  ")).toBe("‘제목 없는 세션’");
    const long = sessionLabel("가".repeat(60));
    expect(long).toHaveLength(42);
    expect(long.endsWith("…’")).toBe(true);
  });
});
