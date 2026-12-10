// Static render tests. The web suite has no DOM (see DiagnosticsView.test.tsx),
// so nothing is clicked here: the controller reads first, over a fake browser
// and a stubbed fetch, and the section is rendered as it shows that snapshot.
// The flows are tested in lib/push-controller.test.ts. Every name the live
// spec (tests/push-live.pw.ts) looks for is asserted here, so a rename fails a
// test that runs everywhere.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// A static render reads a zustand store's initial state; read the current one instead.
vi.mock("../../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import { base64urlDecode, deviceId, type PushDevice, type PushUnavailable } from "../../lib/push";
import { PushController, type PushBrowser, type PushSubscriptionLike } from "../../lib/push-controller";
import { useAppStore } from "../../store/app-store";
import { CONTACT_HELP, PUSH_DESCRIPTION, PUSH_SECTION_TITLE, PUSH_SWITCH_LABEL, PushSection } from "./PushSection";

const KEY = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8";
const OTHER_KEY = "BA1Hxzyi1RUM1b5wjxsn7nGxAszw2u61m164i3MrAIxHF6YK5h4SDYic-dRuU_RCPCfA5aq9ojSwk5Y2EmClBPs";
const ENDPOINT = "https://fcm.googleapis.com/fcm/send/mine";
const NOW = 1_765_400_000_000;

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });

let answer: () => Response;
let calls: string[];

function device(id: string, patch: Partial<PushDevice> = {}): PushDevice {
  return {
    id,
    label: "Firefox · Linux",
    events: ["attention", "completed", "failed", "provider"],
    origin: "https://updates.push.services.mozilla.com",
    created: NOW - 86_400_000,
    lastSuccess: 0,
    lastFailure: 0,
    failureStatus: 0,
    failure: "",
    ...patch,
  };
}

/** A controller over a browser that subscribed earlier (`key`), or not at all (null). */
function controller(key: string | null, unavailable: PushUnavailable | null = null) {
  const subscription = key
    ? {
        endpoint: ENDPOINT,
        options: { applicationServerKey: base64urlDecode(key).buffer },
        getKey: () => null,
        unsubscribe: vi.fn(async () => true),
      }
    : null;
  const registration = { pushManager: { getSubscription: async () => subscription as PushSubscriptionLike | null, subscribe: async () => subscription! } };
  const browser: PushBrowser = {
    availability: () => unavailable,
    requestPermission: async () => "granted",
    serviceWorker: () => ({ register: async () => registration, getRegistration: async () => (key ? registration : undefined), ready: Promise.resolve(registration) }),
    label: () => "Chrome · Linux",
    exclusive: (work) => work(),
  };
  return { c: new PushController(browser), subscription };
}

function render(c: PushController, features = ["push-v1"]) {
  useAppStore.setState({ features });
  return renderToStaticMarkup(<PushSection controller={c} />);
}

/** The `<li>` of each listed device, in order. */
function items(html: string): string[] {
  return html.split("<li ").slice(1).map((part) => part.slice(0, part.indexOf("</li>")));
}

/** The `<input>` of the checkbox labelled `label`. */
function checkbox(html: string, label: string): string {
  const tag = html.match(new RegExp(`(<input type="checkbox"[^>]*>)<span[^>]*>${label}</span>`))?.[1] ?? "";
  expect(tag, label).not.toBe("");
  return tag;
}

const text = (html: string) => html.replace(/<!-- -->/g, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ");

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  calls = [];
  answer = () => json(200, { publicKey: "", contact: "", devices: [] });
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init: RequestInit) => {
      calls.push(`${init.method} ${url}`);
      return answer();
    }),
  );
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  useAppStore.setState({ features: [] });
});

