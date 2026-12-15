// Static render tests. The web suite has no DOM (no jsdom or happy-dom), so
// these render with react-dom/server: effects do not run, and nothing is
// clicked. The data comes in through the real loader over a mocked fetch
// wrapper, and the polling and the form logic are tested on their own
// (lib/diagnostics-loader.test.ts, lib/diagnostics.test.ts).
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// A static render reads a zustand store's initial state (its server
// snapshot). These tests read the app store's current state instead, so the
// features a test sets are the ones rendered.
vi.mock("../../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

// The sidebar's unsaved-editor hook has no server snapshot; no editor is open here.
vi.mock("../../store/editor-buffers", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/editor-buffers")>();
  return { ...actual, useDirtyEditors: () => [] };
});

// The fetch wrapper answers GET /api/diagnostics with what the test sets.
const answers = vi.hoisted(() => ({ diagnostics: undefined as unknown, settings: undefined as unknown, failure: null as Error | null, urls: [] as string[] }));
vi.mock("../../lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../lib/api")>();
  return {
    ...actual,
    api: async (url: string) => {
      answers.urls.push(url);
      if (url === "/api/telemetry") return answers.settings;
      if (url !== "/api/diagnostics") throw new actual.ApiError(404, "없음");
      if (answers.failure) throw answers.failure;
      return answers.diagnostics;
    },
  };
});

import { ApiError } from "../../lib/api";
import type { Diagnostics, TelemetrySettings } from "../../lib/diagnostics";
import diagnosticsSource from "../../lib/diagnostics-fixture/diagnostics.json?raw";
import { useAppStore } from "../../store/app-store";
import { LeftSidebar } from "../LeftSidebar";
import { DiagnosticsView } from "./DiagnosticsView";
import telemetrySource from "../../lib/diagnostics-fixture/telemetry.json?raw";
import { EXPORT_DESCRIPTION, EXPORT_DESCRIPTION_V1 } from "./TelemetrySection";
import { STORE_DAMAGED_ADVICE, STORE_REFUSED_ADVICE, StoreSectionView } from "./StoreSection";
import type { StoreStatus } from "../../lib/diagnostics";
import type { EventTypeFilter, NativeEventCounts } from "../../lib/diagnostics";
import { NativeEventsSectionView } from "./NativeEventsSection";
import { diagnosticsLoader, telemetrySettingsLoader } from "./use-diagnostics";

const sample = JSON.parse(diagnosticsSource) as Diagnostics;
const settings = JSON.parse(telemetrySource) as TelemetrySettings;
const STAGE1 = ["usage-ledger", "diagnostics-v1", "telemetry-otlp-v1"];
const BOTH = [...STAGE1, "telemetry-otlp-v2"];

/** Loads the sample through the loader, as the screen does when it opens. */
async function load(data: unknown = sample) {
  answers.diagnostics = data;
  answers.failure = null;
  await diagnosticsLoader.reload();
}

/** Gives the form its settings, as GET /api/telemetry does when the section opens. */
async function loadSettings(data: TelemetrySettings = settings) {
  telemetrySettingsLoader.replace(data);
}

function render(features: string[]) {
  useAppStore.setState({ features });
  return renderToStaticMarkup(<DiagnosticsView />);
}

/** The text of one `<section aria-label=…>`, tags dropped (and the markers React puts between text parts). */
function region(html: string, name: string): string {
  const start = html.indexOf(`<section aria-label="${name}"`);
  expect(start, name).toBeGreaterThanOrEqual(0);
  const end = html.indexOf("</section>", start);
  return html
    .slice(start, end)
    .replace(/<!-- -->/g, "")
    .replace(/<[^>]+>/g, " ")
    .replace(/\s+/g, " ");
}

/** One `<input>` by its accessible name, attribute names in lower case as a browser reads them. */
function input(html: string, label: string): string {
  const tag = html.match(new RegExp(`<input[^>]*aria-label="${label}"[^>]*>`))?.[0] ?? "";
  expect(tag, label).not.toBe("");
  return tag.replace(/\s([a-zA-Z-]+)=/g, (_, name: string) => ` ${name.toLowerCase()}=`);
}

