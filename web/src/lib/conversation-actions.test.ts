import { describe, expect, test, vi } from "vitest";
import {
  dispositionFilename,
  EXPORT_FEATURE,
  exportCapability,
  exportUrl,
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
    expect(formatBytes(3 * 1024 * 1024 + 200_000)).toBe("3.2MB");
  });
});

describe("capabilities", () => {
  test("an old Daemon or an offline provider disables whole-conversation actions with a reason", () => {
    expect(exportCapability([EXPORT_FEATURE], true)).toEqual({ available: true });
    expect(exportCapability([], true).reason).toContain("Daemon을 업데이트");
    expect(exportCapability([EXPORT_FEATURE], false).reason).toContain("오프라인");
  });

  test("session entries are disabled together when export is unavailable", () => {
    const entries = sessionMenuEntries("k", { available: false, reason: "x" }, { onSelect: () => {} });
    expect(labels(entries)).toEqual([
      "대화 전체 복사",
      "도구 단계 포함해 전체 복사",
      "—",
      "Markdown 파일로 내보내기",
      "JSON 파일로 내보내기",
      "—",
      "선택해서 복사",
    ]);
    const items = entries.filter((e): e is MenuEntry => e !== "separator");
    expect(items.filter((e) => e.disabled).map((e) => e.label)).toHaveLength(4);
    expect(items[items.length - 1].disabled).toBeFalsy();
  });
});

describe("turn menu", () => {
  test("offers tool steps only when the turn has steps, then range actions", () => {
    const copy = vi.fn();
    const plain = turnMenuEntries(copy, { hasSteps: false });
    expect(labels(plain)).toEqual(["텍스트로 복사", "Markdown으로 복사"]);
    const full = turnMenuEntries(copy, { hasSteps: true, onCopyFromHere: () => {}, onSelect: () => {} });
    expect(labels(full)).toEqual(["텍스트로 복사", "Markdown으로 복사", "도구 단계 포함해 복사", "—", "여기부터 끝까지 복사", "여러 메시지 선택"]);
    (full[2] as MenuEntry).onSelect();
    expect(copy).toHaveBeenCalledWith("tools");
  });
});
