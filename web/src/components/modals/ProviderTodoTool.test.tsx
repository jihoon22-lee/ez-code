// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, input, provider } from "../../../tests/component-fixture";
import type { Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { ProviderManagerView } from "./ProviderManagerView";

const { writes, render, click } = componentFixture(({ url }) => (url.startsWith("/api/providers") ? { lifecycle: "running" } : undefined));

const with_ = (todoTool: boolean, on: boolean, reason?: string): Provider => ({
  ...provider, protocol: "v2", todoTool, capabilities: { ...provider.capabilities, todoTool: on, reasons: reason ? { todoTool: reason } : {} },
});
const theSwitch = () =>
  Array.from(document.querySelectorAll("label")).find((n) => n.textContent!.startsWith("할 일 도구"))?.querySelector<HTMLElement>("[role=switch]") ?? null;

it("turns the to-do tool on from the Provider's card and says what is left to do", async () => {
  useAppStore.setState({ providers: [with_(false, false, "꺼져 있어 세션의 진행 단계가 보이지 않습니다.")] });
  await render(<ProviderManagerView />);
  expect(theSwitch()!.getAttribute("aria-checked")).toBe("false");
  expect(document.body.textContent).toContain("꺼져 있어 세션의 진행 단계가 보이지 않습니다.");
  await click(theSwitch()!);
  expect(writes().map((c) => [c.method, c.url, c.body])).toEqual([["PATCH", `/api/providers/${provider.id}`, { todoTool: true }]]);
  await act(async () => useAppStore.setState({ providers: [with_(true, false, "다시 시작하면 켜집니다.")] }));
  expect(theSwitch()!.getAttribute("aria-checked")).toBe("true");
  expect(document.body.textContent).toContain("다시 시작하면 켜집니다.");
  // The user's own file turned it on: the switch shows that and has no say.
  const fixed = with_(false, true, "OpenCode 설정 파일에서 켜 두었습니다.");
  await act(async () => useAppStore.setState({ providers: [{ ...fixed, capabilities: { ...fixed.capabilities, todoToolFixed: true } }] }));
  expect(theSwitch()!.getAttribute("aria-checked")).toBe("true");
  expect((theSwitch() as HTMLButtonElement).disabled).toBe(true);
  // Only OpenCode leaves the tool out unless it is asked for.
  await act(async () => useAppStore.setState({ providers: [{ ...with_(false, true), protocol: "omp-acp" }] }));
  expect(theSwitch()).toBeNull();
});

it("registers a new OpenCode with the tool unless the user turns it off", async () => {
  useAppStore.setState({ providers: [] });
  await render(<ProviderManagerView />);
  await click("Provider 추가");
  await input(document.querySelector<HTMLInputElement>("input[placeholder^='예: team']")!, "team");
  await input(document.querySelector<HTMLInputElement>("input[placeholder='/usr/local/bin/opencode']")!, "/opt/opencode");
  await click(theSwitch()!);
  await click(theSwitch()!);
  await click("등록 및 시작");
  expect(writes().at(-1)!.body).toMatchObject({ id: "team", todoTool: true });
});
