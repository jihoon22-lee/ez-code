// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, pending, provider } from "../../tests/component-fixture";
import { BenchSummary } from "./BenchSummary";

let status: string;
let respond: (url: string) => unknown;
const { calls, render, get, click } = componentFixture(({ url }) => {
  if (url.endsWith("/bench/status")) return { state: status, enabled: status === "configured", port: 23456 };
  if (url.includes("/bench/results?")) return respond(url);
});
const show = (model = "mock/one", thinking = "") => render(<BenchSummary provider={provider} model={model} thinking={thinking} />);
const reads = () => calls.filter(({ url }) => url.includes("/bench/results?"));
const button = () => get("[data-bench-summary]");

beforeEach(() => {
  status = "configured";
  respond = () => ({ state: "empty", enabled: true, results: [], port: 23456 });
});

it("does not query results for disabled or invalid settings", async () => {
  status = "disabled";
  await show();
  expect(document.querySelector("[data-bench-summary]")).toBeNull();
  expect(reads()).toHaveLength(0);
});

it("distinguishes configuration problems and never silently substitutes a variant", async () => {
  status = "invalid_config";
  await show();
  expect(button().textContent).toContain("설정 오류");
  expect(reads()).toHaveLength(0);
});

it("cancels late answers and rechecks only the active selection once on retry", async () => {
  const old = pending<unknown>();
  respond = () => old.promise;
  await show();
  const first = reads()[0];
  respond = () => ({ state: "unsupported", enabled: true, results: [] });
  await show("mock/one", "high");
  expect(first.signal?.aborted).toBe(true);
  expect(reads()[1].url).toContain("thinking=high");
  await act(async () => old.resolve({ state: "offline", enabled: true }));
  expect(button().textContent).toContain("미지원");
  await click(button());
  await click("다시 조회");
  expect(reads()).toHaveLength(3);
  await show("mock/one", "missing");
  expect(button().textContent).toContain("선택 확인 필요");
  expect(reads()).toHaveLength(3);
});