beforeEach(() => {
  // The sample's own clock: every relative time below is from when it was generated.
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(sample.generatedAt!);
});

afterEach(() => {
  vi.useRealTimers();
  telemetrySettingsLoader.clear();
  useAppStore.setState({ features: [] });
});

describe("DiagnosticsView with the recorded sample", () => {
  it("lists every recent problem with its level, code, Provider, session and HTTP status", async () => {
    await load();
    const html = render(BOTH);
    expect(answers.urls).toContain("/api/diagnostics");
    expect(html).toContain(">진단</h1>");
    const problems = region(html, "최근 문제");
    for (const event of sample.events!) {
      expect(problems).toContain(event.message);
      expect(problems).toContain(event.code);
    }
    expect(problems).toContain("오류 native.request provider-v2 HTTP 500");
    expect(problems).toContain("경고 receipt.unconfirmed provider-v2 provider-v2~ses_abc");
    expect(problems).toContain("정보 provider.restart provider-v2-225");
    expect(problems).toContain("새것부터 4건");
    // The level filter, on 전체.
    expect(html).toMatch(/role="radiogroup" aria-label="문제 수준"/);
    expect(html).toMatch(/aria-checked="true"[^>]*>전체</);
  });

  it("shows each Provider's state, health, restarts in 10 minutes, next restart and catalog", async () => {
    await load();
    const providers = region(render(BOTH), "Provider");
    expect(providers).toContain("provider-v2 2.4.3 실행 중");
    expect(providers).toContain("1회");
    expect(providers).toContain("비어 있음");
    expect(providers).toContain("provider-v2-225 2.2.5 다시 시작 중");
    expect(providers).toContain("2회");
    // nextRestartAt is 4 s after the sample was generated; lastSeen 40 s before.
    expect(providers).toContain("4초 후");
    expect(providers).toContain("40초 전");
    expect(providers).toContain("사용할 수 없음");
    expect(providers).toContain("프로세스 끊김");
    expect(providers).toContain("API 정상");
  });

  it("sums up the Daemon, activity, supervisor and crashes", async () => {
    await load();
    const html = render(BOTH);
    const summary = region(html, "상태 요약");
    expect(summary).toContain("development");
    expect(summary).toContain("격리 인스턴스");
    expect(summary).toContain("PID 1906233 · go1.27.4");
    expect(summary).toContain("3시간 전 시작");
    expect(summary).toContain("권한 0 · 질문 0");
    expect(summary).toContain("감독자 Daemon 실행 중 Gateway 실행 중 Daemon 응답 정상");
    expect(summary).not.toContain("사용량 기록을 읽지 못한");
    const crashes = region(html, "충돌 기록");
    expect(crashes).toContain("Daemon 상태 잠금 지연 2시간 전");
  });

  it("shows why the supervisor stands by in Korean from its code, and the English sentence when it has none", async () => {
    const standing = (patch: object) => ({ ...sample, supervisor: { ...sample.supervisor, ...patch } });
    await load(standing({ standingBy: "another command is running", standingByCode: "another-command", roleCodes: { daemon: "running", gateway: "waiting-for-daemon" }, roles: { daemon: "running", gateway: "waiting for the Daemon" } }));
    let summary = region(render(BOTH), "상태 요약");
    expect(summary).toContain("대기 중: 다른 명령이 실행 중이라 기다림");
    expect(summary).toContain("Gateway Daemon을 기다리는 중");
    expect(summary).not.toContain("another command is running");
    // A record an older supervisor wrote has no code: its sentence is shown as written.
    await load(standing({ standingBy: "another command is running", standingByCode: undefined, roleCodes: undefined }));
    summary = region(render(BOTH), "상태 요약");
    expect(summary).toContain("대기 중: another command is running");
  });

  it("shows the export's status and its form with header values write-only", async () => {
    await load();
    await loadSettings();
    const html = render(BOTH);
    const exported = region(html, "사용량 내보내기 (실험)");
    expect(exported).toContain("실험");
    expect(exported).toContain(EXPORT_DESCRIPTION);
    expect(exported).toContain("상태 켜짐 1시간 전 켬");
    expect(exported).toContain("보낸 span 42");
    expect(exported).toContain("마지막 전송 30초 전");
    expect(exported).toContain("마지막 오류 수신기에 연결하지 못했습니다. 5초 전");
    expect(exported).toContain("다음 재시도 10초 후");
    // The stored address and the stored header's name come from the settings; the value is never there.
    expect(html).toContain(`value="${settings.endpoint}"`);
    const nameInput = input(html, "1번째 헤더 이름");
    expect(nameInput).toContain('value="Authorization"');
    expect(nameInput).toContain('readonly=""');
    const valueInput = input(html, "1번째 헤더 값");
    expect(valueInput).toContain('type="password"');
    expect(valueInput).toContain('autocomplete="off"');
    expect(valueInput).toContain('placeholder="저장된 값 유지"');
    expect(valueInput).toContain('value=""');
    expect(html).toMatch(/role="switch" aria-checked="true"/);
    // Nothing changed yet: nothing to save.
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>저장<\/button>/);
  });

  it("words the export for response spans only when the Daemon lacks telemetry-otlp-v2", async () => {
    await load();
    const html = render(STAGE1);
    const exported = region(html, "사용량 내보내기 (실험)");
    expect(exported).toContain(EXPORT_DESCRIPTION_V1);
    expect(exported).not.toContain(EXPORT_DESCRIPTION);
    expect(html).toContain('title="수신기가 받은 span 수 (응답 1개가 span 1개)"');
    expect(html).not.toContain("턴, 응답, 도구 호출마다 1개");
    expect(html).not.toContain("도구 입력·출력은 보내지 않고");
  });

  it("words the export for turn, response and tool call spans with telemetry-otlp-v2", async () => {
    await load();
    const html = render(BOTH);
    const exported = region(html, "사용량 내보내기 (실험)");
    expect(exported).toContain(EXPORT_DESCRIPTION);
    expect(exported).not.toContain(EXPORT_DESCRIPTION_V1);
    expect(html).toContain('title="수신기가 받은 span 수 (턴, 응답, 도구 호출마다 1개)"');
    expect(html).not.toContain("응답 1개가 span 1개");
  });

  it("titles the pending counter by stage", async () => {
    await load({ ...sample, telemetry: { ...sample.telemetry!, pending: 3 } });
    expect(render(STAGE1)).toContain('title="켠 뒤 완료되어 아직 보내지 않은 응답 수"');
    const v2 = render(BOTH);
    expect(v2).toContain("켠 뒤 끝나서 아직 보내지 않은 span 수 (턴은 마지막 응답 30초 뒤에 보냄)");
    expect(v2).not.toContain("켠 뒤 완료되어 아직 보내지 않은 응답 수");
  });

  it("shows the export's status without any address or header name when only the diagnostics are given", async () => {
    await load();
    const html = render(BOTH);
    expect(sample.telemetry).toMatchObject({ configured: true, headerCount: 1 });
    expect(JSON.stringify(sample.telemetry)).not.toMatch(/endpoint|127\.0\.0\.1|Authorization|"headers"/);
    const exported = region(html, "사용량 내보내기 (실험)");
    expect(exported).toContain("상태 켜짐 1시간 전 켬");
    expect(exported).toContain("보낸 span 42");
    expect(exported).toContain("마지막 오류 수신기에 연결하지 못했습니다.");
    // No settings read yet: the form waits for them, and nothing names a collector or a header.
    expect(exported).toContain("내보내기 설정을 불러오는 중…");
    expect(exported).not.toContain("보낼 주소");
    expect(html).not.toContain('value="http');
    expect(html).not.toContain("Authorization");
    expect(html).not.toContain("/v1/traces");
  });

  it("takes the form's address from the settings, not from the diagnostics", async () => {
    await load();
    await loadSettings({ ...settings, endpoint: "http://collector.invalid:9/v1/traces", headers: ["X-Team"] });
    const html = render(BOTH);
    expect(html).toContain('value="http://collector.invalid:9/v1/traces"');
    expect(input(html, "1번째 헤더 이름")).toContain('value="X-Team"');
    expect(html).not.toContain('value="http://127.0.0.1:4318/v1/traces"');
  });

  it("hides the export section without telemetry-otlp-v1", async () => {
    await load();
    const html = render(["diagnostics-v1"]);
    expect(html).toContain("최근 문제");
    expect(html).not.toContain("사용량 내보내기");
    expect(html).not.toContain('type="password"');
  });

  it("keeps the last data on screen when a refresh fails, with a retry", async () => {
    await load();
    answers.failure = new ApiError(0, "서버와 연결할 수 없습니다. 네트워크 또는 Daemon 상태를 확인하세요.");
    await diagnosticsLoader.refresh();
    const html = render(BOTH);
    expect(html).toMatch(/role="alert"[^>]*>.*서버와 연결할 수 없습니다/s);
    expect(html).toContain("다시 시도");
    expect(region(html, "최근 문제")).toContain(sample.events![0].message);
  });

  it("renders a sparse answer: every optional part missing", async () => {
    await load({ generatedAt: sample.generatedAt });
    const html = render(BOTH);
    expect(region(html, "최근 문제")).toContain("Daemon이 시작된 뒤 기록된 문제가 없습니다.");
    expect(region(html, "충돌 기록")).toContain("충돌 기록이 없습니다.");
    expect(region(html, "Provider")).toContain("등록된 Provider가 없습니다.");
    expect(region(html, "상태 요약")).toContain("알 수 없음");
    expect(region(html, "사용량 내보내기 (실험)")).toContain("내보내기 상태를 읽지 못했습니다.");
    expect(html).not.toContain("감독자");
  });

  it("says when usage of some sessions could not be read, and when the queue could not be", async () => {
    await load({ ...sample, usage: { unreadableSessions: 3 }, activity: { ...sample.activity, queue: { unreadable: true } } });
    const summary = region(render(BOTH), "상태 요약");
    expect(summary).toContain("사용량 기록을 읽지 못한 세션이 3개 있습니다.");
    expect(summary).toContain("대기열 읽지 못함");
  });
});

