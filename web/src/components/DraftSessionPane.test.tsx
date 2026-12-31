// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, input, key, project, provider } from "../../tests/component-fixture";
import type { AgentPreset } from "../lib/presets";
import { useAppStore } from "../store/app-store";
import { reloadPresets } from "../store/presets";
import { DraftSessionPane } from "./DraftSessionPane";

const planner: AgentPreset = { id: "r1", name: "계획", provider: "fixture", model: "mock/two", agent: "plan", variant: "", instructions: "", revision: 1, updated: 1 };
const { render, get, writes, button } = componentFixture((call) => (call.url === "/api/presets" ? [planner] : call.url.endsWith("/commands") ? { commands: [] } : undefined));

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

it("says that the first message will not wait for approvals, unless it is one to plan", async () => {
  useAppStore.setState({ projects: [{ ...project, auto: true }], providers: [{ ...provider, askingAgents: ["plan"] }] });
  await render(<DraftSessionPane />);
  expect(document.body.textContent).toContain("묻지 않음");
  const mode = get<HTMLSelectElement>("[aria-label='에이전트 모드 선택']");
  await act(async () => {
    mode.value = "plan";
    mode.dispatchEvent(new Event("change", { bubbles: true }));
  });
  expect(document.body.textContent).not.toContain("묻지 않음");
});

it("blocks an oversized first message before creating a session", async () => {
  await render(<DraftSessionPane />);
  const field = get<HTMLTextAreaElement>("textarea");
  await input(field, "한".repeat(88_000));
  expect(button("세션 시작 및 전송").disabled).toBe(true);
  expect(document.body.textContent).toContain("1,856바이트 초과");
  await key(field, "Enter");
  expect(writes().filter((c) => c.url.endsWith("/sessions"))).toHaveLength(0);
  expect(field.value.length).toBe(88_000);
  await input(field, "a".repeat(88_000));
  expect(button("세션 시작 및 전송").disabled).toBe(false);
});
