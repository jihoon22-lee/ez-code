// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, provider, session, type Call } from "../../../tests/component-fixture";
import { CONTEXT_USAGE_FEATURE } from "../../lib/context-usage";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { UsageLoadPanel } from "./UsageLoadPanel";

const metrics = { total: 500, input: 200, output: 140, reasoning: 40, cacheRead: 100, cacheWrite: 20, turns: 4 };
const summary = { totals: metrics, buckets: [metrics], coverage: { inProgress: true, sessionsIngested: 1, sessionsTotal: 2 } };
const item = { ...metrics, depth: 0, key: session.key, title: session.title, state: "live",
  context: { used: 250, limit: 1000, ratio: 0.25 }, rollup: { ...metrics, total: 600 }, descendants: 2 };
const device = (n: number) => ({ load: {
  daemonRSSKiB: 5000, heapAllocKiB: 2400, liveStreams: 3, goroutines: n,
  providers: [{ id: "p1", name: "Local", totalSessions: 12, activeSessions: 1, lifecycle: "running", rssKiB: 15000 }],
} });
const context = (measured: number, limit = 1000) => ({
  session: session.key, provider: provider.id, window: { measured, limit, compactionTrigger: 800 }, compactionCount: 2,
  estimatedTotal: 100, buckets: [{ id: "chat", tokens: 70, count: 2 }, { id: "files", tokens: 30, count: 1 }],
});
let answer: (r: Call) => unknown;
const { calls, get, render, click } = componentFixture((r) => {
  const result = answer(r);
  if (result !== undefined) return result;
  if (r.url.endsWith("/context-usage")) return context(700);
  if (r.url.endsWith("/usage")) return device(17);
  if (r.url.includes("/summary?")) return summary;
  if (r.url.includes("/sessions?")) return { rows: [item, { ...item, key: "old", title: "처리 기록", state: "deleted" }] };
});
const measured = { ...provider, capabilities: { ...provider.capabilities, contextUsage: true } };
const show = (active = true, id = "p") => render(<UsageLoadPanel projectId={id} active={active} />);
const reads = (part: string) => calls.filter((r) => r.url.includes(part));
const content = () => document.body.textContent;
beforeEach(() => {
  answer = () => undefined;
  useAppStore.setState({ providers: [measured], features: [CONTEXT_USAGE_FEATURE, "usage-ledger"] });
  useUI.getState().openSession(session.key);
});

it("reads one focused row, prefers the Provider measurement and only opens live sessions", async () => {
  const open = vi.fn();
  const usage = vi.fn();
  useUI.setState({ openSession: open, openUsage: usage });
  await show();
  expect(get("[data-context-usage]").textContent).toContain("자동 압축 지점");
  expect(get("[role=meter]").getAttribute("aria-valuenow")).toBe("70");
  expect(get("[aria-label=구성]").textContent).toContain("대화");
  expect(content()).not.toContain("컨텍스트 창 (마지막 턴)");
  expect(content()).toContain("세션 2개 중 1개 집계됨");
  expect(content()).toContain("서브에이전트 2개 포함");
  expect(content()).toContain("고루틴 17");
  expect(content()).toContain("세션 12 · 실행 1");
  expect(reads("session=")).toHaveLength(1);
  expect(reads("limit=5")).toHaveLength(1);
  const [live, deleted] = document.querySelectorAll<HTMLButtonElement>("ol button");
  expect(deleted.disabled).toBe(true);
  await click(live);
  expect(open).toHaveBeenCalledOnce();
  await act(async () => { live.dispatchEvent(new MouseEvent("auxclick", { button: 1, bubbles: true })); });
  expect(open).toHaveBeenLastCalledWith(session.key, "other");
  await click("프로젝트 사용량 자세히 보기");
  await click("이 세션의 사용량 자세히 보기");
  expect(usage.mock.calls).toEqual([[{ projects: ["p"] }], [{ session: session.key }]]);
});

it("avoids all reads for an inactive panel or a missing project", async () => {
  await show(false);
  expect(calls).toHaveLength(0);
  await show(true, "");
  expect(content()).toContain("프로젝트나 세션을 선택");
  expect(calls).toHaveLength(0);
});