describe("the 저장소 section", () => {
  const STORE = [...BOTH, "store-status-v1"];
  const T = sample.generatedAt!;
  const backup = { name: "projects-20261213T081500Z.sqlite", at: T - 120_000, size: 81_920 };
  const healthy: StoreStatus = {
    size: 4 * 1024 * 1024,
    walSize: 32 * 1024,
    free: 48 * 1024 ** 3,
    integrity: { state: "ok", checkedAt: T - 60_000 },
    backups: [backup],
    backupKeep: 3,
  };
  const withStore = (store: StoreStatus | undefined) => load({ ...sample, store });
  const view = (store: StoreStatus, making = false, error = "") =>
    renderToStaticMarkup(<StoreSectionView store={store} now={T} making={making} error={error} onMake={() => {}} />);

  it("is not shown when the answer has no store, or the Daemon lacks store-status-v1", async () => {
    await withStore(undefined);
    expect(render(STORE)).not.toContain('aria-label="저장소"');
    await withStore(healthy);
    expect(render(BOTH)).not.toContain('aria-label="저장소"');
    expect(render(STORE)).toContain('aria-label="저장소"');
  });

  it("shows the sizes, a clean check with its time, and the backups with download links", async () => {
    await withStore(healthy);
    const html = render(STORE);
    const store = region(html, "저장소");
    expect(store).toContain("파일 크기 4MB");
    expect(store).toContain("WAL 크기 32KB");
    expect(store).toContain("디스크 여유 공간 48GB");
    expect(store).toContain("무결성 이상 없음 · 1분 전 검사");
    expect(store).toContain("2분 전 · 80KB");
    expect(store).toContain(backup.name);
    expect(store).toContain("최근 3개를 보관하고 더 오래된 백업은 지웁니다. 위치: &lt;인스턴스 루트&gt;/store-backups");
    expect(html).toContain(`href="/api/diagnostics/store/backups/${backup.name}" download="${backup.name}"`);
    expect(html).toMatch(/<button[^>]*>백업 만들기<\/button>/);
    expect(html).not.toMatch(/<button[^>]*disabled=""[^>]*>백업 만들기/);
    expect(store).not.toContain(STORE_DAMAGED_ADVICE);
    expect(store).not.toContain("마지막으로 거부된 기록");
  });

  it("says when the check is running or has not run yet, and when there is no backup", () => {
    const checking = region(view({ ...healthy, integrity: { state: "checking" }, backups: [] }), "저장소");
    expect(checking).toContain("무결성 검사 중");
    expect(checking).toContain("아직 만든 백업이 없습니다.");
    expect(region(view({ ...healthy, integrity: { state: "" } }), "저장소")).toContain("무결성 아직 검사하지 않음");
  });

  it("marks a damaged or unreadable file and says what recovery starts from", () => {
    const html = view({ ...healthy, integrity: { state: "damaged", checkedAt: T - 60_000, findings: 7 } });
    const store = region(html, "저장소");
    expect(store).toContain("문제 있음");
    expect(store).toContain("무결성 손상됨");
    expect(store).toContain("검사에서 나온 문제 7건");
    expect(html).toMatch(new RegExp(`role="alert"[^>]*>저장소 파일 검사에서 문제가 나왔습니다\\. ${STORE_DAMAGED_ADVICE.replace(/[.]/g, "\\.")}`));
    const unreadable = region(view({ ...healthy, integrity: { state: "unreadable" } }), "저장소");
    expect(unreadable).toContain("무결성 읽지 못함");
    expect(unreadable).toContain(STORE_DAMAGED_ADVICE);
  });

  it("shows the last refused write with its kind, its time and what still goes through", () => {
    const store = region(view({ ...healthy, writeRefused: { at: T - 30_000, kind: "full" } }), "저장소");
    expect(store).toContain("마지막으로 거부된 기록: 디스크 공간 부족 30초 전");
    expect(store).toContain(STORE_REFUSED_ADVICE);
    expect(region(view({ ...healthy, writeRefused: { at: T, kind: "readonly" } }), "저장소")).toContain("거부된 기록: 읽기 전용");
  });

  it("disables the button while a backup is being made and shows the Daemon's sentence when it fails", () => {
    expect(view(healthy, true)).toMatch(/<button[^>]*disabled=""[^>]*>백업 만드는 중…<\/button>/);
    const failed = view(healthy, false, "다른 백업을 만드는 중입니다.");
    expect(failed).toMatch(/role="alert"[^>]*>다른 백업을 만드는 중입니다\.</);
  });

  it("lists a new backup after the answer is read again", async () => {
    const made = { name: "projects-20261213T082000Z.sqlite", at: T, size: 90_000 };
    await withStore({ ...healthy, backups: [made, backup] });
    const html = render(STORE);
    expect(html.indexOf(made.name)).toBeLessThan(html.indexOf(backup.name));
    expect(html.match(/>.{0,40}다운로드<\/a>/g)).toHaveLength(2);
  });
});

