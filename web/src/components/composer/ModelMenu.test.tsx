// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { choose, closeMenu, componentFixture, key, openMenu, provider, session } from "../../../tests/component-fixture";
import type { Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { ModelMenu } from "./ModelMenu";

let speedFails = false;
let queriedAt = 0;
const { calls, writes, get, render } = componentFixture(({ url, method }) => {
  if (url.endsWith("/bench/status")) return { state: "configured", enabled: true, port: 23456 };
  if (url.includes("/bench/results?")) return { state: "empty", enabled: true, results: [], port: 23456, queriedAt };
  if (url.endsWith("/speed") && speedFails) return new Response("이 모델은 빠른 응답을 지원하지 않습니다.", { status: 409 });
  if (method !== "GET") return new Response(null, { status: 204 });
});
const real = { ...provider, defaultModel: "mock/two" };
const omp: Provider = { ...provider, protocol: "omp-acp" };
const show = (props: Partial<Parameters<typeof ModelMenu>[0]> = {}) =>
  render(<ModelMenu session={session} provider={real} running={false} offline={false} {...props} />);
const trigger = () => get<HTMLButtonElement>("[data-model]");
const entry = (id: string) => get(`[data-menu-id="${id}"]`);
async function unfold(id: string) {
  await openMenu(trigger());
  entry(id).focus();
  await key(entry(id), "ArrowRight");
  return Array.from(document.querySelectorAll<HTMLElement>("[role=menu]")).at(-1)!;
}
beforeEach(() => {
  speedFails = false;
  queriedAt = Date.now();
  useAppStore.setState({ features: [] });
});

it("names the Provider, the model and what is not the default, and the whole ID on hover", async () => {
  await show();
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · one");
  expect(trigger().title).toBe("Local · mock/one");
  await show({ session: { ...session, variant: "high" } });
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · one · high");
  expect(trigger().textContent).toContain("· high");
  // OpenCode reports its own default under this name.
  await show({ session: { ...session, variant: "default" } });
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · one");
  await show({ session: { ...session, model: "" } });
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · two");
});

it("sets the model and how hard it thinks, and leaves that alone when the same model is chosen", async () => {
  await show({ session: { ...session, variant: "high" } });
  const models = (await openMenu(trigger())).slice(1);
  expect(models.map((el) => [el.textContent, el.getAttribute("aria-current")])).toEqual([["mock/one", "true"], ["mock/two기본 모델", null]]);
  await closeMenu();
  await choose(trigger(), "mock/one");
  expect(writes()).toEqual([]);
  await choose(trigger(), "mock/two");
  expect(writes()).toMatchObject([{ url: "/api/sessions/fixture~ses_1/composer", method: "PATCH", body: {
    project: "p", workspace: "w", epoch: "ep", generation: "gen", field: "model", value: "mock/two", variant: "",
  } }]);
  const efforts = await unfold("effort");
  expect(entry("effort").textContent).toBe("추론: high");
  const choices = Array.from(efforts.querySelectorAll<HTMLElement>("[role=menuitem]"));
  expect(choices.map((el) => [el.textContent, el.getAttribute("aria-current")])).toEqual([["기본", null], ["low", null], ["high", "true"]]);
  await act(async () => { choices[1].click(); });
  expect(writes()[1].body).toMatchObject({ field: "model", value: "mock/one", variant: "low" });
});

it("opens during a run, says that the choices have to wait, and still shows the benchmarks", async () => {
  useAppStore.setState({ features: ["provider-catalog-v1"] });
  await show({ running: true });
  expect(trigger().disabled).toBe(false);
  const entries = await openMenu(trigger());
  // As the name of the menu, which is read out even where nothing in it can be chosen.
  expect(get("[role=menu]").getAttribute("aria-label")).toBe("모델과 설정은 실행이 끝나면 바꿀 수 있습니다");
  expect(entries.map((el) => [el.textContent, el.hasAttribute("data-disabled")])).toEqual([
    ["추론: 기본", true], ["벤치마크: 결과 없음", false], ["mock/one", true], ["mock/two기본 모델", true],
  ]);
  await act(async () => { entry("bench").click(); });
  expect(get("[role=dialog]").textContent).toContain("벤치마크 결과");
});

it("opens for the benchmarks alone while the Provider is off", async () => {
  await show({ offline: true });
  expect(trigger().disabled).toBe(true);
  useAppStore.setState({ features: ["provider-catalog-v1"] });
  await show({ offline: true });
  expect(trigger().disabled).toBe(false);
  const entries = await openMenu(trigger());
  expect(get("[role=menu]").getAttribute("aria-label")).toBe("모델과 설정은 Provider를 켜야 바꿀 수 있습니다");
  expect(entries.map((el) => [el.textContent, el.hasAttribute("data-disabled")])).toEqual([
    ["추론: 기본", true], ["벤치마크: 결과 없음", false], ["mock/one", true], ["mock/two기본 모델", true],
  ]);
});

it("offers how hard an agent thinks that has no choice of models", async () => {
  const fixed = { ...real, capabilities: { ...real.capabilities, modelSelection: false }, models: ["gemini/default"], variants: { "gemini/default": ["low", "high"] } };
  await show({ provider: fixed, session: { ...session, model: "gemini/default", variant: "high" } });
  expect(trigger().textContent).toBe("Local· high");
  expect(trigger().getAttribute("aria-label")).toBe("추론: Local · high");
  expect(trigger().title).toBe("Local · high");
  const entries = await openMenu(trigger());
  expect(entries.map((el) => el.textContent)).toEqual(["추론: high"]);
  expect(get("[role=menu]").textContent).toContain("Local의 설정");
  await closeMenu();
  const low = (await unfold("effort")).querySelectorAll<HTMLElement>("[role=menuitem]")[1]!;
  await act(async () => { low.click(); });
  expect(writes().at(-1)!.body).toMatchObject({ field: "model", value: "gemini/default", variant: "low" });
});

it("asks for the benchmarks of the effort that is really set, and again when they are old", async () => {
  useAppStore.setState({ features: ["provider-catalog-v1"] });
  queriedAt = Date.now() - 60_000;
  const reads = () => calls.filter(({ url }) => url.includes("/bench/results?")).map(({ url }) => new URL(url, "http://x").searchParams.get("thinking"));
  await show({ session: { ...session, variant: "default" } });
  expect(reads()).toEqual([null]);
  await openMenu(trigger());
  await act(async () => { entry("bench").click(); });
  expect(reads()).toEqual([null, null]);
  await show({ session: { ...session, variant: "high" } });
  expect(reads().at(-1)).toBe("high");
});

it("does not ask for benchmarks where there are none to have", async () => {
  await show();
  useAppStore.setState({ features: ["provider-catalog-v1"] });
  const fixed = { ...real, capabilities: { ...real.capabilities, modelSelection: false } };
  await show({ provider: fixed, session: { ...session, model: "gemini/default" } });
  expect(calls).toEqual([]);
  // A CLI that has no choice of model lists one stand-in, which is no name.
  expect(get("[data-model]").textContent).toBe("Local");
  expect(document.querySelector("button")).toBeNull();
});

it("does not claim a speed before one is chosen here, and names one that is not the usual", async () => {
  useAppStore.setState({ features: ["provider-multimodal-v101"] });
  await show({ provider: omp });
  const speeds = async () => Array.from((await unfold("speed")).querySelectorAll<HTMLElement>("[role=menuitem]"));
  const chooseFast = async () => {
    const fast = (await speeds())[1];
    await act(async () => { fast.click(); });
  };
  expect((await speeds()).map((el) => [el.textContent, el.getAttribute("aria-current")])).toEqual([["표준", null], ["Fast", null], ["Ultrafast", null]]);
  expect(entry("speed").textContent).toBe("속도");
  await closeMenu();
  speedFails = true;
  await chooseFast();
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "error", detail: "이 모델은 빠른 응답을 지원하지 않습니다." });
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · one");
  speedFails = false;
  await chooseFast();
  expect(writes().at(-1)).toMatchObject({ url: "/api/sessions/fixture~ses_1/speed", body: { tier: "fast" } });
  expect(trigger().getAttribute("aria-label")).toBe("모델: Local · one · Fast");
  await show({ provider: real });
  await openMenu(trigger());
  expect(document.querySelector('[data-menu-id="speed"]')).toBeNull();
});
