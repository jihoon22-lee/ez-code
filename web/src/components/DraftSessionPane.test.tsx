// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, provider } from "../../tests/component-fixture";
import type { AgentPreset } from "../lib/presets";
import { useAppStore } from "../store/app-store";
import { reloadPresets } from "../store/presets";
import { DraftSessionPane } from "./DraftSessionPane";

const planner: AgentPreset = { id: "r1", name: "계획", provider: "fixture", model: "mock/two", agent: "plan", variant: "", instructions: "", revision: 1, updated: 1 };
const { render, get } = componentFixture((call) => (call.url === "/api/presets" ? [planner] : call.url.endsWith("/commands") ? { commands: [] } : undefined));

it("drops the role together with its choices", async () => {
  await render(<DraftSessionPane />);
  await act(reloadPresets);
  const role = () => get("[aria-label^='역할:']").getAttribute("aria-label");
  const model = () => [...document.querySelectorAll("select")].some((s) => s.value === "mock/two");
  await act(async () => void get("[aria-label^='역할:']").dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })));
  await act(async () => [...document.querySelectorAll<HTMLElement>("[role^=menuitem]")].find((item) => item.textContent?.includes("계획"))!.click());
  expect([role(), model()]).toEqual(["역할: 계획, 바꾸기", true]);
  // Another Provider starts: the screen goes back to its usual choices.
  await act(async () => useAppStore.setState({ providers: [provider, { ...provider, id: "second", name: "Second" }] }));
  expect([role(), model()]).toEqual(["역할: 없음, 바꾸기", false]);
});
