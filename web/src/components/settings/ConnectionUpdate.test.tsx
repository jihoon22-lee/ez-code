// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { QrPairSection } from "./QrPairSection";
import { UpdateBanner } from "./UpdateBanner";
import { ADMISSION_SWITCH, UpdateSection } from "./UpdateSection";

let answer: (request: Call) => unknown;
const { render, click, button, calls, writes } = componentFixture((req) => answer(req));
const text = () => document.body.textContent;
const hasQr = () => !!document.querySelector('[aria-label="브라우저 페어링 QR 코드"]');
const sample = () => ({ code: "example-for-test", expiresAt: Date.now() + 600_000, localUrl: "http://localhost" });
const info = {
  mode: "open", currentVersion: "v0.14.1", draining: false, ready: true, blockers: [], detachedTerminals: 0,
  stagedReleases: [{ version: "v0.14.2", hasBinary: true, hasWeb: true }, { version: "v0.14.0", hasBinary: false, hasWeb: true }],
};

beforeEach(() => {
  answer = () => info;
});

it.each(["localhost", "127.0.0.1", "127.42.0.1", "[::1]", "[0:0:0:0:0:0:0:1]", "[::ffff:127.0.0.1]"])("never offers a phone QR for %s", async (host) => {
  answer = () => ({ ...sample(), externalUrl: "http://" + host });
  await render(<QrPairSection />);
  await click("연결 코드 발급");
  expect(hasQr()).toBe(false);
  expect(text()).toContain("이 PC의 다른 브라우저 전용");
  expect(button("링크 복사")).toBeTruthy();
});

it("prefers the reachable kind over loopback, hides expired codes and reissues only on request", async () => {
  vi.useFakeTimers();
  answer = () => ({ ...sample(), tailnetUrl: "https://[::1]", externalUrl: "https://fixture.example" });
  await render(<QrPairSection />);
  await click("연결 코드 발급");
  expect(hasQr()).toBe(true);
  expect(text()).toContain("https://fixture.example");
  await click("이 PC");
  expect(hasQr()).toBe(false);
  await click("외부 주소");
  expect(hasQr()).toBe(true);
  await act(async () => { await vi.advanceTimersByTimeAsync(599_000); });
  expect(text()).toContain("0분 1초 남음");
  await act(async () => { await vi.advanceTimersByTimeAsync(1_000); });
  expect(hasQr()).toBe(false);
  expect(text()).toContain("만료");
  expect(text()).not.toContain("복사");
  expect(text()).not.toContain(sample().code);
  expect(writes()).toHaveLength(1);
  await click("새 코드 발급");
  expect(hasQr()).toBe(true);
  await act(async () => {
    vi.setSystemTime(Date.now() + 601_000);
    document.dispatchEvent(new Event("visibilitychange"));
  });
  expect(hasQr()).toBe(false);
  expect(writes()).toHaveLength(2);
});

it("removes the old link when a reissue response is lost, and rechecks time on copy", async () => {
  vi.useFakeTimers();
  answer = () => ({ ...sample(), externalUrl: "https://user@fixture.example/" });
  await render(<QrPairSection />);
  await click("연결 코드 발급");
  expect(hasQr()).toBe(false);
  const lost = pending<Response>();
  answer = () => lost.promise;
  await click("새 코드 발급");
  expect(text()).not.toContain("복사");
  await act(async () => lost.resolve(new Response("발급 실패", { status: 503 })));
  expect(text()).toContain("발급 실패");
  answer = () => ({ ...sample(), externalUrl: "https://fixture.example/" });
  await click("새 코드 발급");
  vi.setSystemTime(Date.now() + 610_000);
  await click("링크 복사");
  expect(text()).toContain("만료");
  expect(text()).not.toContain("복사");
});

it("reports local and remote failures separately, keeping only the time of the last successful check", async () => {
  let remote: unknown = new Response("연결 끊김", { status: 503 });
  answer = (req) => req.url.includes("checkRemote") ? remote : info;
  await render(<UpdateSection />);
  expect(calls.some((r) => r.url.includes("checkRemote"))).toBe(false);
  await click("최신 버전 확인");
  expect(text()).toContain("연결 끊김");
  expect(text()).toContain("현재 실행 중");
  remote = { ...info, remote: { version: "v0.14.1", available: false } };
  await click("최신 버전 다시 확인");
  expect(text()).toContain("최신 버전입니다");
  expect(text()).not.toContain("연결 끊김");
  remote = { ...info, remote: { error: "확인 실패" } };
  await click("최신 버전 확인");
  expect(text()).toContain("마지막 확인 성공");
  expect(text()).not.toContain("최신 버전입니다");
  remote = { ...info, remote: { version: "v0.14.2", available: true, url: "http://example.com" } };
  await click("최신 버전 다시 확인");
  expect(text()).toContain("새 릴리스 v0.14.2 사용 가능");
  expect(text()).not.toContain("릴리스 노트");
  expect(text()).not.toContain("확인 실패");
  expect(text()).toContain("설치 파일 확인 필요");
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
  await click("교체 명령 복사");
  expect(writeText).toHaveBeenCalledWith("./scripts/dev release activate daemon v0.14.2 --drain && ./scripts/dev release activate gateway v0.14.2");
});

it("distinguishes missing support and rechecks real blockers explicitly", async () => {
  answer = () => new Response("", { status: 404 });
  await render(<UpdateSection />);
  expect(text()).toContain("지원하지 않습니다");
  answer = () => info;
  await click("다시 시도");
  answer = () => ({ ...info, ready: false, blockers: ["Pi · 배포 준비 · 실행 중"] });
  await click("교체 준비 상태 확인");
  expect(text()).toContain("Pi · 배포 준비 · 실행 중");
});

it("cannot overwrite a replacement in progress after a stale switch", async () => {
  useAppStore.setState({ generation: "test-drain", features: ["update-mode-v1"] });
  let mode = "paused";
  answer = ({ url, method }) => {
    if (method === "POST") {
      mode = "switching";
      return new Response("다른 교체 명령", { status: 409 });
    }
    return url.endsWith("/state") ? { mode } : { ...info, mode };
  };
  await render(<><UpdateBanner /><UpdateSection /></>);
  await click("업데이트 설정");
  expect(useUI.getState()).toMatchObject({ mainView: "settings", settingsPart: "app" });
  expect(button(ADMISSION_SWITCH).getAttribute("aria-checked")).toBe("true");
  expect(text()).toContain("Daemon을 다시 시작하면 다시 받습니다.");
  await click(ADMISSION_SWITCH);
  expect(text()).toContain("다른 교체 명령");
  expect(text()).toContain("버전을 교체하고 있습니다");
  expect(document.querySelector("[role=switch]")).toBeNull();
});
