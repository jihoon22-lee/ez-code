// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { choose, componentFixture, input, key, pending, project, provider, session } from "../../../tests/component-fixture";
import type { UsageDimension, UsageSessionRow, UsageSummary } from "../../lib/usage-api";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { UsageView } from "./UsageView";

const performance = {
  timedTurns: 5, liveTurns: 3, avgTtftMs: 160, avgTtfaMs: 2200, p50TtftMs: 150,
  genTokPerSec: 48, estTokPerSec: 40, totalDurationMs: 15000, toolDurationMs: 3000, modelDurationMs: 12000,
};
const usage = {
  total: 500, input: 200, output: 140, reasoning: 40, cacheRead: 100, cacheWrite: 20,
  turns: 5, pricedTurns: 3, cost: 0.02, performance,
};
const item: UsageSessionRow = {
  ...usage, key: session.key, title: "첫 대화", project: "p", projectName: project.name, workspace: "w",
  provider: provider.id, providerName: provider.name, depth: 0, models: ["mock/one", "mock/two"], state: "live",
  first: 100, last: Date.now(), context: { used: 480, limit: 1000, ratio: 0.48 },
};
function summary(url: string): UsageSummary {
  const query = new URL(url, "http://localhost").searchParams;
  const to = query.get("to")!;
  const from = query.get("from")!;
  const by = query.get("by") as UsageDimension;
  const totals = { ...usage, sessions: 1 };
  const group = (key: string, label: string) => ({ key, label, ...totals });
  const modelId = "lab/테스트 모델/A +#";
  const breakdowns: UsageSummary["breakdowns"] = {
    ...(by === "provider_model" && { provider_model: [{
      ...group("opaque", "Lab · " + modelId), modelId, providerId: "lab-pi",
    }] }),
    project: [group("p", project.name)], workspace: [group("w", "main")],
    provider: [group(provider.id, provider.name)], model: [group("mock/one", "one")],
  };
  return {
    range: {
      from, to, tz: "UTC", bucket: "day", by, weekStart: "monday",
      previousFrom: "2026-01-01", previousStart: 1000, start: Date.parse(from), end: Date.parse(to) + 86400000,
    },
    totals, previous: { ...totals, total: 250, cost: 0.04 },
    breakdowns, buckets: [{ ...totals, key: to, start: Date.parse(to), groups: breakdowns[by] ?? [] }],
    coverage: { sessionsTotal: 3, sessionsIngested: 1, sessionsOffline: 1, sessionsUnreadable: 1, oldestIngested: 900, inProgress: false },
  };
}
const spent = { limitUsd: 5, reportedUsd: 1, estimatedUsd: 0, totalUsd: 1, ratio: 0.2, state: "ok", estimate: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, partial: false } };
const budget = { scope: "global", budget: { scope: "global", dailyUsd: 5, monthlyUsd: 20, warnPct: 80, pauseAutoOnCap: true, updated: 1 }, daily: spent, monthly: spent, state: "ok", autoPaused: false };
let summaryResponse: (url: string) => unknown;
let rows: UsageSessionRow[];
let next: string;
const { calls, render, get, click, button } = componentFixture(({ url }) => {
  if (url.includes("/usage/summary?")) return summaryResponse(url);
  if (url.includes("/usage/sessions?")) return { rows, next };
  if (url.includes("/budget/status")) return budget;
  if (url.endsWith("/pricing")) return { items: [] };
  if (url.endsWith("/quota")) return { supported: true, reports: [{ label: "로컬 한도", usedPercent: 42 }] };
});
const screen = () => document.body.textContent;
const perf = () => get("[data-usage-performance]").textContent;
const latest = () => calls.filter((c) => c.url.includes("/summary?")).at(-1)!;
const section = (label: string) => get(`[aria-label="${label}"]`);
const tableSearch = () => get<HTMLInputElement>('input[aria-label="세션 검색"]');
function narrowScreen() {
  const match = window.matchMedia.bind(window);
  vi.spyOn(window, "matchMedia").mockImplementation((query) => {
    const result = match(query);
    Object.defineProperty(result, "matches", { value: false });
    return result;
  });
}
beforeEach(() => {
  summaryResponse = summary;
  rows = [item];
  next = "";
  useAppStore.setState({ features: ["usage-ledger"] });
});

