import { describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { MediaAssetsPanel } from "./MediaAssetsPanel";

vi.mock("../../lib/api", () => ({
  api: vi.fn().mockResolvedValue({ supported: true, assets: [] }),
  ApiError: class ApiError extends Error {},
}));

describe("MediaAssetsPanel", () => {
  it("prompts to select a session when sessionKey is absent", () => {
    const html = renderToStaticMarkup(<MediaAssetsPanel />);
    expect(html).toContain("세션을 선택하세요");
    expect(html).toContain("OpenCode 2.6.3+");
  });

  it("renders filter tabs when a session is focused", () => {
    const html = renderToStaticMarkup(<MediaAssetsPanel sessionKey="oc263~ses_1" />);
    expect(html).toContain("전체");
    expect(html).toContain("이미지");
    expect(html).toContain("비디오");
    expect(html).toContain("오디오");
    expect(html).toContain("문서");
  });
});