describe("the Native 이벤트 section", () => {
  const NATIVE = [...BOTH, "native-event-counts-v1"];
  const T = sample.generatedAt!;
  const counts: NativeEventCounts = {
    since: T - 3 * 3_600_000,
    providers: [
      {
        provider: "provider-v2",
        total: 1_247,
        untyped: 3,
        overflow: 0,
        types: [
          { type: "question.asked", handling: "unknown", count: 2, first: T - 120_000, last: T - 60_000 },
          { type: "session.status", handling: "handled", count: 7, first: T - 3 * 3_600_000, last: T - 40_000 },
          { type: "session.text.delta", handling: "handled", count: 1_234, first: T - 3 * 3_600_000, last: T - 1_000 },
          { type: "tui.toast.show", handling: "declared", count: 1, first: T - 600_000, last: T - 600_000 },
        ],
      },
      { provider: "provider-v2-225", total: 0, untyped: 0, overflow: 0, types: [] },
    ],
  };
  const withCounts = (nativeEvents: NativeEventCounts | undefined) => load({ ...sample, nativeEvents });
  const view = (events: NativeEventCounts, filter: EventTypeFilter = "all", wide = true) =>
    renderToStaticMarkup(<NativeEventsSectionView events={events} now={T} filter={filter} onFilter={() => {}} wide={wide} />);

  it("is not shown when the answer has no counts, or the Daemon lacks native-event-counts-v1", async () => {
    await withCounts(undefined);
    expect(render(NATIVE)).not.toContain('aria-label="Native 이벤트"');
    await withCounts(counts);
    expect(render(BOTH)).not.toContain('aria-label="Native 이벤트"');
    expect(render(NATIVE)).toContain('aria-label="Native 이벤트"');
  });

  it("lists each Provider's types, the most frequent first, with what the Daemon does with them", async () => {
    await withCounts(counts);
    const html = render(NATIVE);
    const section = region(html, "Native 이벤트");
    // The region helper puts a space where a tag was: the page reads "(3시간 전)".
    expect(section).toContain("Daemon이 시작된 뒤 ( 3시간 전 ) Provider마다 받은 이벤트의 종류와 개수입니다. 이벤트 내용은 기록하지 않습니다.");
    expect(section).toContain("provider-v2 1,247건 · 종류 4개 모르는 종류 1개");
    expect(section).toContain("종류가 없거나 형식이 맞지 않는 이벤트 3건은 종류 이름 없이 셌습니다.");
    expect(section).toContain("session.text.delta 처리함 1,234 3시간 전 방금");
    expect(section).toContain("session.status 처리함 7 3시간 전 40초 전");
    expect(section).toContain("question.asked 모르는 종류 2 2분 전 1분 전");
    expect(section).toContain("tui.toast.show 받기만 함 1 10분 전 10분 전");
    const order = ["session.text.delta", "session.status", "question.asked", "tui.toast.show"].map((t) => section.indexOf(t));
    expect(order).toEqual([...order].sort((a, b) => a - b));
    expect(section).toContain("provider-v2-225 0건 · 종류 0개 Daemon이 시작된 뒤 받은 이벤트가 없습니다.");
    expect(html).toContain('title="고정한 OpenCode 버전 어디에도 없는 종류입니다. 고정하지 않은 OpenCode이거나 이전 버전의 이름일 수 있습니다."');
    // Declared by a pinned schema or sent by every pinned stream (server.connected).
    expect(html).toContain('title="고정한 OpenCode 버전이 보낼 수 있는 종류입니다. Daemon은 받기만 하고 쓰지 않습니다."');
    expect(html).toMatch(/role="radiogroup" aria-label="이벤트 종류"/);
    expect(html).toMatch(/aria-checked="true"[^>]*>전체</);
    // Between the recent problems and the store, by the order of the page.
    expect(html.indexOf('aria-label="최근 문제"')).toBeLessThan(html.indexOf('aria-label="Native 이벤트"'));
  });

  it("shows only the types the Daemon does not know with 모르는 종류", () => {
    const known = { provider: "provider-v2-251", total: 5, untyped: 0, overflow: 0, types: [{ type: "session.status", handling: "handled", count: 5, first: T, last: T }] };
    const section = region(view({ ...counts, providers: [...counts.providers!, known] }, "unknown"), "Native 이벤트");
    expect(section).toContain("question.asked 모르는 종류 2");
    expect(section).not.toContain("session.text.delta");
    expect(section).not.toContain("tui.toast.show");
    expect(section).toContain("provider-v2-251 5건 · 종류 1개 모르는 종류의 이벤트가 없습니다.");
    expect(section).toContain("provider-v2-225 0건 · 종류 0개 Daemon이 시작된 뒤 받은 이벤트가 없습니다.");
  });

  it("puts each type on lines of its own where a table has no room", () => {
    const html = view(counts, "all", false);
    expect(html).not.toContain("<table");
    const section = region(html, "Native 이벤트");
    expect(section).toContain("session.text.delta 처리함 1,234건 · 처음 3시간 전 · 마지막 방금");
    expect(view(counts)).toContain("<table");
  });

  it("says how many events were counted past the limit of names, and when nothing is registered", () => {
    const flooded = { provider: "provider-v2", total: 10, untyped: 0, overflow: 9, types: [{ type: "flood.n0", handling: "unknown", count: 1, first: T, last: T }] };
    expect(region(view({ since: T, providers: [flooded] }), "Native 이벤트")).toContain("종류가 너무 많아 새 종류의 이벤트 9건은 종류 이름 없이 셌습니다.");
    const empty = view({ since: T, providers: [] });
    expect(region(empty, "Native 이벤트")).toContain("등록된 Provider가 없습니다.");
    expect(empty).not.toContain("radiogroup");
  });

  it("says how many frames of a stream could not be read, and nothing where none were", () => {
    const garbled = { provider: "provider-v2", total: 5, untyped: 0, overflow: 0, unparsable: 4, types: [{ type: "session.status", handling: "handled", count: 1, first: T, last: T }] };
    expect(region(view({ since: T, providers: [garbled] }), "Native 이벤트")).toContain("provider-v2 5건 · 종류 1개 읽을 수 없는 이벤트 4건은 종류 이름 없이 셌습니다.");
    expect(view({ since: T, providers: [{ ...garbled, total: 1, unparsable: 0 }] })).not.toContain("읽을 수 없는");
    expect(view(counts)).not.toContain("읽을 수 없는");
  });
});