it("keeps performance, cost and ledger coverage on the same range and separates speed estimates", async () => {
  await render(<UsageView />);
  expect(screen()).toContain("세션 3개 중 1개 집계됨");
  expect(screen()).toContain("오프라인 1개 제외");
  expect(screen()).toContain("읽지 못한 세션 1개 제외");
  expect(perf()).toContain("48.0 tok/s");
  expect(perf()).toContain("~40.0 tok/s");
  expect(perf()).toContain("2.20s");
  expect(perf()).toContain("150ms");
  await click(button("Provider", section("성능 비교 기준")));
  await click(button("TTFT", section("성능 추이 지표")));
  expect(section("기간별 성능 추이 차트").textContent).toContain("150ms");
  await click(button("비용", section("지표")));
  await click(button("모델", section("분류 기준")));
  expect(latest().url).toContain("by=model");
  expect(screen()).toContain("모델별 누적");
  await click(button("출력", section("지표")));
  await click(button("캐시", section("지표")));
  summaryResponse = (url) => {
    const result = summary(url);
    result.totals.performance = { timedTurns: 5, estTokPerSec: 21.3 };
    result.totals.pricedTurns = 0;
    result.previous.pricedTurns = 0;
    return result;
  };
  await click("새로고침");
  expect(perf()).toContain("생성 속도 (추정)");
  expect(perf()).toContain("~21.3 tok/s");
  expect(perf()).toContain("N/A");
  expect(screen()).toContain("가격 정보가 없습니다");
});

it("ignores late answers for another date, retries a missing ledger and distinguishes a real empty result", async () => {
  const older = pending<UsageSummary>();
  summaryResponse = () => new Response(null, { status: 404 });
  await render(<UsageView />);
  expect(screen()).toContain("기록을 지원하지 않는 Daemon");
  summaryResponse = () => older.promise;
  await click("다시 시도");
  const stale = latest();
  summaryResponse = (url) => {
    const result = summary(url);
    result.totals.turns = 0;
    result.coverage.oldestIngested = undefined;
    result.coverage.inProgress = true;
    return result;
  };
  await click("오늘");
  expect(stale.signal?.aborted).toBe(true);
  await act(async () => older.resolve(summary(stale.url)));
  expect(screen()).toContain("아직 집계된 사용량이 없습니다");
  expect(document.querySelector("[data-usage-performance]")).toBeNull();
  summaryResponse = summary;
  await click("7일");
  await click("직접 지정");
  const start = get<HTMLInputElement>('[aria-label="시작일"]');
  await input(start, "2020-01-01");
  const params = new URL(latest().url, "http://localhost").searchParams;
  expect(Date.parse(params.get("to")!) - Date.parse(params.get("from")!)).toBe(730 * 86400000);
  expect(screen()).toContain(item.title);
});

it("clears rows when a provider changes stores even when ledger totals and session keys are the same", async () => {
  await render(<UsageView />);
  expect(screen()).toContain("첫 대화");
  const other = pending<UsageSummary>();
  summaryResponse = () => other.promise;
  rows = [{ ...item, title: "다른 기록" }];
  await act(async () => {
    useAppStore.setState({ providers: [{ ...provider, storageScope: "c".repeat(64) }] });
  });
  expect(screen()).not.toContain("첫 대화");
  await act(async () => other.resolve(summary(latest().url)));
  expect(screen()).toContain("다른 기록");
  expect(screen()).not.toContain("첫 대화");
});

