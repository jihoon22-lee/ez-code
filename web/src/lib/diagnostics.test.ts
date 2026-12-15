import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "./api";
import {
  canonicalHeaderKey,
  catalogLabel,
  crashKindLabel,
  daemonNow,
  endpointOrigin,
  eventHandlingDetail,
  eventHandlingLabel,
  eventTypes,
  fetchDiagnostics,
  filterEvents,
  headersToReenter,
  levelLabel,
  lifecycleLabel,
  makeStoreBackup,
  queueCounts,
  roleLabel,
  sameCollector,
  fetchTelemetrySettings,
  saveTelemetry,
  sessionCounts,
  storeBackupURL,
  supervisorNote,
  supervisorReason,
  telemetryChanged,
  telemetryForm,
  telemetryUpdate,
  timeAgo,
  timeUntil,
  unknownEventTypes,
  writeRefusedLabel,
  type DiagnosticsEvent,
  type NativeEventProviderCounts,
  type Diagnostics,
  type TelemetryForm,
  type TelemetrySettings,
} from "./diagnostics";
import {
  DIAGNOSTICS_FEATURE,
  hasDiagnostics,
  hasNativeEventCounts,
  hasTelemetry,
  hasTelemetrySpans,
  NATIVE_EVENT_COUNTS_FEATURE,
  TELEMETRY_FEATURE,
  TELEMETRY_SPANS_FEATURE,
} from "./diagnostics-features";
import diagnosticsSource from "./diagnostics-fixture/diagnostics.json?raw";
import telemetrySource from "./diagnostics-fixture/telemetry.json?raw";

const stored: TelemetrySettings = { enabled: true, endpoint: "http://127.0.0.1:4318/v1/traces", headers: ["Authorization", "X-Team"], since: 1 };

afterEach(() => vi.unstubAllGlobals());

