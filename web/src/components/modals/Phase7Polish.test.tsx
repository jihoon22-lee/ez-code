// @vitest-environment happy-dom
import { describe, expect, it } from "vitest";
import { componentFixture } from "../../../tests/component-fixture";
import { ensureLocaleLoaded } from "../../lib/i18n";
import { applyDocumentPreferences, useUI } from "../../store/ui-store";
import { SettingsModal } from "./SettingsModal";
import { ShortcutsModal } from "./ShortcutsModal";

describe("Phase 7 polish: high-contrast theme and shortcuts modal", () => {
  const { render, click } = componentFixture((req) => {
    if (req.url.endsWith("/auth/browsers")) return { current: "b1", browsers: [] };
    if (req.url.includes("/api/system/updates")) {
      return { currentVersion: "v0.14.0", productVersion: "0.14.0", draining: false, ready: true, blockers: [], detachedTerminals: 0, detachedSupported: true, stagedReleases: [] };
    }
    return {};
  });

  it("selects high-contrast theme and opens the shortcuts cheat sheet from Settings", async () => {
    useUI.setState({ settingsOpen: true, shortcutsOpen: false, theme: "dark", locale: "ko" });
    await render(
      <>
        <SettingsModal />
        <ShortcutsModal />
      </>,
    );

    await click("고대비");
    expect(useUI.getState().theme).toBe("high-contrast");
    applyDocumentPreferences("high-contrast", false, "ko");
    expect(document.documentElement.dataset.theme).toBe("high-contrast");

    await click("전체 단축키 치트시트 (?)");
    expect(useUI.getState().settingsOpen).toBe(false);
    expect(useUI.getState().shortcutsOpen).toBe(true);
    expect(document.body.textContent).toContain("탐색 · 검색");
    expect(document.body.textContent).toContain("하단에 도킹");
  });

  it("renders ShortcutsModal cleanly in English", async () => {
    await ensureLocaleLoaded("en");
    useUI.setState({ shortcutsOpen: true, locale: "en" });
    await render(<ShortcutsModal />);
    expect(document.body.textContent).toContain("Keyboard Shortcuts");
    expect(document.body.textContent).toContain("Navigation & Search");
    expect(document.body.textContent).toContain("Toggle Split Pane");
  });
});