it("cancels reads when hidden and loads the summary immediately on reopening", async () => {
  const held = pending<unknown>();
  answer = ({ url }) => url.includes("/summary?") ? held.promise : undefined;
  await show();
  expect(reads("/summary?")).toHaveLength(1);
  await show(false);
  expect(reads("/summary?")[0].signal?.aborted).toBe(true);
  answer = () => undefined;
  await show();
  await act(async () => { held.resolve(new Response("old", { status: 503 })); });
  expect(reads("/summary?")).toHaveLength(2);
  expect(content()).toContain("세션 2개 중 1개 집계됨");
});

it("does not let older context or load responses overwrite a newer refresh", async () => {
  const delayedLoad = pending<unknown>();
  const delayedContext = pending<unknown>();
  answer = ({ url }) => url.endsWith("/usage") ? delayedLoad.promise : url.endsWith("context-usage") ? delayedContext.promise : undefined;
  await show();
  answer = () => undefined;
  await click("새로고침");
  await act(async () => {
    delayedLoad.resolve(device(11));
    delayedContext.resolve(context(330));
  });
  expect(content()).toContain("고루틴 17");
  expect(get("[role=meter]").getAttribute("aria-valuenow")).toBe("70");
});

it("falls back to the ledger, retries after a run, and never shows a previous process measurement", async () => {
  answer = ({ url }) => url.endsWith("context-usage") ? new Response("읽기 실패", { status: 503 }) : undefined;
  await show();
  expect(content()).toContain("읽기 실패");
  expect(content()).toContain("컨텍스트 창 (마지막 턴)");
  answer = ({ url }) => url.endsWith("context-usage") ? context(930) : undefined;
  await act(async () => useAppStore.getState().upsertSession({ ...session, status: "running" }));
  expect(reads("context-usage")).toHaveLength(1);
  await act(async () => useAppStore.getState().upsertSession(session));
  expect(get("[data-context-usage]").textContent).toContain("93%");
  const reply = pending<unknown>();
  answer = ({ url }) => url.endsWith("context-usage") ? reply.promise : undefined;
  await act(async () => useAppStore.setState({ providers: [{ ...measured, epoch: "new" }] }));
  expect(content()).not.toContain("93%");
  await act(async () => { reply.resolve(context(30, 0)); });
  expect(get("[data-context-usage]").textContent).toContain("한도 알 수 없음");
});

it("does not poll a refusing process until its epoch changes", async () => {
  useAppStore.setState({ providers: [{ ...measured, epoch: "refused" }] });
  answer = ({ url }) => url.endsWith("context-usage") ? new Response(null, { status: 409 }) : undefined;
  await show();
  expect(document.querySelector("[data-context-usage]")).toBeNull();
  await click("새로고침");
  expect(reads("context-usage")).toHaveLength(1);
  answer = () => undefined;
  await act(async () => useAppStore.setState({ providers: [{ ...measured, epoch: "next" }] }));
  expect(reads("context-usage")).toHaveLength(2);
  expect(content()).not.toContain("컨텍스트 창 (마지막 턴)");
});

it("retries only the failed list and shows no usage only after a successful empty response", async () => {
  await show();
  expect(content()).toContain("처리 기록");
  answer = ({ url }) => url.includes("limit=5") ? new Response(null, { status: 503 }) : undefined;
  await show(true, "other");
  expect(content()).not.toContain("처리 기록");
  expect(content()).not.toContain("기록된 사용량이 없습니다");
  expect(content()).toContain("상위 세션 사용량을 불러오지 못했습니다");
  expect(content()).toContain("서브에이전트 2개 포함");
  const previous = calls.length;
  answer = ({ url }) => url.includes("limit=5") ? { rows: [] } : undefined;
  await click("상위 세션 다시 확인");
  expect(calls.slice(previous).map((call) => call.url)).toEqual([expect.stringContaining("limit=5")]);
  expect(content()).toContain("기록된 사용량이 없습니다");
});

it("marks cached results when only a refresh failed", async () => {
  await show();
  answer = ({ url }) => url.includes("limit=5") ? new Response(null, { status: 500 }) : undefined;
  await click("새로고침");
  expect(content()).toContain("이전 조회 결과");
  expect(content()).toContain("처리 기록");
});
