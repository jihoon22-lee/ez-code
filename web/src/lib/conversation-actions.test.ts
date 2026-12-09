import { describe, expect, test, vi } from "vitest";
import {
  dispositionFilename,
  EXPORT_FEATURE,
  exportCapability,
  exportUrl,
  copiedMessage,
  formatBytes,
  sessionMenuEntries,
  turnMenuEntries,
} from "./conversation-actions";
import type { MenuEntry } from "../ui/action-menu";

const labels = (entries: (MenuEntry | "separator")[]) => entries.map((e) => (e === "separator" ? "—" : e.label));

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

  test("session entries are disabled together when export is unavailable or already running", () => {
    const entries = sessionMenuEntries("k", { available: false, reason: "x" });
    expect(labels(entries)).toEqual([
      "대화 전체 복사 (Markdown)",
      "도구 단계 포함해 전체 복사",
      "—",
      "Markdown 파일로 저장",
      "JSON 파일로 저장 (도구 단계 포함)",
    ]);
    const disabled = (e: (MenuEntry | "separator")[]) =>
      e.filter((x): x is MenuEntry => x !== "separator" && Boolean(x.disabled)).length;
    expect(disabled(entries)).toBe(4);
    expect(disabled(sessionMenuEntries("k", { available: true }, { busy: true }))).toBe(4);
    expect(disabled(sessionMenuEntries("k", { available: true }))).toBe(0);
  });
});

describe("turn menu", () => {
  test("Markdown first, every entry names its format, tool steps only with steps, then range actions", () => {
    const copy = vi.fn();
    const plain = turnMenuEntries(copy, { hasSteps: false });
    expect(labels(plain)).toEqual(["Markdown으로 복사 (제목·코드 서식 유지)", "텍스트로 복사 (서식 없이)"]);
    const full = turnMenuEntries(copy, {
      hasSteps: true,
      onCopyWithQuestion: () => {},
      onCopyFromHere: () => {},
      onSelect: () => {},
    });
    expect(labels(full)).toEqual([
      "Markdown으로 복사 (제목·코드 서식 유지)",
      "텍스트로 복사 (서식 없이)",
      "도구 단계 포함해 복사",
      "—",
      "질문과 함께 복사",
      "여기부터 끝까지 복사 (Markdown)",
      "메시지 선택…",
    ]);
    (full[2] as MenuEntry).onSelect();
    expect(copy).toHaveBeenCalledWith("tools");
    expect(labels(full).join(" ")).not.toContain("턴");
  });
});
