// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, pending } from "../../../tests/component-fixture";
import type { Diagnostics, TelemetrySettings } from "../../lib/diagnostics";
import { emptyDiagnostics } from "../../lib/diagnostics-loader";
import diagnosticsSource from "../../lib/diagnostics-fixture/diagnostics.json?raw";
import telemetrySource from "../../lib/diagnostics-fixture/telemetry.json?raw";
import { diagnosticsLoader, telemetrySettingsLoader } from "../diagnostics/use-diagnostics";
import { EXPORT_DESCRIPTION, UsageExport } from "./UsageExport";

const sample = JSON.parse(diagnosticsSource) as Diagnostics;
const stored = JSON.parse(telemetrySource) as TelemetrySettings;
let diagnostics: unknown;
let settings: unknown;
const { calls, render, get, click, writes } = componentFixture(({ url, method, body }) => {
  if (url === "/api/diagnostics") return diagnostics;
  if (url !== "/api/telemetry") return;
  if (method === "GET") return settings instanceof Response ? settings.clone() : settings;
  return { ...stored, enabled: body.enabled, endpoint: body.endpoint };
});
beforeEach(() => {
  // The sample's own clock: every relative time below is from when it was generated.
  vi.useFakeTimers({ toFake: ["Date"], now: sample.generatedAt! });
  diagnostics = sample;
  settings = stored;
});
afterEach(() => {
  telemetrySettingsLoader.clear();
  // The loader keeps its last answer for the page; a test starts without one.
  Object.assign(diagnosticsLoader, { snapshot: emptyDiagnostics });
});

const section = () => get('section[aria-label="사용량 내보내기 (실험)"]');
const text = () => section().textContent!.replace(/\s+/g, " ");
const field = (label: string) => get<HTMLInputElement>(`[aria-label="${label}"]`);
const asked = (url: string) => calls.filter((call) => call.url === url).length;
const titles = () => Array.from(section().querySelectorAll("[title]"), (el) => el.getAttribute("title"));
async function unfolded() {
  await render(<UsageExport />);
  await click("내보내기 설정");
}

it("tells whether the export is on and that it holds for everything, and asks for nothing more while it is folded", async () => {
  await render(<UsageExport />);
  expect(text()).toContain("위에서 고른 기간, 프로젝트, 세션과 관계없이 모든 사용량에 적용됩니다.");
  expect(text()).toContain("켜짐");
  expect(text()).not.toContain(EXPORT_DESCRIPTION);
  expect([asked("/api/telemetry"), asked("/api/diagnostics")]).toEqual([1, 0]);

  await click("내보내기 설정");
  expect(text()).toContain(EXPORT_DESCRIPTION);
  expect([asked("/api/telemetry"), asked("/api/diagnostics")]).toEqual([2, 1]);
  await click("내보내기 설정");
  expect(text()).not.toContain(EXPORT_DESCRIPTION);
  expect(text()).toContain("켜짐");
});

it("shows what the export did, and its form with the header values write-only", async () => {
  await unfolded();
  for (const part of ["상태켜짐1시간 전 켬", "보낸 span42", "마지막 전송30초 전", "마지막 오류수신기에 연결하지 못했습니다.5초 전", "다음 재시도10초 후"]) {
    expect(text()).toContain(part);
  }
  expect(titles()).toContain("수신기가 받은 span 수 (턴, 응답, 도구 호출마다 1개)");
  expect(titles()).toContain("켠 뒤 끝나서 아직 보내지 않은 span 수 (턴은 마지막 응답 30초 뒤에 보냄)");
  // The stored address and the stored header's name come from the settings; the value is never there.
  expect(get<HTMLInputElement>('input[inputmode="url"]').value).toBe(stored.endpoint);
  expect(field("1번째 헤더 이름")).toMatchObject({ value: "Authorization", readOnly: true });
  expect(field("1번째 헤더 값")).toMatchObject({ value: "", type: "password", placeholder: "저장된 값 유지" });
  expect(field("1번째 헤더 값").getAttribute("autocomplete")).toBe("off");
  expect(field("내보내기 사용").getAttribute("aria-checked")).toBe("true");
  // Nothing changed yet: nothing to save.
  expect(Array.from(section().querySelectorAll("button")).at(-1)).toMatchObject({ textContent: "저장", disabled: true });
});

it("waits for the two answers on their own, and takes no address or header name from the diagnostics", async () => {
  expect(JSON.stringify(sample.telemetry)).not.toMatch(/endpoint|127\.0\.0\.1|Authorization|"headers"/);
  const status = pending<unknown>();
  const form = pending<unknown>();
  diagnostics = status.promise;
  settings = form.promise;
  await unfolded();
  expect(text()).toContain("내보내기 상태를 확인하는 중…");
  expect(text()).toContain("내보내기 설정을 불러오는 중…");
  await act(async () => status.resolve(sample));
  expect(text()).toContain("보낸 span42");
  expect(text()).not.toContain("보낼 주소");
  expect(section().innerHTML).not.toMatch(/127\.0\.0\.1|Authorization|v1\/traces/);
  await act(async () => form.resolve({ ...stored, endpoint: "http://collector.invalid:9/v1/traces", headers: ["X-Team"] }));
  expect(get<HTMLInputElement>('input[inputmode="url"]').value).toBe("http://collector.invalid:9/v1/traces");
  expect(field("1번째 헤더 이름").value).toBe("X-Team");
});

it("says what could not be read, each with what is still known", async () => {
  diagnostics = { generatedAt: sample.generatedAt };
  settings = Response.json({ error: "Daemon이 응답하지 않습니다." }, { status: 502 });
  await unfolded();
  expect(text()).toContain("내보내기 상태를 읽지 못했습니다.");
  expect(get('[role="alert"]').textContent).toContain("내보내기 설정을 읽지 못했습니다. Daemon이 응답하지 않습니다.");
  settings = stored;
  await click("다시 시도");
  expect(field("1번째 헤더 이름").value).toBe("Authorization");
});

it("keeps what is saved here for the folded line, and reads the status again", async () => {
  await unfolded();
  await click("내보내기 사용");
  await input(get<HTMLInputElement>('input[inputmode="url"]'), "http://127.0.0.1:4318/other");
  const before = asked("/api/diagnostics");
  await click("저장");
  expect(writes().map(({ url, method, body }) => ({ url, method, enabled: body.enabled, endpoint: body.endpoint }))).toEqual([
    { url: "/api/telemetry", method: "PUT", enabled: false, endpoint: "http://127.0.0.1:4318/other" },
  ]);
  expect(asked("/api/diagnostics")).toBe(before + 1);
  settings = { ...stored, enabled: false };
  await click("내보내기 설정");
  expect(text()).toContain("꺼짐");
});
