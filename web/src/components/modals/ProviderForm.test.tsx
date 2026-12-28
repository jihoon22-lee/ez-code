// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, input, provider } from "../../../tests/component-fixture";
import type { Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { ProviderManagerView } from "./ProviderManagerView";

let refuse = false;
const { writes, render, click } = componentFixture(({ url }) => {
  if (!url.startsWith("/api/providers")) return undefined;
  return refuse ? new Response("같은 CLI가 이미 등록되어 있습니다.", { status: 409 }) : { lifecycle: "running" };
});
const dialog = () => document.querySelector("[role=dialog]")!;
const field = (label: string) =>
  Array.from(dialog().querySelectorAll("label")).find((l) => l.textContent!.startsWith(label))!.querySelector<HTMLInputElement>("input, textarea, select")!;
const pick = (value: string) => act(async () => {
  const list = field("에이전트") as unknown as HTMLSelectElement;
  list.value = value;
  list.dispatchEvent(new Event("change", { bubbles: true }));
});

it("registers a CLI that speaks ACP with its arguments, one a line, and keeps the form when it is refused", async () => {
  useAppStore.setState({ providers: [] });
  await render(<ProviderManagerView />);
  await click("Provider 추가");
  await pick("acp");
  // It runs as the user's own CLI: there is no profile, no config file and no to-do switch to choose.
  expect(dialog().textContent).not.toMatch(/프로필 방식|opencode\.json|할 일 도구|프로젝트 설정/);
  await input(field("Provider ID"), "gemini");
  await input(field("실행 파일"), "/usr/local/bin/gemini");
  await input(field("실행 인자"), "--acp\n\n  two words \n");
  refuse = true;
  await click("등록 및 시작");
  expect(dialog().querySelector("[role=alert]")!.textContent).toBe("같은 CLI가 이미 등록되어 있습니다.");
  refuse = false;
  await click("등록 및 시작");
  const body = writes().at(-1)!.body as Record<string, unknown>;
  expect(body).toMatchObject({ id: "gemini", protocol: "acp", management: "external", executable: "/usr/local/bin/gemini", args: ["--acp", "two words"] });
  for (const key of ["env", "enableProjectConfig", "todoTool", "nativeConfig", "profile"]) expect(body).not.toHaveProperty(key);
  expect(document.querySelector("[role=dialog]")).toBeNull();
});

it("shows a CLI nobody is signed in to, and changes its arguments", async () => {
  const agent: Provider = {
    ...provider, protocol: "acp", name: "Gemini CLI", executable: "/usr/local/bin/gemini", args: ["--acp"], lifecycle: "failed", signInRequired: true,
    error: "이 CLI에 로그인되어 있지 않습니다. 터미널에서 gemini을(를) 실행해 로그인한 뒤 Provider를 다시 시작하세요.",
  };
  useAppStore.setState({ providers: [agent] });
  await render(<ProviderManagerView />);
  expect(document.body.textContent).toContain("로그인 필요");
  expect(document.body.textContent).toContain("터미널에서");
  await click("편집");
  expect(field("실행 인자").value).toBe("--acp");
  await input(field("실행 인자"), "--acp\n--sandbox");
  await click("저장");
  expect(writes().at(-1)).toMatchObject({ method: "PATCH", body: { args: ["--acp", "--sandbox"] } });
});

it("opts a disabled OpenCode profile into the boundary hook without enabling other tools", async () => {
  const external: Provider = { ...provider, protocol: "v2", management: "external", pluginPolicy: "disabled", executable: "/opt/bin/opencode" };
  useAppStore.setState({ providers: [external], features: ["project-scope-v2"] });
  await render(<ProviderManagerView />);
  await click("편집");
  const toggle = dialog().querySelector<HTMLButtonElement>('[role=switch][aria-label="프로젝트 경계 검사만 켜기"]')!;
  expect(toggle.getAttribute("aria-checked")).toBe("false");
  await click(toggle);
  await click("저장");
  expect(writes().at(-1)).toMatchObject({ method: "PATCH", body: { boundaryPlugin: true } });
  expect(writes().at(-1)?.body).not.toHaveProperty("pluginPolicy");
});
