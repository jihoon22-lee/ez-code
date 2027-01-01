// @vitest-environment happy-dom
import { expect, it } from "vitest";
import { componentFixture } from "../../../tests/component-fixture";
import { ensureLocaleLoaded } from "../../lib/i18n";
import { useUI } from "../../store/ui-store";
import { ShortcutsModal } from "./ShortcutsModal";

const { render } = componentFixture();

it("renders ShortcutsModal cleanly in English", async () => {
  await ensureLocaleLoaded("en");
  useUI.setState({ shortcutsOpen: true, locale: "en" });
  await render(<ShortcutsModal />);
  expect(document.body.textContent).toContain("Keyboard Shortcuts");
  expect(document.body.textContent).toContain("Navigation & Search");
  expect(document.body.textContent).toContain("Toggle Split Pane");
});