/** The real API wrapper over a stubbed fetch, so these see what goes over the wire. */
function stubFetch(answer: () => Response) {
  const fetch = vi.fn(async (_url: string, _init: RequestInit) => answer());
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const json = (status: number, body: string) => new Response(body, { status, headers: { "content-type": "application/json" } });

describe("the store backup requests", () => {
  const plain = (status: number, body: string) => new Response(body, { status, headers: { "content-type": "text/plain; charset=utf-8" } });

  it("POSTs to /api/diagnostics/store/backups and returns the new backup", async () => {
    const made = { name: "projects-20261213T081500Z.sqlite", at: 1796912499000, size: 81920 };
    const fetch = stubFetch(() => json(200, JSON.stringify(made)));
    await expect(makeStoreBackup()).resolves.toEqual({ ok: true, backup: made });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/diagnostics/store/backups");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("same-origin");
  });

  it("returns the Daemon's own sentence when it refuses or fails", async () => {
    stubFetch(() => plain(409, "다른 백업을 만드는 중입니다.\n"));
    await expect(makeStoreBackup()).resolves.toEqual({ ok: false, error: "다른 백업을 만드는 중입니다." });
    stubFetch(() => plain(500, "저장소 백업을 만들지 못했습니다. 디스크 여유 공간과 저장소 상태를 확인하세요.\n"));
    await expect(makeStoreBackup()).resolves.toEqual({
      ok: false,
      error: "저장소 백업을 만들지 못했습니다. 디스크 여유 공간과 저장소 상태를 확인하세요.",
    });
  });

  it("links each backup by its name", () => {
    expect(storeBackupURL("projects-20261213T081500Z.sqlite")).toBe("/api/diagnostics/store/backups/projects-20261213T081500Z.sqlite");
  });

  it("names each kind of refused write", () => {
    expect(["full", "readonly", "busy", "io", "corrupt", "timeout", "other"].map((k) => writeRefusedLabel(k))).toEqual([
      "디스크 공간 부족",
      "읽기 전용",
      "잠김",
      "입출력 오류",
      "손상",
      "시간 초과",
      "기타",
    ]);
  });
});

describe("the diagnostics API", () => {
  it("reads GET /api/diagnostics with the session cookie", async () => {
    const fetch = stubFetch(() => json(200, diagnosticsSource));
    const data = await fetchDiagnostics();
    expect(data.events?.[0].code).toBe("native.request");
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/diagnostics");
    expect(init.method).toBe("GET");
    expect(init.credentials).toBe("same-origin");
  });

  it("does not take an answer that is not an object", async () => {
    stubFetch(() => new Response("<!doctype html>", { status: 200, headers: { "content-type": "text/html" } }));
    await expect(fetchDiagnostics()).rejects.toThrow("진단 정보를 읽지 못했습니다.");
  });

  it("keeps a missing route a 404, the sign of a Daemon from before diagnostics", async () => {
    stubFetch(() => new Response("404 page not found\n", { status: 404 }));
    const err = await fetchDiagnostics().catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(404);
  });

  it("reads GET /api/telemetry with the session cookie, as the settings", async () => {
    const fetch = stubFetch(() => json(200, telemetrySource));
    await expect(fetchTelemetrySettings()).resolves.toEqual(JSON.parse(telemetrySource));
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/telemetry");
    expect(init.method).toBe("GET");
    expect(init.credentials).toBe("same-origin");
    stubFetch(() => new Response("<!doctype html>", { status: 200, headers: { "content-type": "text/html" } }));
    await expect(fetchTelemetrySettings()).rejects.toThrow("내보내기 설정을 읽지 못했습니다.");
  });

  it("keeps the address and header names out of the diagnostics fixture, and the fixtures apart", () => {
    const status = (JSON.parse(diagnosticsSource) as Diagnostics).telemetry!;
    expect(status).toMatchObject({ enabled: true, configured: true, headerCount: 1 });
    expect(Object.keys(status)).not.toContain("endpoint");
    expect(Object.keys(status)).not.toContain("headers");
    expect(Object.keys(JSON.parse(telemetrySource)).sort()).toEqual(["enabled", "endpoint", "experimental", "headers", "since"]);
  });

  it("saves with PUT /api/telemetry through the API wrapper, body as given", async () => {
    const fetch = stubFetch(() => json(200, telemetrySource));
    const body = { enabled: true, endpoint: "http://127.0.0.1:9", headers: [{ name: "Authorization", value: "Bearer x" }, { name: "X-Team" }] };
    await expect(saveTelemetry(body)).resolves.toEqual(JSON.parse(telemetrySource));
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/telemetry");
    expect(init.method).toBe("PUT");
    expect(init.credentials).toBe("same-origin");
    expect(init.headers).toEqual({ "Content-Type": "application/json" });
    expect(JSON.parse(String(init.body))).toEqual(body);
  });

  it("gives the Daemon's plain-text refusal as the error message, as it is", async () => {
    const refusal = "보낼 주소가 바뀌었습니다. 저장된 Authorization 헤더의 값을 다시 입력하세요.";
    stubFetch(() => new Response(`${refusal}\n`, { status: 400, headers: { "content-type": "text/plain; charset=utf-8" } }));
    await expect(saveTelemetry({ enabled: true, endpoint: "http://localhost:9", headers: [{ name: "Authorization" }] })).rejects.toMatchObject({
      status: 400,
      message: refusal,
    });
  });
});

/** The stored form with edits applied to it. */
function edited(change: (f: TelemetryForm) => TelemetryForm, from: TelemetrySettings = stored): TelemetryForm {
  return change(telemetryForm(from));
}

describe("feature gates", () => {
  it("offers the screen and the export only when the Daemon announced them", () => {
    expect(hasDiagnostics([])).toBe(false);
    expect(hasDiagnostics(["usage-ledger", DIAGNOSTICS_FEATURE])).toBe(true);
    expect(hasTelemetry([DIAGNOSTICS_FEATURE])).toBe(false);
    expect(hasTelemetry([DIAGNOSTICS_FEATURE, TELEMETRY_FEATURE])).toBe(true);
    expect([DIAGNOSTICS_FEATURE, TELEMETRY_FEATURE]).toEqual(["diagnostics-v1", "telemetry-otlp-v1"]);
  });

  it("offers the turn and tool call spans only with telemetry-otlp-v2", () => {
    expect(hasTelemetrySpans([])).toBe(false);
    expect(hasTelemetrySpans([DIAGNOSTICS_FEATURE, TELEMETRY_FEATURE])).toBe(false);
    expect(hasTelemetrySpans([TELEMETRY_FEATURE, TELEMETRY_SPANS_FEATURE])).toBe(true);
    expect(TELEMETRY_SPANS_FEATURE).toBe("telemetry-otlp-v2");
  });

  it("shows the Native event counts only with native-event-counts-v1", () => {
    expect(hasNativeEventCounts([DIAGNOSTICS_FEATURE, "store-status-v1"])).toBe(false);
    expect(hasNativeEventCounts([DIAGNOSTICS_FEATURE, NATIVE_EVENT_COUNTS_FEATURE])).toBe(true);
    expect(NATIVE_EVENT_COUNTS_FEATURE).toBe("native-event-counts-v1");
  });
});

describe("the collector an address goes to", () => {
  it("is the scheme, host and port, in any case, whatever the path", () => {
    expect(endpointOrigin("http://127.0.0.1:4318/v1/traces")).toBe("http://127.0.0.1:4318");
    expect(endpointOrigin("  HTTPS://Collector.Example.COM:443/x  ")).toBe("https://collector.example.com:443");
    expect(sameCollector("http://127.0.0.1:4318/v1/traces", "http://127.0.0.1:4318")).toBe(true);
    expect(sameCollector("http://LOCALHOST:9/a", "http://localhost:9/b")).toBe(true);
  });

  it("differs by scheme, host or port", () => {
    expect(sameCollector("http://127.0.0.1:4318", "https://127.0.0.1:4318")).toBe(false);
    expect(sameCollector("http://127.0.0.1:4318", "http://127.0.0.1:4319")).toBe(false);
    expect(sameCollector("http://127.0.0.1:9", "http://localhost:9")).toBe(false);
  });

  it("compares the port as written, as the Daemon does: an implied default port is another collector", () => {
    expect(sameCollector("http://collector", "http://collector:80")).toBe(false);
    expect(sameCollector("https://collector/v1/traces", "https://collector:443/v1/traces")).toBe(false);
  });

  it("ignores credentials before the host and keeps an IPv6 host with its port", () => {
    expect(endpointOrigin("http://user:pw@collector:4318/")).toBe("http://collector:4318");
    expect(endpointOrigin("http://[::1]:4318/v1/traces")).toBe("http://[::1]:4318");
  });

  it("is none for what is not an http(s) address, and no stored address keeps a value", () => {
    for (const raw of ["", "127.0.0.1:4318", "ftp://host/", "http://", "http:/host", "//host:1"]) {
      expect(endpointOrigin(raw), raw).toBeNull();
    }
    expect(sameCollector("", "")).toBe(false);
    expect(sameCollector("", "http://127.0.0.1:4318")).toBe(false);
  });
});

describe("header names", () => {
  it("are canonical the way the Daemon stores them", () => {
    expect(canonicalHeaderKey("authorization")).toBe("Authorization");
    expect(canonicalHeaderKey("x-api-KEY")).toBe("X-Api-Key");
    expect(canonicalHeaderKey("dd_api_key")).toBe("Dd_api_key");
    // Not a token: left as it is, and the Daemon refuses it.
    expect(canonicalHeaderKey("bad name")).toBe("bad name");
  });
});

describe("the PUT body", () => {
  it("sends a stored header the user left alone by name only, so its value stays", () => {
    expect(telemetryUpdate(telemetryForm(stored))).toEqual({
      enabled: true,
      endpoint: "http://127.0.0.1:4318/v1/traces",
      headers: [{ name: "Authorization" }, { name: "X-Team" }],
    });
    // No `value` key at all: an empty string would be a value, and the Daemon refuses it.
    for (const header of telemetryUpdate(telemetryForm(stored)).headers) expect("value" in header).toBe(false);
  });

  it("leaves a removed header out, which deletes it", () => {
    const form = edited((f) => ({ ...f, headers: f.headers.filter((h) => h.name !== "X-Team") }));
    expect(telemetryUpdate(form).headers).toEqual([{ name: "Authorization" }]);
  });

  it("sends a typed value as typed, for a stored header and a new one", () => {
    const form = edited((f) => ({
      ...f,
      headers: [
        { ...f.headers[0], value: "Bearer new-token" },
        f.headers[1],
        { id: "new:1", name: " X-Scope-OrgID ", value: "tenant 1", stored: false },
      ],
    }));
    expect(telemetryUpdate(form).headers).toEqual([
      { name: "Authorization", value: "Bearer new-token" },
      { name: "X-Team" },
      { name: "X-Scope-OrgID", value: "tenant 1" },
    ]);
  });

  it("drops a row added and left empty, treats a blank value as none, and trims the address", () => {
    const form = edited((f) => ({
      ...f,
      endpoint: "  http://127.0.0.1:9  ",
      headers: [
        { ...f.headers[0], value: "   " },
        { id: "new:2", name: "", value: "", stored: false },
      ],
    }));
    expect(telemetryUpdate(form)).toEqual({ enabled: true, endpoint: "http://127.0.0.1:9", headers: [{ name: "Authorization" }] });
  });

  it("has exactly the fields the Daemon accepts", () => {
    const body = telemetryUpdate(edited((f) => ({ ...f, headers: [{ ...f.headers[0], value: "v" }] })));
    expect(Object.keys(body).sort()).toEqual(["enabled", "endpoint", "headers"]);
    expect(Object.keys(body.headers[0]).sort()).toEqual(["name", "value"]);
  });

  it("counts as changed only when saving would send something else", () => {
    const base = telemetryForm(stored);
    expect(telemetryChanged(base, base)).toBe(false);
    expect(telemetryChanged(edited((f) => ({ ...f, headers: [...f.headers, { id: "new:3", name: "", value: "", stored: false }] })), base)).toBe(false);
    expect(telemetryChanged(edited((f) => ({ ...f, enabled: false })), base)).toBe(true);
    expect(telemetryChanged(edited((f) => ({ ...f, headers: [{ ...f.headers[0], value: "x" }, f.headers[1]] })), base)).toBe(true);
  });

  it("shows stored names with empty values, and a missing status as a disabled empty form", () => {
    expect(telemetryForm(stored).headers).toEqual([
      { id: "stored:Authorization", name: "Authorization", value: "", stored: true },
      { id: "stored:X-Team", name: "X-Team", value: "", stored: true },
    ]);
    expect(telemetryForm(undefined)).toEqual({ enabled: false, endpoint: "", headers: [] });
  });
});

describe("headers to enter again", () => {
  it("are none while the address goes to the same collector", () => {
    expect(headersToReenter(edited((f) => ({ ...f, endpoint: "http://127.0.0.1:4318" })), stored)).toEqual([]);
  });

  it("are the stored headers kept without a value once the collector changes", () => {
    const moved = edited((f) => ({ ...f, endpoint: "http://localhost:4318" }));
    expect(headersToReenter(moved, stored)).toEqual(["Authorization", "X-Team"]);
    // Typing a value or removing the header settles it.
    const typed = { ...moved, headers: [{ ...moved.headers[0], value: "Bearer x" }, moved.headers[1]] };
    expect(headersToReenter(typed, stored)).toEqual(["X-Team"]);
    expect(headersToReenter({ ...typed, headers: [typed.headers[0]] }, stored)).toEqual([]);
  });

  it("include a new row named like a stored header and left without a value", () => {
    const moved = edited((f) => ({ ...f, endpoint: "https://127.0.0.1:4318", headers: [{ id: "new:4", name: "authorization", value: "", stored: false }] }));
    expect(headersToReenter(moved, stored)).toEqual(["Authorization"]);
  });

  it("apply when the address is cleared with the export off, and when nothing was stored as the address", () => {
    expect(headersToReenter(edited((f) => ({ ...f, enabled: false, endpoint: "" })), stored)).toEqual(["Authorization", "X-Team"]);
    const noAddress: TelemetrySettings = { enabled: false, endpoint: "", headers: ["Authorization"], since: 0 };
    expect(headersToReenter(edited((f) => ({ ...f, endpoint: "http://127.0.0.1:9" }), noAddress), noAddress)).toEqual(["Authorization"]);
  });

  it("wait while the address is not one, or is missing with the export on: the Daemon refuses the address first", () => {
    expect(headersToReenter(edited((f) => ({ ...f, endpoint: "127.0.0.1:9" })), stored)).toEqual([]);
    expect(headersToReenter(edited((f) => ({ ...f, endpoint: "" })), stored)).toEqual([]);
  });

  it("are none when nothing is stored", () => {
    const none: TelemetrySettings = { enabled: false, endpoint: "", headers: [], since: 0 };
    const form = edited((f) => ({ ...f, endpoint: "http://h:1", headers: [{ id: "new:5", name: "Authorization", value: "", stored: false }] }), none);
    expect(headersToReenter(form, none)).toEqual([]);
    expect(headersToReenter(form, undefined)).toEqual([]);
  });
});

describe("times", () => {
  const now = 1_800_000_000_000;

  it("say how long ago", () => {
    expect(timeAgo(now - 2000, now)).toBe("방금");
    expect(timeAgo(now - 12_400, now)).toBe("12초 전");
    expect(timeAgo(now - 3 * 60_000 - 5000, now)).toBe("3분 전");
    expect(timeAgo(now - 2 * 3_600_000, now)).toBe("2시간 전");
    expect(timeAgo(now - 3 * 86_400_000, now)).toBe("3일 전");
    // A time a little ahead (two clocks) is not "in the future".
    expect(timeAgo(now + 800, now)).toBe("방금");
  });

  it("count down, rounding up", () => {
    expect(timeUntil(now + 4000, now)).toBe("4초 후");
    expect(timeUntil(now + 3200, now)).toBe("4초 후");
    expect(timeUntil(now + 90_000, now)).toBe("90초 후");
    expect(timeUntil(now + 5 * 60_000, now)).toBe("5분 후");
    expect(timeUntil(now + 3 * 3_600_000, now)).toBe("3시간 후");
    expect(timeUntil(now, now)).toBe("곧");
    expect(timeUntil(now - 1000, now)).toBe("곧");
  });

  it("read the Daemon's times by the Daemon's clock", () => {
    // Generated at 1000 by the Daemon, received at 6000 here: this clock is 5 s ahead.
    expect(daemonNow(9000, 1000, 6000)).toBe(4000);
    expect(daemonNow(9000, undefined, 6000)).toBe(9000);
    expect(daemonNow(9000, 1000, 0)).toBe(9000);
  });
});

describe("labels", () => {
  it("name crash kinds, event levels and roles in Korean", () => {
    expect(crashKindLabel("handler-panic")).toBe("요청 처리 중 오류");
    expect(crashKindLabel("lock-stall")).toBe("상태 잠금 지연");
    expect(crashKindLabel("runtime")).toBe("런타임 오류");
    expect(crashKindLabel("something-new")).toBe("something-new");
    expect(levelLabel("info")).toBe("정보");
    expect(levelLabel("warn")).toBe("경고");
    expect(levelLabel("error")).toBe("오류");
    expect(roleLabel("daemon")).toBe("Daemon");
    expect(roleLabel("gateway")).toBe("Gateway");
  });

  it("name Provider states and catalogs, and show an unknown value as it came", () => {
    expect(lifecycleLabel("restarting")).toBe("다시 시작 중");
    expect(lifecycleLabel("failed")).toBe("실패");
    expect(lifecycleLabel(undefined)).toBe("알 수 없음");
    expect(catalogLabel("empty")).toBe("비어 있음");
    expect(catalogLabel("unavailable")).toBe("사용할 수 없음");
    expect(catalogLabel("toString")).toBe("toString");
  });

  it("read the supervisor's usual notes in Korean and keep any other note as written", () => {
    expect(supervisorNote("running")).toBe("실행 중");
    expect(supervisorNote("waiting for the Daemon")).toBe("Daemon을 기다리는 중");
    expect(supervisorNote("did not start: boom")).toBe("did not start: boom");
    expect(supervisorNote(undefined)).toBe("기록 없음");
  });

  it("read a reason from its code, with the English detail only where the code carries one", () => {
    expect(supervisorNote("waiting for the Daemon", "waiting-for-daemon")).toBe("Daemon을 기다리는 중");
    expect(supervisorNote("another command is running", "another-command")).toBe("다른 명령이 실행 중이라 기다림");
    expect(supervisorNote("did not start: boom", "start-failed")).toBe("시작하지 못함 (did not start: boom)");
    expect(supervisorNote("running; its work stopped: jobs for 30 s (look 1 of 3)", "work-stopped")).toContain("실행 중이지만 작업이 멈춤 (running;");
  });

  it("show the English sentence when the code is unknown or absent (an older or newer supervisor)", () => {
    expect(supervisorReason("a new reason", "brand-new-code")).toBe("a new reason");
    expect(supervisorReason("another command is running")).toBe("another command is running");
    expect(supervisorReason("running", undefined)).toBe("실행 중");
    expect(supervisorReason("x", "toString")).toBe("x");
    expect(supervisorReason(undefined, "unknown")).toBe("기록 없음");
  });
});

describe("activity counts", () => {
  it("count sessions by what their status reads as", () => {
    expect(sessionCounts({ idle: 3, running: 1, busy: 2, failed: 0 })).toEqual({
      total: 6,
      parts: [
        { label: "대기", count: 3 },
        { label: "실행 중", count: 3 },
      ],
    });
    expect(sessionCounts(undefined)).toEqual({ total: 0, parts: [] });
  });

  it("count the queue and notice when it could not be read", () => {
    expect(queueCounts({ waiting: 2, blocked: 1 })).toEqual({
      total: 3,
      parts: [
        { label: "대기 중", count: 2 },
        { label: "중단됨", count: 1 },
      ],
      unreadable: false,
    });
    expect(queueCounts({ unreadable: true })).toEqual({ total: 0, parts: [], unreadable: true });
    expect(queueCounts({})).toEqual({ total: 0, parts: [], unreadable: false });
  });
});

describe("the level filter", () => {
  const events = ["info", "warn", "error", "warn"].map((level, i) => ({ at: i, level, code: `c${i}`, message: `m${i}` })) as DiagnosticsEvent[];

  it("keeps everything, warnings and errors, or errors only, in order", () => {
    expect(filterEvents(events, "all").map((e) => e.code)).toEqual(["c0", "c1", "c2", "c3"]);
    expect(filterEvents(events, "warn").map((e) => e.code)).toEqual(["c1", "c2", "c3"]);
    expect(filterEvents(events, "error").map((e) => e.code)).toEqual(["c2"]);
  });
});

describe("the Native event types", () => {
  const counts: NativeEventProviderCounts = {
    provider: "p1",
    total: 20,
    untyped: 0,
    overflow: 0,
    types: [
      { type: "session.status", handling: "handled", count: 5, first: 1, last: 2 },
      { type: "question.asked", handling: "unknown", count: 5, first: 1, last: 2 },
      { type: "session.text.delta", handling: "handled", count: 8, first: 1, last: 2 },
      { type: "message.part.updated", handling: "unknown", count: 1, first: 1, last: 2 },
      { type: "tui.toast.show", handling: "declared", count: 1, first: 1, last: 2 },
    ],
  };

  it("come the most frequent first, by name among equals, and leave the answer as it was", () => {
    expect(eventTypes(counts, "all").map((t) => t.type)).toEqual(["session.text.delta", "question.asked", "session.status", "message.part.updated", "tui.toast.show"]);
    expect(counts.types[0].type).toBe("session.status");
  });

  it("are only those the Daemon does not know with that filter", () => {
    expect(eventTypes(counts, "unknown").map((t) => t.type)).toEqual(["question.asked", "message.part.updated"]);
    expect(unknownEventTypes(counts)).toBe(2);
    expect(unknownEventTypes({ ...counts, types: [] })).toBe(0);
  });

  it("say in Korean what the Daemon does with each, and keep a handling it does not name", () => {
    expect(["handled", "declared", "unknown"].map(eventHandlingLabel)).toEqual(["처리함", "받기만 함", "모르는 종류"]);
    expect(eventHandlingLabel("later")).toBe("later");
    expect(eventHandlingDetail("unknown")).toContain("고정한 OpenCode 버전 어디에도 없는 종류입니다.");
    expect(eventHandlingDetail("later")).toBe("");
  });
});