it("keeps descendants with their root across pages and exports only filtered records with a partial marker", async () => {
  rows = [
    { ...item, descendants: 1, rollup: { ...usage, total: 1200 } },
    { ...item, depth: 1, key: "fixture~child", parent: item.key, title: "선택한 자식" },
    ...Array.from({ length: 50 }, (_, n) => ({ ...item, key: "fixture~past" + n, title: "이전 " + n })),
  ];
  next = "more";
  let exported: Blob | undefined;
  const save = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
  vi.spyOn(URL, "createObjectURL").mockImplementation((blob) => { exported = blob as Blob; return "blob:fixture"; });
  await render(<UsageView />);
  expect(screen()).toContain("표에는 일부만 표시");
  expect(calls.filter((c) => c.url.includes("/usage/sessions?"))).toHaveLength(8);
  expect(get(`[aria-label="세션별 사용량"] tbody`).children).toHaveLength(50);
  await click("첫 대화의 서브에이전트 1개 펼치기");
  expect(get(`[aria-label="세션별 사용량"] tbody`).children).toHaveLength(51);
  await click("다음 페이지");
  expect(get(`[aria-label="세션별 사용량"] tbody`).children).toHaveLength(1);
  await click("이전 페이지");
  await click(button("합계", get(`[aria-label="세션별 사용량"] thead`)));
  expect(get('th[aria-sort="ascending"]').textContent).toContain("합계");
  await input(tableSearch(), "없음");
  expect(screen()).toContain("검색과 일치하는 세션이 없습니다");
  await input(tableSearch(), "선택한 자식");
  expect(screen()).toContain("첫 대화");
  expect(screen()).toContain("선택한 자식");
  await click("CSV 내보내기");
  expect(save).toHaveBeenCalledOnce();
  expect((save.mock.instances[0] as HTMLAnchorElement).download).toMatch(/-partial\.csv$/);
  const text = await exported!.text();
  expect(text).toContain("선택한 자식");
  expect(text).not.toContain("이전 1");
});

it("shows mobile rollups and quota without turning deleted and unavailable rows into links", async () => {
  narrowScreen();
  useAppStore.setState({ providers: [{ ...provider, protocol: "omp-acp" }], features: ["usage-ledger", "provider-ux-v101"] });
  rows.push(
    { ...item, key: "deleted", state: "deleted", title: "옛 기록", context: undefined, models: [] },
    { ...item, key: "offline", state: "unavailable", title: "꺼진 세션", context: { used: 30 }, fork: "fixture~source" },
    { ...item, key: "archived", title: "보관", archived: true },
  );
  await render(<UsageView />);
  expect(screen()).toContain("로컬 한도");
  expect(screen()).toContain("삭제된 세션");
  expect(screen()).toContain("보관됨");
  expect(document.querySelector('[aria-label="옛 기록 열기"]')).toBeNull();
  expect(document.querySelector('[aria-label="꺼진 세션 열기"]')).toBeNull();
  await click("내림차순 (눌러서 오름차순)");
  expect(button("오름차순 (눌러서 내림차순)")).toBeTruthy();
  await key(section("첫 대화 열기"), "Enter");
  expect(useUI.getState().layout.left.active).toBe(item.key);
});

const asked = (endpoint: string) => new URL(calls.filter((c) => c.url.includes("/usage/" + endpoint + "?")).at(-1)!.url, "http://localhost").searchParams;