describe("PushSection", () => {
  it("is not there on a Daemon without push-v1", async () => {
    const { c } = controller(null);
    expect(render(c, [])).toBe("");
    expect(render(c, ["diagnostics-v1", "telemetry-otlp-v1"])).toBe("");
    expect(calls).toEqual([]);
  });

  it("shows only why push cannot work in this browser", async () => {
    const { c } = controller(null, { reason: "ios-home-screen", message: "iPhone·iPad에서는 홈 화면에 추가한 ez-code에서만 받을 수 있습니다." });
    await c.load();
    const html = render(c);
    expect(html).toContain(`<section aria-label="${PUSH_SECTION_TITLE}"`);
    expect(html).toContain("iPhone·iPad에서는 홈 화면에 추가한 ez-code에서만 받을 수 있습니다.");
    expect(html).not.toContain('role="switch"');
    expect(html).not.toContain("등록된 기기");
    expect(html).not.toContain("연락처");
    expect(calls).toEqual([]);
  });

  it("waits for the first read before offering the switch", () => {
    const { c } = controller(null);
    const html = render(c);
    expect(text(html)).toContain("푸시 알림 설정을 불러오는 중…");
    expect(html).not.toContain('role="switch"');
  });

  it("is off by default, with the devices other browsers registered", async () => {
    answer = () => json(200, { publicKey: KEY, contact: "", devices: [device("other")] });
    const { c } = controller(null);
    await c.load();
    const html = render(c);
    const switchTag = html.match(/<button[^>]*role="switch"[^>]*>/)?.[0] ?? "";
    expect(switchTag).toContain('aria-checked="false"');
    const labelledBy = switchTag.match(/aria-labelledby="([^"]+)"/)?.[1];
    expect(html).toContain(`id="${labelledBy}" class="text-[13px] font-medium text-text">${PUSH_SWITCH_LABEL}</span>`);
    expect(text(html)).toContain(PUSH_DESCRIPTION);
    expect(html).toContain('<ul aria-label="등록된 기기"');
    const [other] = items(html);
    expect(other).toMatch(/^aria-label="Firefox · Linux"/);
    expect(other).not.toContain("aria-current");
    expect(text(other)).not.toContain("이 기기");
    expect(text(other)).toContain("updates.push.services.mozilla.com");
    expect(text(other)).toContain("마지막 성공 없음");
  });

  it("is on with this browser's device first, marked 이 기기, with its events, deliveries, failure and the contact", async () => {
    const mine = await deviceId(ENDPOINT);
    answer = () =>
      json(200, {
        publicKey: KEY,
        contact: "mailto:me@example.com",
        devices: [
          device("other", { lastSuccess: NOW - 3_600_000, lastFailure: NOW - 120_000, failureStatus: 403, failure: "푸시 서비스가 VAPID 서명을 받아들이지 않았습니다." }),
          device(mine, { label: "Chrome · Linux", events: ["attention", "completed"], origin: "https://fcm.googleapis.com", lastSuccess: NOW - 180_000 }),
        ],
      });
    const { c } = controller(KEY);
    await c.load();
    const html = render(c);
    expect(html).toMatch(/<button[^>]*role="switch"[^>]*aria-checked="true"/);

    const [first, second] = items(html);
    expect(first).toMatch(/^aria-label="Chrome · Linux" aria-current="true"/);
    expect(text(first)).toContain("Chrome · Linux 이 기기");
    expect(text(first)).toContain("fcm.googleapis.com");
    expect(checkbox(first, "응답 필요")).toContain('checked=""');
    expect(checkbox(first, "작업 완료")).toContain('checked=""');
    expect(checkbox(first, "작업 실패")).not.toContain("checked");
    expect(checkbox(first, "Provider 중단")).toContain("<input");
    expect(checkbox(first, "Provider 중단")).not.toContain("checked");
    expect(checkbox(second, "Provider 중단")).toContain("checked");
    expect(first).toContain('role="group" aria-label="알릴 일"');
    expect(text(first)).toContain("마지막 성공 3분 전");
    expect(text(first)).not.toContain("마지막 실패");
    expect(text(first)).toContain("시험 알림 보내기");
    expect(first).toContain('aria-label="이름 바꾸기"');
    expect(first).toContain('aria-label="기기 삭제"');

    expect(second).not.toContain("aria-current");
    expect(text(second)).toContain("마지막 성공 1시간 전");
    expect(text(second)).toContain("마지막 실패 2분 전 · 푸시 서비스가 VAPID 서명을 받아들이지 않았습니다.");
    expect(second).toContain("text-danger");

    expect(text(html)).toContain("등록된 기기 2대");
    expect(text(html)).toContain("연락처 (선택)");
    expect(html).toMatch(/<input id="[^"]+" placeholder="mailto:you@example.com"[^>]*value="mailto:me@example.com"/);
    expect(html).toMatch(/<button type="submit"[^>]*disabled=""[^>]*>저장<\/button>/);
    expect(text(html)).toContain(CONTACT_HELP);
  });

  it("shows a subscription without a row as off, and drops it", async () => {
    answer = () => json(200, { publicKey: KEY, contact: "", devices: [device("other")] });
    const { c, subscription } = controller(KEY);
    await c.load();
    const html = render(c);
    expect(html).toMatch(/<button[^>]*role="switch"[^>]*aria-checked="false"/);
    expect(html).not.toContain('aria-current="true"');
    expect(subscription!.unsubscribe).toHaveBeenCalledTimes(1);
    expect(calls).toEqual(["GET /api/push"]);
  });

  it("says when this browser subscribed with a key the Daemon no longer has", async () => {
    const mine = await deviceId(ENDPOINT);
    answer = () => json(200, { publicKey: KEY, contact: "", devices: [device(mine)] });
    const { c } = controller(OTHER_KEY);
    await c.load();
    expect(text(render(c))).toContain("Daemon의 푸시 키가 바뀌어 이 기기로는 알림이 가지 않습니다. 껐다가 다시 켜세요.");
  });

  it("offers to read again after a failed read", async () => {
    answer = () => json(502, { error: "Daemon에 연결할 수 없습니다." });
    const { c } = controller(null);
    await c.load();
    const html = render(c);
    expect(html).toMatch(/role="alert"/);
    expect(text(html)).toContain("푸시 알림 설정을 읽지 못했습니다. Daemon에 연결할 수 없습니다.");
    expect(text(html)).toContain("다시 시도");
    expect(html).not.toContain('role="switch"');
  });

  it("shows an action's outcome: a notice, or the Daemon's refusal", async () => {
    answer = () => json(200, { publicKey: KEY, contact: "", devices: [] });
    const { c } = controller(null);
    await c.load();
    answer = () => json(200, { contact: "mailto:me@example.com" });
    await c.saveContact("mailto:me@example.com");
    expect(render(c)).toMatch(/role="status"[^>]*>연락처를 저장했습니다.</);
    answer = () => json(400, { error: "연락처는 mailto: 또는 https: 주소여야 합니다." });
    await c.saveContact("me");
    expect(render(c)).toMatch(/role="alert"[^>]*>연락처는 mailto: 또는 https: 주소여야 합니다.</);
  });
});
