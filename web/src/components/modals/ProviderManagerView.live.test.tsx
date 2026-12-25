// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending, provider, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { ProviderManagerView } from "./ProviderManagerView";

// All changes are intercepted by the fixture. No CLI or profile is involved.
const second = { ...provider, name: "Other", id: "second", epoch: "second-epoch", protocol: "omp-acp" as const };
const config = { content: '{"display":1}', path: "/fixture/settings" };
let reply: (req: Call) => unknown;
const { render, click, get, button, writes } = componentFixture((req) => {
  const response = reply(req);
  if (response !== undefined) return response;
  if (req.url.includes("config?")) return config;
  if (req.url.endsWith("/logs")) return { logs: "Fixture log" };
  return {};
});
beforeEach(() => { reply = () => undefined; });
const show = () => render(<ProviderManagerView />);
const edit = () => get<HTMLTextAreaElement>("textarea");
const last = () => useToasts.getState().items.at(-1);
const challenge = () => Response.json({ message: "진행 중인 작업이 있습니다", confirmation: "confirm-fixture",
  affected: [{ project: "p", key: "k", title: "분석", reason: "질문" }] }, { status: 409 });

it("keeps an explicitly cancelled restart pending until a new confirmation", async () => {
  reply = ({ url, body }) => url.endsWith("/restart") && !body.confirmation ? challenge() : undefined;
  await show();
  await click("재시작");
  expect(get("[role=dialog]").textContent).toContain("분석");
  await click("취소");
  expect(writes()).toHaveLength(1);
  await click("재시작");
  await click("확인하고 재시작");
  expect(writes().map((r) => r.body)).toEqual([
    { epoch: "ep", confirmation: "" }, { epoch: "ep", confirmation: "" }, { epoch: "ep", confirmation: "confirm-fixture" },
  ]);
  expect(last()?.kind).toBe("success");
});

it("does not unlock a pending provider when work on a second provider finishes", async () => {
  const stop = pending<unknown>();
  reply = ({ url }) => url.endsWith("/fixture/stop") ? stop.promise : undefined;
  useAppStore.setState({ providers: [provider, second] });
  await show();
  const [one, two] = [...document.querySelectorAll("button")].filter((el) => el.textContent?.trim() === "종료");
  await click(one);
  expect(one.disabled).toBe(true);
  await click(two);
  expect(writes()).toHaveLength(2);
  expect(one.disabled).toBe(true);
  expect(two.disabled).toBe(false);
  await act(async () => { stop.resolve({ unsaved: true, message: "기록 실패" }); });
  expect(one.disabled).toBe(false);
  expect(last()).toMatchObject({ kind: "error", detail: "기록 실패" });
});

it("keeps the editable YAML instead of showing the older JSON response", async () => {
  const old = pending<unknown>();
  useAppStore.setState({ providers: [provider, second] });
  reply = ({ url }) => url.endsWith("opencode.json") ? old.promise :
    url.endsWith("models.yml") ? { ...config, format: "yaml", content: "providers:" } : undefined;
  await show();
  await click("opencode.json");
  await click("models.yml");
  await input(edit(), "name: sample");
  await act(async () => { old.resolve(config); });
  expect(edit().value).toBe("name: sample");
  await click("사내 캐시 헤더 스니펫 삽입");
  expect(edit().value).toContain("name: sample\n# ");
  await click("저장");
  expect(writes()[0]).toMatchObject({ url: "/api/providers/second/config", body: { file: "models.yml" } });
});

it("shows syntax and server errors without losing the new text, then saves once before restarting", async () => {
  await show();
  await click("opencode.json");
  await input(edit(), "[");
  await click("JSON 포맷 정리");
  expect(get("[role=alert]").textContent).toContain("문법");
  await click("저장");
  expect(get("[role=alert]").textContent).toContain("문법");
  await input(edit(), "[]");
  await click("저장");
  expect(get("[role=alert]").textContent).toContain("객체");
  expect(writes()).toHaveLength(0);
  await input(edit(), config.content);
  await click("JSON 포맷 정리");
  expect(edit().value).toBe('{\n  "display": 1\n}\n');
  reply = () => new Response("변경 충돌", { status: 409 });
  await click("저장 후 재시작");
  expect(get("[role=alert]").textContent).toContain("변경 충돌");
  expect(writes()).toHaveLength(1);
  const saving = pending<unknown>();
  reply = ({ method }) => method === "PUT" ? saving.promise : undefined;
  await click("저장 후 재시작");
  expect(edit().readOnly || edit().disabled).toBe(true);
  expect(button("저장").disabled).toBe(true);
  await act(async () => { saving.resolve({}); });
  expect(writes().map((r) => r.url.split("/").pop())).toEqual(["config", "config", "restart"]);
  expect(document.querySelector("textarea")).toBeNull();
});

it("does not show a late log in front of the requested editor", async () => {
  const logs = pending<unknown>();
  reply = ({ url }) => url.endsWith("/logs") ? logs.promise : undefined;
  await show();
  await click("로그");
  await click("opencode.json");
  await act(async () => { logs.resolve({ logs: "old log" }); });
  expect(document.body.textContent).not.toContain("old log");
  expect(edit().value).toBe(config.content);
  await click("취소");
  reply = () => undefined;
  await click("로그");
  expect(get("[role=dialog]").textContent).toContain("Fixture log");
});

it("distinguishes a failed start and a failed read from an empty configuration", async () => {
  useAppStore.setState({ providers: [{ ...provider, lifecycle: "failed", error: "not ready" }] });
  reply = () => new Response("response unavailable", { status: 503 });
  await show();
  await click("시작");
  expect(last()?.title).toBe("Provider 제어 실패");
  await click("opencode.json");
  expect(last()?.title).toContain("설정 파일");
  expect(document.querySelector("textarea")).toBeNull();
  await click("로그");
  expect(last()?.title).toContain("로그");
  expect(writes()).toHaveLength(1);
});

it("removes only the selected stopped registration after confirmation", async () => {
  useAppStore.setState({ providers: [{ ...provider, lifecycle: "stopped" }, second] });
  await show();
  await click("Local 등록 삭제");
  expect(get("[role=dialog]").textContent).toContain("대화 이력은 삭제하지 않습니다");
  await click("취소");
  expect(writes()).toHaveLength(0);
  await click("Local 등록 삭제");
  await click("등록 삭제");
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "DELETE", url: "/api/providers/fixture" });
});