it("counts one session with its sub-agents, and all again from there", async () => {
  rows = [
    { ...item, descendants: 1, rollup: { ...usage, total: 1200 } },
    { ...item, depth: 1, key: "fixture~child", parent: item.key, title: "맡긴 일" },
  ];
  useUI.getState().openUsage({ session: item.key, budget: true });
  await render(<UsageView />);
  for (const endpoint of ["summary", "sessions"]) expect(asked(endpoint).get("session")).toBe(item.key);
  // There is one Project: nothing to tell apart by it.
  expect(asked("summary").get("by")).toBe("model");
  expect(section("분류 기준").textContent).not.toContain("프로젝트");
  expect(screen()).not.toContain("프로젝트 비중");
  expect(screen()).toContain("맡긴 일");
  await click("첫 대화의 서브에이전트 1개 접기");
  expect(screen()).not.toContain("맡긴 일");
  await input(tableSearch(), "없음");
  await click(`${session.title}의 사용량만 표시 중. 모든 사용량 보기`);
  expect(useUI.getState().usageOf).toEqual({ projects: [], budget: true });
  expect(asked("summary").get("session")).toBeNull();
  expect(asked("summary").get("by")).toBe("project");
  // What was looked for among its sub-agents is not looked for among all.
  expect(tableSearch().value).toBe("");
  expect(screen()).not.toContain("맡긴 일");
});

it("names a session that is not listed any more by its record", async () => {
  rows = [{ ...item, key: "fixture~old", title: "지난 대화", state: "deleted" }];
  const held = pending<UsageSummary>();
  summaryResponse = () => held.promise;
  useUI.getState().openUsage({ session: "fixture~old" });
  await render(<UsageView />);
  expect(screen()).toContain("목록에 없는 세션");
  await act(async () => held.resolve(summary(latest().url)));
  expect(button("지난 대화의 사용량만 표시 중. 모든 사용량 보기")).toBeTruthy();
});

it("counts the Projects it was opened for, and keeps what is chosen with the screen", async () => {
  const other = { ...project, id: "p2", name: "비교" };
  useAppStore.setState({ projects: [project, other] });
  useUI.getState().openUsage({ projects: ["p", "gone"] });
  await render(<UsageView />);
  expect(asked("summary").get("project")).toBe("p");
  await choose(section("프로젝트 필터: 팀 노트"), "비교");
  expect(useUI.getState().usageOf.projects).toEqual(["p", "p2"]);
  expect(asked("summary").get("project")).toBe("p,p2");
});

it("has the budget on top when it is about that, and keeps what is typed there when it moves", async () => {
  useAppStore.setState({ features: ["usage-ledger", "budget-v1"] });
  useUI.getState().openUsage({ budget: true });
  await render(<UsageView />);
  const budget = () => section("개인 지출 예산 및 추정 단가");
  const filter = section("사용량 필터");
  expect(budget().compareDocumentPosition(filter) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  await click("예산 설정");
  const typed = budget().querySelector("input")!;
  await input(typed, "7");
  await act(async () => useUI.getState().openUsage());
  expect(budget().compareDocumentPosition(filter) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy();
  expect(budget().querySelector("input")).toBe(typed);
  expect(typed.value).toBe("7");
});

it("offers pair filters only on supporting daemons and sends both exact IDs to both reads", async () => {
  await render(<UsageView />);
  expect(section("분류 기준").textContent).not.toContain("조합");
  await act(async () => useAppStore.setState({ features: ["usage-ledger", "usage-provider-model-v1"] }));
  await key(button("Provider", section("분류 기준")), "ArrowRight");
  expect(latest().url).toContain("by=provider_model");
  expect(perf()).toContain("Lab · lab/테스트 모델/A +#");
  const select = get<HTMLSelectElement>("select");
  await act(async () => {
    select.value = "opaque";
    select.dispatchEvent(new Event("change", { bubbles: true }));
  });
  for (const endpoint of ["summary", "sessions"]) {
    const call = calls.filter((c) => c.url.includes("/usage/" + endpoint + "?")).at(-1)!;
    const params = new URL(call.url, "http://localhost").searchParams;
    expect(params.get("providerId")).toBe("lab-pi");
    expect(params.get("modelId")).toBe("lab/테스트 모델/A +#");
  }
  await click(button("모델", section("분류 기준")));
  expect(latest().url).not.toContain("modelId");
});
