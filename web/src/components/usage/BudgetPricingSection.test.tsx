// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { Composer } from "../Composer";
import { BudgetPricingSection } from "./BudgetPricingSection";

const period = { limitUsd: 5, reportedUsd: 2, estimatedUsd: 4, totalUsd: 6, ratio: 1.2, state: "exceeded",
  estimate: { input: 1, output: 1, cacheRead: 0.5, cacheWrite: 1.5, partial: true } };
const budget = (scope: string, dailyUsd = 5, updated = 1) => ({
  scope, budget: { scope, dailyUsd, monthlyUsd: 20, warnPct: 80, pauseAutoOnCap: true, updated },
  daily: period, monthly: period, state: scope === "global" ? "exceeded" : "ok", autoPaused: scope === "global",
});
const local = { model: "demo", inputPerM: 3, outputPerM: 5, cacheReadPerM: 0, cacheWritePerM: 2, unspecified: ["outputPerM"], updated: 5 };
let respond: (request: Call) => unknown;
let prices: (typeof local)[] = [];
const { calls, writes, render, button, click, get } = componentFixture((req) => {
  const reply = respond(req);
  if (reply !== undefined) return reply;
  if (req.url.endsWith("/pricing")) return { items: prices };
  if (req.url.includes("/budget/status")) return budget(req.url.split("scope=")[1]);
  if (req.url.endsWith("/budget")) return budget(String(req.body.scope), Number(req.body.dailyUsd), 2);
});
beforeEach(() => {
  respond = () => undefined;
  prices = [];
  useAppStore.setState({ features: ["budget-v1", "budget-details-v1"], projects: [project, { ...project, id: "p2", name: "비교" }] });
});
const view = (scope = "global", selected: string[] = []) => render(<BudgetPricingSection scope={scope} selected={selected} />);
const page = () => document.body.textContent;
const daily = () => get<HTMLInputElement>('input[max="1000000"]');
const rate = (label: string) => Array.from(document.querySelectorAll("label")).find((l) => l.textContent === label)!.querySelector("input")!;

it("keeps the known pause when pricing fails, retrying only the price list", async () => {
  respond = ({ url }) => url.endsWith("/pricing") ? new Response("읽기 거절", { status: 503 }) : undefined;
  await view();
  expect(page()).toContain("자동 예약·재시도 일시 중지됨");
  expect(page()).toContain("최근 확인");
  expect(page()).toContain("캐시 쓰기 $1.50");
  expect(page()).toContain("단가 미지정 항목 제외");
  expect(page()).toContain("단가표를 불러오지 못했습니다");
  const previous = calls.length;
  respond = () => undefined;
  await click("단가표 다시 확인");
  expect(calls.slice(previous).map((r) => r.url)).toEqual(["/api/usage/pricing"]);
  expect(page()).toContain("자동 예약·재시도 일시 중지됨");
  expect(writes()).toHaveLength(0);
});

it("keeps rounded percentages below the next warning or pause until the Daemon reports it", async () => {
  respond = ({ url }) => url.endsWith("scope=global") ? {
    ...budget("global"), state: "warning", autoPaused: false,
    daily: { ...period, totalUsd: 4.999, ratio: 0.9998, state: "warning" },
    monthly: { ...period, totalUsd: 15.99, limitUsd: 20, ratio: 0.7995, state: "ok" },
  } : undefined;
  await view();
  expect(page()).toContain("100% 미만");
  expect(page()).toContain("80% 미만");
  expect(page()).not.toContain("한도 도달");
});

it("stores cache reads and writes independently while preserving a budget field and its focus", async () => {
  await view();
  await click("예산 설정");
  await click("로컬 단가표 (0)");
  await input(daily(), "14");
  await input(rate("모델명 또는 접두사"), "team-model");
  await input(rate("입력 단가"), "0");
  await input(rate("캐시 읽기 단가"), "1.25");
  await input(rate("캐시 쓰기 단가"), "3.5");
  const reply = pending<unknown>();
  respond = (r) => r.url.includes("/budget/status") ? reply.promise : undefined;
  await click("단가 추가");
  expect(writes()[0].body).toEqual({ model: "team-model", inputPerM: 0, cacheReadPerM: 1.25, cacheWritePerM: 3.5, expectedUpdated: 0 });
  await act(async () => daily().focus());
  await act(async () => reply.resolve(budget("global")));
  expect(document.activeElement).toBe(daily());
  expect(daily().value).toBe("14");
  await input(rate("모델명 또는 접두사"), "next");
  await input(rate("캐시 쓰기 단가"), "0");
  respond = () => undefined;
  await click("전체 프로젝트 예산 저장");
  expect(writes().at(-1)?.body).toMatchObject({ dailyUsd: 14, scope: "global", expectedUpdated: 1 });
  expect(rate("모델명 또는 접두사").value).toBe("next");
  expect(rate("캐시 쓰기 단가").value).toBe("0");
});

