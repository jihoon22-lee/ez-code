// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project, provider, session } from "../../tests/component-fixture";
import type { Project, Provider } from "../lib/types";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { ModeMenu } from "./ModeMenu";

const { get, click, render, writes } = componentFixture(() => ({}));
const cli: Provider = { ...provider, askingAgents: ["plan"] };
const plain: Provider = { ...cli, agents: ["omp"], capabilities: { ...cli.capabilities, modeSelection: false } };
const choose = vi.fn();
beforeEach(() => { choose.mockClear(); });
const live = (change: Partial<Project>) => act(async () => useAppStore.setState({ projects: [{ ...project, ...change }] }));
const show = (props: Partial<Parameters<typeof ModeMenu>[0]> = {}) =>
  render(<ModeMenu session={session} provider={cli} running={false} disabled={false} onChoose={choose} {...props} />);
const trigger = () => document.querySelector("button");
async function open() {
  await act(async () => { trigger()!.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, button: 0 })); });
  return Array.from(document.querySelectorAll<HTMLElement>("[role^=menuitem]"));
}

it("offers the modes and the switch, which leads to its question", async () => {
  await show();
  expect(trigger()!.textContent).toBe("build");
  const items = await open();
  expect(items.map((n) => n.textContent)).toEqual(["build", "plan", "묻지 않고 진행이 프로젝트의 모든 세션에 적용됩니다."]);
  expect(items.map((n) => n.getAttribute("aria-current"))).toEqual(["true", null, null]);
  expect(items[2].getAttribute("aria-checked")).toBe("false");
  await click(items[2]);
  expect(useUI.getState().autoProjectId).toBe(project.id);
  expect(writes()).toEqual([]);
  await click((await open())[1]);
  expect(choose).toHaveBeenCalledExactlyOnceWith("plan");
});

it("shows that nothing is asked, and asks again with one press, also while the agent works", async () => {
  await live({ auto: true });
  await show({ running: true });
  expect(trigger()!.textContent).toBe("build·묻지 않음");
  expect(trigger()!.disabled).toBe(false);
  const items = await open();
  expect(get("[role=menu]").getAttribute("aria-label")).toBe("모드는 실행이 끝나면 바꿀 수 있습니다");
  expect(items.map((n) => n.hasAttribute("data-disabled"))).toEqual([true, true, false]);
  expect(items[2].getAttribute("aria-checked")).toBe("true");
  // The heading stays when the run ends, or the modes would move under the pointer.
  await show({ running: false });
  expect(get("[role=menu]").firstElementChild!.textContent).toBe("모드");
  expect(items.map((n) => n.hasAttribute("data-disabled"))).toEqual([false, false, false]);
  await click(items[2]);
  expect(writes()).toHaveLength(1);
  expect(writes()[0].body).toEqual({ auto: false });
});

it("does not say so in a mode that is asked about in any case", async () => {
  await live({ auto: true });
  await show({ session: { ...session, agent: "plan" } });
  expect(trigger()!.textContent).toBe("plan");
  expect((await open())[2].textContent).toBe("묻지 않고 진행이 모드에서는 켜도 계속 묻습니다.");
  await show({ session: { ...session, readOnlyReview: true }, disabled: true });
  expect(trigger()!.textContent).toBe("build");
  expect(trigger()!.disabled).toBe(true);
});

it("stands alone where a Provider has no modes, and only while nothing is asked", async () => {
  await show({ provider: plain, session: { ...session, agent: "omp" } });
  expect(trigger()).toBeNull();
  await live({ auto: true });
  expect(trigger()!.textContent).toBe("묻지 않음");
  const items = await open();
  expect(items.map((n) => n.textContent)).toEqual(["묻지 않고 진행이 프로젝트의 모든 세션에 적용됩니다."]);
  expect(get("[role=menu]").querySelector("[role=separator]")).toBeNull();
});