describe("the Provider's distribution line", () => {
  const verified = { verified: true, pinned: true, pins: ["2.2.5", "2.4.3", "2.5.1"], treatAs: "", applied: "2.4.3" };
  const custom = { verified: false, pinned: true, pins: ["2.2.5", "2.4.3", "2.5.1"], treatAs: "", applied: "", compared: "2.2.5", missing: [] };

  it("words each Provider's binary as the Provider manager does", async () => {
    const [first, second] = sample.providers!;
    await load({ ...sample, providers: [{ ...first, distribution: verified }, { ...second, distribution: custom }] });
    const html = render(BOTH);
    const providers = region(html, "Provider");
    expect(providers).toContain("공식 2.4.3");
    expect(providers).toContain("공식 파일 아님");
    expect(html).toContain('title="확인한 버전의 공식 배포 파일입니다."');
  });

  it("says nothing for a Daemon that does not report it", async () => {
    await load();
    const providers = region(render(BOTH), "Provider");
    expect(providers).not.toContain("공식");
    expect(providers).not.toContain("배포 확인");
  });
});

describe("without diagnostics-v1", () => {
  it("offers no entry in the sidebar's 핵심 보기", () => {
    useAppStore.setState({ features: ["usage-ledger"] });
    const without = renderToStaticMarkup(<LeftSidebar />);
    expect(without).toContain(">사용량</span>");
    expect(without).not.toContain(">진단</span>");
    useAppStore.setState({ features: ["usage-ledger", "diagnostics-v1"] });
    const withIt = renderToStaticMarkup(<LeftSidebar />);
    expect(withIt).toContain(">진단</span>");
    // Next to 사용량, inside 핵심 보기.
    const nav = withIt.slice(withIt.indexOf('aria-label="핵심 보기"'), withIt.indexOf("</nav>"));
    expect(nav.indexOf(">사용량</span>")).toBeLessThan(nav.indexOf(">진단</span>"));
    // The mobile drawer shows the same navigation.
    expect(renderToStaticMarkup(<LeftSidebar mobile />)).toContain(">진단</span>");
  });

  it("leaves 예약 out of the sidebar unless the Daemon has schedule-v1", () => {
    useAppStore.setState({ features: ["usage-ledger"] });
    expect(renderToStaticMarkup(<LeftSidebar />)).not.toContain(">예약</span>");
    useAppStore.setState({ features: ["usage-ledger", "schedule-v1"] });
    const withIt = renderToStaticMarkup(<LeftSidebar />);
    const nav = withIt.slice(withIt.indexOf('aria-label="핵심 보기"'), withIt.indexOf("</nav>"));
    expect(nav.indexOf(">사용량</span>")).toBeLessThan(nav.indexOf(">예약</span>"));
    expect(renderToStaticMarkup(<LeftSidebar mobile />)).toContain(">예약</span>");
  });

  it("shows no data, only that this Daemon has no diagnostics", async () => {
    await load();
    const html = render(["usage-ledger"]);
    expect(html).toContain("이 Daemon은 진단 화면을 지원하지 않습니다");
    expect(html).not.toContain("<section");
    expect(html).not.toContain(sample.events![0].message);
  });
});