it("never moves a single-project draft into a global budget when selecting a second project", async () => {
  await view("p", ["p"]);
  expect(page()).toContain("전체 프로젝트 예산 한도로");
  await click("예산 설정");
  await input(daily(), "24");
  await view("global", ["p", "p2"]);
  expect(page()).toContain("필터는 2개");
  expect(page()).toContain("모든 프로젝트");
  await click("예산 설정");
  expect(daily().value).toBe("5");
  await input(daily(), "9");
  await click("전체 프로젝트 예산 저장");
  expect(writes()[0].body).toMatchObject({ scope: "global", dailyUsd: 9 });
  await click("팀 노트 이어서 편집");
  expect(daily().value).toBe("24");
  await click("팀 노트 예산 저장");
  expect(writes()[1].body).toMatchObject({ scope: "p", dailyUsd: 24 });
});

it("checks concurrent edits, preserves the draft after a failed refresh and uses the accepted revision", async () => {
  await view("p");
  await click("예산 설정");
  await input(daily(), "14");
  respond = (r) => r.method === "PUT" ? new Response("이전 버전입니다", { status: 409 })
    : r.url.endsWith("scope=p") ? budget("p", 6, 2) : undefined;
  await click("팀 노트 예산 저장");
  expect(daily().value).toBe("14");
  expect(page()).toContain("다른 창에서 예산을 변경");
  expect(button("팀 노트 예산 저장").disabled).toBe(true);
  await click("내 예산 입력 유지");
  respond = (r) => r.url.includes("budget/status") ? new Response(null, { status: 503 }) : undefined;
  await click("금액 새로고침");
  expect(page()).toContain("이전 조회 결과");
  expect(daily().value).toBe("14");
  expect(button("팀 노트 예산 저장").disabled).toBe(true);
  respond = (r) => r.url.endsWith("scope=p") ? budget("p", 6, 2) : undefined;
  await click("팀 노트 예산 다시 확인");
  await click("팀 노트 예산 저장");
  expect(writes().at(-1)?.body).toMatchObject({ expectedUpdated: 2, scope: "p" });
});

it("shows missing values, requires a deliberate update and prevents stale removal", async () => {
  prices = [local];
  await view();
  await click("로컬 단가표 (1)");
  expect(page()).toContain("출력 미지정");
  expect(page()).toContain("캐시 읽기 0");
  await input(rate("모델명 또는 접두사"), "demo");
  await click("저장된 단가 불러오기");
  expect(rate("출력 단가").value).toBe("");
  expect(rate("캐시 읽기 단가").value).toBe("0");
  await input(rate("캐시 쓰기 단가"), "3");
  respond = (r) => {
    if (r.method !== "GET") {
      prices = [{ ...local, updated: 9 }];
      return new Response("다시 확인하세요", { status: 409 });
    }
  };
  await click("단가 수정");
  expect(page()).toContain("다른 창에서 이 단가를 변경");
  expect(rate("캐시 쓰기 단가").value).toBe("3");
  await click("내 입력 유지");
  respond = () => undefined;
  await click("단가 수정");
  expect(writes().at(-1)?.body).toMatchObject({ expectedUpdated: 9, cacheWritePerM: 3 });
  await click("demo 단가 삭제");
  expect(writes().at(-1)?.url).toBe("/api/usage/pricing?model=demo&expectedUpdated=9");
});

it("does not infer that automation paused when the cap only warns", async () => {
  respond = ({ url }) => url.endsWith("scope=global") ? { ...budget("global"), autoPaused: false } : undefined;
  await render(<Composer session={session} provider={provider} />);
  expect(get("[data-budget-notice]").textContent).toContain("자동 실행을 중지하지 않습니다");
  expect(get("[data-budget-notice]").textContent).not.toContain("중지되었습니다");
});

it.each([["global", []], ["p", ["p"]]])("is led to from the notice at the input, about %s", async (scope, projects) => {
  respond = ({ url }) => {
    const asked = url.split("/budget/status?scope=")[1];
    return asked ? { ...budget(asked), state: asked === scope ? "exceeded" : "ok" } : undefined;
  };
  await render(<Composer session={session} provider={provider} />);
  await click("예산 보기");
  expect(useUI.getState()).toMatchObject({ mainView: "usage", usageOf: { projects, budget: true } });
});
