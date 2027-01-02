// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, provider, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { ExtensionsPanel } from "./ExtensionsPanel";

const server = { name: "docs", status: "connected", editable: true, definition: { type: "local", command: ["local", "docs"] } };
const skill = { id: "skill-a", name: "summary", description: "내용 요약", editable: true, origin: "managed", content: "절차" };
const ready = {
  online: true, management: { editable: true }, mcp: [server], skills: [skill],
  agents: [{ name: "builder", status: "primary" }, { name: "reader", status: "subagent" }],
  commands: [{ name: "test", description: "검사" }],
  plugins: [{ name: "extra", status: "failed", error: "불러오기 실패" }, { name: "standard", source: "builtin" }],
};
let handle: (c: Call) => unknown;
const { render, button, click, get, calls, writes } = componentFixture(c => {
  const overridden = handle(c);
  if (overridden !== undefined) return overridden;
  if (c.url.includes("/extensions?")) return ready;
  if (c.url.includes("/skills/skill-a?")) return skill;
  if (c.url.endsWith("/tools")) return { tools: [{ name: "info", description: "안내" }], truncated: true, fetchedAt: 1 };
  return {};
});
beforeEach(() => { handle = () => undefined; });
const show = (id = provider.id) => render(<ExtensionsPanel workspaceId="w" providerId={id} />);
const tab = (name: string) => get<HTMLButtonElement>("#extensions-tab-" + name);
const panel = () => get('[role="tabpanel"]');
const select = async (id: string) => {
  const el = get<HTMLSelectElement>("select[aria-label='Provider 선택']");
  await act(async () => {
    el.value = id;
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
};

it("keeps navigation, selection and plugin filtering consistent with the keyboard", async () => {
  await show();
  expect(panel().textContent).toContain("docs");
  await key(tab("mcp"), "ArrowLeft");
  expect(document.activeElement).toBe(tab("plugins"));
  expect(panel().textContent).toContain("불러오기 실패");
  expect(panel().textContent).not.toContain("standard");
  await click("기본 제공 플러그인 1개 보기");
  expect(panel().textContent).toContain("standard");
  await click("기본 제공 플러그인 숨기기");
  const search = get<HTMLInputElement>('[aria-label="확장 검색"]');
  await input(search, "STAND");
  expect(panel().textContent).toContain("standard");
  expect(panel().textContent).not.toContain("extra");
  await input(search, "missing");
  expect(panel().textContent).toContain("일치하는 항목이 없습니다");
  await input(search, "");
  await key(tab("plugins"), "ArrowRight");
  expect(tab("mcp").getAttribute("aria-selected")).toBe("true");
  await click(tab("agents"));
  expect(panel().textContent).toContain("builder기본");
  expect(panel().textContent).toContain("reader하위");
  await click(tab("commands"));
  expect(panel().textContent).toContain("/test");
  expect(writes()).toHaveLength(0);
});

it("separates an initial failure, an incomplete list and a failed refresh", async () => {
  let count = 0;
  handle = () => ++count === 2 ? { ...ready, incomplete: true } : new Response("실패", { status: 503 });
  await render(<ExtensionsPanel />);
  expect(calls).toHaveLength(0);
  await show();
  expect(panel().textContent).toContain("확장 정보를 불러오지 못했습니다");
  await click("다시 시도");
  expect(panel().textContent).toContain("docs");
  await click("다시 불러오기");
  expect(panel().textContent).toContain("이전 상태");
  expect(panel().textContent).toContain("docs");
  handle = () => ({ management: { editable: false }, online: false });
  await click("확장 목록 새로고침");
  expect(panel().textContent).toContain("목록을 볼 수 없습니다");
  expect(document.querySelector('[role="switch"]')).toBeNull();
});

it("reads once when switching to another running provider and never shows a late result", async () => {
  const later = pending<unknown>();
  const fresh = { ...provider, id: "new", name: "fresh", epoch: "second" };
  useAppStore.setState({ providers: [provider, fresh] });
  handle = c => c.url.endsWith("=fixture") ? later.promise : { ...ready, mcp: [{ ...server, name: "next" }] };
  await show();
  await select(fresh.id);
  await act(async () => { later.resolve(ready); });
  expect(panel().textContent).toContain("next");
  expect(panel().textContent).not.toContain("docs");
  expect(calls.filter(c => c.url.endsWith("provider=new"))).toHaveLength(1);
});

it("does not leave a delete action open for a different workspace", async () => {
  await show();
  await click(get("article button[aria-expanded]"));
  await click("삭제");
  expect(get('[role="dialog"]').textContent).toContain("docs");
  await render(<ExtensionsPanel workspaceId="other" providerId={provider.id} />);
  expect(document.querySelector('[role="dialog"]')).toBeNull();
  expect(writes()).toHaveLength(0);
});

it("loads individual tools on demand and refreshes only that server", async () => {
  await show();
  await click(get("article button[aria-expanded]"));
  expect(writes()).toHaveLength(0);
  await click("도구 불러오기");
  expect(panel().textContent).toContain("info");
  expect(panel().textContent).toContain("일부만 표시");
  await click("도구 목록 새로고침");
  expect(writes().map(c => [c.url, c.body])).toEqual([false, true].map(refresh => ["/api/providers/fixture/mcp/docs/tools", { refresh }]));
});

it("asks about affected sessions and sends a confirmed toggle only after the user accepts", async () => {
  handle = c => c.method === "PATCH" && !c.body.confirmation
    ? Response.json({ affected: [{ key: "s", title: "검사 세션", reason: "사용 중" }], confirmation: "yes" }, { status: 409 }) : undefined;
  await show();
  await click("docs 끄기");
  expect(get('[role="dialog"]').textContent).toContain("검사 세션");
  await click("취소");
  expect(writes()).toHaveLength(1);
  await click("docs 끄기");
  await click("끄기");
  expect(writes().map(c => c.body)).toEqual([{ enabled: false }, { enabled: false }, { enabled: false, confirmation: "yes" }]);
});

it("keeps pending apply and restart actions bound to the chosen epoch", async () => {
  handle = c => {
    if (c.url.includes("extensions?")) return { ...ready, apply: { pending: true } };
    if (c.url.endsWith("/apply")) return { apply: { state: "failed", message: "재시작 필요" } };
  };
  await show();
  await click("지금 적용");
  expect(get('[data-testid="extensions-apply-pending"]').textContent).toContain("재시작 필요");
  await click("Provider 다시 시작");
  expect(writes().map(c => [c.url, c.body.epoch])).toEqual([
    ["/api/providers/fixture/extensions/apply", provider.epoch], ["/api/providers/fixture/restart", provider.epoch],
  ]);
});

it("reads a skill in the selected workspace and waits for confirmation before deletion", async () => {
  await show();
  await click(tab("skills"));
  await click(panel().querySelector("button")!);
  expect(get('[role="dialog"]').textContent).toContain(skill.content);
  expect(calls.at(-1)?.url).toContain("/skills/skill-a?workspace=w");
  await click("삭제");
  expect(writes()).toHaveLength(0);
  await click(button("삭제", get('[role="dialog"]')));
  expect(writes()[0]).toMatchObject({ method: "DELETE", url: "/api/providers/fixture/skills/skill-a" });
});

it("keeps a late managed skill from replacing the read-only skill opened next", async () => {
  const first = pending<unknown>();
  const builtin = { ...skill, id: "browser", name: "browser", origin: "builtin", editable: false, content: "기본 내용" };
  handle = c => {
    if (c.url.includes("/extensions?")) return { ...ready, skills: [skill, builtin] };
    if (c.url.includes("/skills/skill-a?")) return first.promise;
    if (c.url.includes("/skills/browser?")) return builtin;
  };
  await show();
  await click(tab("skills"));
  const rows = panel().querySelectorAll<HTMLButtonElement>("li button");
  await click(rows[0]);
  await click(button("닫기", get('[role="dialog"]')));
  await click(rows[1]);
  await act(async () => { first.resolve(skill); });
  const dialog = get('[role="dialog"]');
  expect(dialog.textContent).toContain("기본 내용");
  expect(dialog.textContent).not.toContain("삭제");
  expect(dialog.textContent).not.toContain("편집");
});

it("does not open a skill from the old catalog while reloading, and recovers a partial list", async () => {
  vi.useFakeTimers();
  const reload = pending<unknown>();
  const recheck = pending<unknown>();
  const builtin = { ...skill, id: "builtin", name: "browser", origin: "builtin", editable: false };
  let reads = 0;
  handle = c => {
    if (c.url.includes("/skills/builtin?")) return builtin;
    if (!c.url.includes("/extensions?")) return;
    if (++reads === 1) return { ...ready, skills: [builtin] };
    return reads === 2 ? reload.promise : recheck.promise;
  };
  await show();
  await click(tab("skills"));
  await click("확장 목록 새로고침");
  const old = panel().querySelector("li button") as HTMLButtonElement;
  expect(old.disabled).toBe(true);
  await click(old);
  expect(calls).toHaveLength(2);
  await act(async () => { reload.resolve({ ...ready, skills: [], incomplete: true }); });
  expect(panel().textContent).toContain("불러오는 중");
  await act(async () => { await vi.advanceTimersByTimeAsync(9500); });
  expect(calls).toHaveLength(3);
  expect(calls[2].signal?.aborted).toBe(false);
  await act(async () => { recheck.resolve({ ...ready, skills: [builtin] }); });
  await click(panel().querySelector("li button")!);
  expect(get('[role="dialog"]').textContent).toContain("읽기 전용입니다");
  expect(calls.at(-1)?.url).toContain("/skills/builtin?workspace=w");
  await act(async () => { await vi.advanceTimersByTimeAsync(9500); });
  expect(calls).toHaveLength(4);
  expect(writes()).toHaveLength(0);
});

it("bounds retries for incomplete skills and never polls them on another tab", async () => {
  vi.useFakeTimers();
  handle = () => ({ ...ready, incomplete: true });
  await show();
  const advance = () => act(async () => { await vi.advanceTimersByTimeAsync(3100); });
  await advance();
  expect(calls).toHaveLength(1);
  await click(tab("skills"));
  for (let i = 0; i < 4; i++) await advance();
  expect(calls).toHaveLength(3);
  await click("다시 불러오기");
  await click(tab("agents"));
  await advance();
  expect(calls).toHaveLength(4);
});

it("polls a pending server only while visible and stops after ten refreshes", async () => {
  vi.useFakeTimers();
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  handle = () => ({ ...ready, mcp: [{ ...server, status: "pending" }] });
  await show();
  const advance = () => act(async () => { await vi.advanceTimersByTimeAsync(3100); });
  await advance();
  expect(calls).toHaveLength(1);
  hidden.mockReturnValue(false);
  act(() => { document.dispatchEvent(new Event("visibilitychange")); });
  for (let i = 0; i < 12; i++) await advance();
  expect(calls).toHaveLength(11);
  await render(null);
  await advance();
  expect(calls).toHaveLength(11);
});

it("keeps an OMP toggle with the provider the user chose even after a switch", async () => {
  const a = { ...provider, protocol: "omp-acp", id: "one" };
  const b = { ...a, id: "two" };
  const delayed = pending<unknown>();
  useAppStore.setState({ providers: [a,b], features: ["provider-ux-v101"] });
  handle = c => {
    if (c.method === "PATCH") return delayed.promise;
    if (c.url.endsWith("/agent-extensions")) {
      const name = c.url.includes("/one/") ? "first plugin" : "second plugin";
      return { supported: true, extensions: [{ id: "x", providerId: "common", name, enabled: true }] };
    }
  };
  await show("one");
  await click(tab("plugins"));
  await click("켜짐");
  await select("two");
  expect(panel().textContent).toContain("second plugin");
  await act(async () => { delayed.resolve({}); });
  expect(panel().textContent).toContain("켜짐");
  expect(writes()[0].url).toBe("/api/providers/one/agent-extensions/common");
  expect(useToasts.getState().items.at(-1)?.title).toContain("first plugin");
});

it("presents the affected sessions in one removal dialog and asks again only for a new impact", async () => {
  const impact = (title: string, confirmation: string) => ({ affected: [{ title, reason: "실행 중" }], confirmation });
  handle = ({ url, method }) => url.endsWith("/delete-impact") ? impact("이전 세션", "old") :
    method === "DELETE" ? url.endsWith("=old") ? Response.json(impact("추가 세션", "new"), { status: 409 }) : { ok: true } : undefined;
  await show();
  await click(get("article button[aria-expanded]"));
  await click("삭제");
  const dialog = get('[role=dialog]');
  expect(dialog.textContent).toContain("이전 세션");
  // The name the user gave it, not the ID it is stored under.
  expect(dialog.textContent).toContain("Local Provider를 쓰는 모든 프로젝트");
  expect(writes()).toHaveLength(0);
  await click(button("삭제", dialog));
  expect(document.querySelectorAll('[role=dialog]')).toHaveLength(1);
  expect(get('[role=dialog]')).toBe(dialog);
  expect(dialog.textContent).toContain("추가 세션");
  expect(dialog.textContent).not.toContain("이전 세션");
  await click(button("삭제", dialog));
  expect(writes().map((r) => r.url)).toEqual(["/api/providers/fixture/mcp/docs?confirmation=old", "/api/providers/fixture/mcp/docs?confirmation=new"]);
  expect(document.querySelector('[role=dialog]')).toBeNull();
});

it("never deletes after a failed impact check or cancellation", async () => {
  handle = ({ url }) => url.endsWith("/delete-impact") ? new Response("다시 조회", { status: 503 }) : undefined;
  await show();
  await click(get("article button[aria-expanded]"));
  await click("삭제");
  const dialog = get('[role=dialog]');
  expect(dialog.textContent).toContain("다시 조회");
  handle = ({ url }) => url.endsWith("/delete-impact") ? { affected: [], confirmation: "ready" } : undefined;
  await click("다시 확인");
  expect(dialog.textContent).toContain("영향을 받는 세션이 없습니다");
  await click(button("취소", dialog));
  expect(writes()).toHaveLength(0);
});
