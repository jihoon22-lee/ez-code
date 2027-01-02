// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import { projectAccessPath, savedAnswersPath } from "../../lib/project-boundary";
import type { ProjectAccess, Provider, SavedAnswers } from "../../lib/types";
import { connectEventStream, disconnectEventStream, useAppStore } from "../../store/app-store";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ProjectPermissions } from "./ProjectPermissions";

const path = projectAccessPath("p");
const savedPath = savedAnswersPath("p");
const day = Date.UTC(2026, 11, 28, 3);
const nothing: ProjectAccess = { access: [], unknown: 0, earlier: { sessions: [], projects: [] }, checks: [] };
const all: ProjectAccess = {
  access: [
    { target: "docs", name: "문서 포털", kind: "use", created: day },
    { target: "a/b", name: "사내 인증", kind: "send", created: day },
  ],
  unknown: day,
  earlier: {
    projects: [{ id: "old/1", project: "p", provider: provider.id, target: "lib", targetName: "공통 라이브러리", workspace: "x",
      directory: "/work/library", files: true, shell: false, created: day }],
    sessions: [{ id: "g1", session: session.key, origin: "child", project: "p", workspace: "w", target: "docs", targetName: "문서 포털",
      action: "external_directory", pattern: "/work/docs/*", created: day, originTitle: "하위 작업" }],
  },
  checks: [],
};
const none: SavedAnswers = { saved: [], removed: [], unread: [] };
const answers: SavedAnswers = {
  saved: [
    { id: "s/1", provider: provider.id, action: "shell", resource: "go test *", opens: [] },
    { id: "s2", provider: provider.id, action: "external_directory", resource: "/work/docs/*", opens: ["문서 포털"] },
    { id: "s3", provider: provider.id, action: "webfetch", resource: "*", opens: [] },
    { id: "s4", provider: provider.id, action: "new_tool", resource: "x", opens: [] },
  ],
  removed: [], unread: [],
};
let list: ProjectAccess;
let saved: SavedAnswers;
let response: (r: Call) => unknown;
const { get, button, click, render, writes, calls } = componentFixture((r) => response(r));
beforeEach(() => {
  list = structuredClone(all);
  saved = none;
  response = ({ url }) => (url === path ? list : url === savedPath ? saved : {});
});
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-access]"));
const reads = (url: string) => calls.filter((c) => c.method === "GET" && c.url === url).length;
const said = () => useToasts.getState().items.at(-1);
const show = () => render(<ProjectPermissions project={useAppStore.getState().projects[0]!} questions={[]} />);

it("begins with what runs without a question, and asks before either is turned on", async () => {
  await show();
  const [auto, hooks, ...more] = document.querySelectorAll<HTMLElement>("[role=switch]");
  expect(more).toHaveLength(0);
  await click(auto!);
  await click(hooks!);
  expect(useUI.getState()).toMatchObject({ autoProjectId: "p", hooksQuestion: { project: "p" } });
  expect(writes()).toEqual([]);
});

it("lists what was allowed, what for and since when, and the earlier grants with their own scope", async () => {
  await show();
  const [docs, auth, unknown, library, once] = rows().map((r) => r.textContent!);
  expect(docs).toContain("문서 포털파일 읽기·쓰기, 명령, 내용 첨부");
  expect(docs).toContain("2026년 12월 28일");
  expect(auth).toContain("사내 인증내용 보내기에만");
  expect(unknown).toContain("어느 폴더를 쓰는지 알 수 없는 명령변수나 계산된 경로가 들어 있는 명령을 묻지 않고 실행합니다.");
  expect(library).toContain("공통 라이브러리Local · 파일 읽기·쓰기/work/library");
  expect(once).toContain(`문서 포털${session.title} 세션에만/work/docs/*`);
  expect(rows()).toHaveLength(5);
  expect(get("[data-project-access=earlier]").textContent).toContain("이전 버전에서 허용한 범위");
  expect(get("[data-project-access='']").contains(rows()[3]!)).toBe(false);
  // The switch stands first: it is about the same questions.
  expect(document.querySelector("[role=switch]")!.compareDocumentPosition(rows()[0]!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
});

it.each([
  [0, `${path}/use/docs`], [1, `${path}/send/a%2Fb`], [2, `${path}/unknown/-`],
  [3, "/api/projects/p/boundary/grants/old%2F1"], [4, `/api/sessions/${encodeURIComponent(session.key)}/boundary/grants/g1`],
])("takes back entry %i where it was given", async (at, url) => {
  await show();
  await click(rows()[at]!.querySelector("button")!);
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "DELETE", url });
  expect(said()).toMatchObject({ kind: "success", title: "허락을 취소했습니다. 다음부터 다시 묻습니다." });
  // Read again at once: the event can be late.
  expect(reads(path)).toBe(2);
});

it("tells the buttons apart for a screen reader, and takes one at a time", async () => {
  const deletion = pending<Response>();
  const answer = response;
  response = (r) => (r.method === "DELETE" ? deletion.promise : answer(r));
  await show();
  await click("사내 인증 허락 취소");
  expect(button("어느 폴더를 쓰는지 알 수 없는 명령 허락 취소").disabled).toBe(true);
  await act(async () => { deletion.resolve(new Response("이미 취소되었거나 없는 허락입니다.", { status: 404 })); });
  expect(button("어느 폴더를 쓰는지 알 수 없는 명령 허락 취소").disabled).toBe(false);
  expect(said()).toMatchObject({ kind: "error", title: "허락을 취소하지 못했습니다", detail: "이미 취소되었거나 없는 허락입니다." });
  expect(rows()).toHaveLength(5);
});

it("says so when nothing is allowed yet, and tells that from a list it could not read", async () => {
  let failed = true;
  response = ({ url }) => (url === savedPath ? saved : url !== path ? {} : failed ? new Response("조회 실패", { status: 503 }) : nothing);
  await show();
  const section = get("[data-project-access]");
  expect(section.querySelector("[role=alert]")?.textContent).toContain("허락 목록을 불러오지 못했습니다.");
  expect(section.textContent).not.toContain("허락한 프로젝트가 없습니다");
  failed = false;
  await click("다시 시도");
  expect(section.querySelector("[role=alert]")).toBeNull();
  expect(section.textContent).toContain("허락한 프로젝트가 없습니다. 에이전트가 다른 프로젝트를 쓰려고 하면 그때 묻습니다.");
  expect(document.querySelector("[data-project-access=earlier]")).toBeNull();
});

it("follows what another device allows or takes back, and what a Provider keeps", async () => {
  let stream!: EventTarget;
  vi.stubGlobal("EventSource", class extends EventTarget {
    static OPEN = 1;
    readyState = 1;
    constructor() { super(); stream = this; }
    close() { this.readyState = 2; }
  });
  connectEventStream([session.key]);
  try {
    await show();
    const publish = async (info: object) => {
      const before = [reads(path), reads(savedPath)];
      await act(async () => { stream.dispatchEvent(new MessageEvent("boundary", { data: JSON.stringify(info) })); });
      return [reads(path) - before[0]!, reads(savedPath) - before[1]!];
    };
    list = { ...nothing, access: all.access.slice(0, 1) };
    expect(await publish({ project: "docs" })).toEqual([0, 0]);
    expect(rows()).toHaveLength(5);
    expect(await publish({ project: project.id })).toEqual([1, 0]);
    expect(rows()).toHaveLength(1);
    expect(await publish({ session: session.key })).toEqual([1, 0]);
    expect(await publish({ session: "elsewhere~ses" })).toEqual([0, 0]);
    expect(await publish({ provider: provider.id })).toEqual([0, 1]);
  } finally {
    disconnectEventStream();
  }
});

// What was answered "계속 허용".
const savedRows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-saved]"));
const savedGroup = () => get("[data-boundary=saved]");

it("lists what was allowed for good, of which kind it is and who keeps it, and takes one back", async () => {
  saved = structuredClone(answers);
  await show();
  expect(savedRows().map((r) => r.querySelector("div")!.textContent)).toEqual([
    "go test *명령 · Local에 저장됨",
    "/work/docs/*폴더 · Local에 저장됨 · 묻지 않고 여는 다른 프로젝트: ‘문서 포털’",
    "모두웹 접속 · Local에 저장됨",
    // A kind without a word of its own keeps the Provider's.
    "xnew_tool · Local에 저장됨",
  ]);
  saved.saved.shift();
  await click("go test * 허락 취소");
  expect(writes()).toMatchObject([{ method: "DELETE", url: `${savedPath}/fixture/s%2F1` }]);
  expect(said()).toMatchObject({ kind: "success", title: "허락을 취소했습니다. 다음부터 다시 묻습니다." });
  expect(savedRows().map((r) => r.dataset.saved)).toEqual(["/work/docs/*", "*", "x"]);
});

it("keeps what could not be taken back, with the reason", async () => {
  saved = answers;
  const answer = response;
  response = (r) => (r.method === "DELETE" ? new Response("저장된 ‘계속 허용’을 읽지 못했습니다.", { status: 502 }) : answer(r));
  await show();
  await click("go test * 허락 취소");
  expect(said()).toMatchObject({ kind: "error", title: "허락을 취소하지 못했습니다", detail: "저장된 ‘계속 허용’을 읽지 못했습니다." });
  expect(savedRows()).toHaveLength(4);
  expect(button("go test * 허락 취소").disabled).toBe(false);
});

it("names the Provider that could not be asked instead of saying there is nothing, and asks again once it is back", async () => {
  const off: Provider = { ...provider, lifecycle: "stopped", health: { process: false, api: false, stream: false } };
  useAppStore.setState({ providers: [off] });
  saved = { ...none, unread: [provider.id] };
  await show();
  expect(savedGroup().textContent).toContain("Local에 저장된 것은 읽지 못했습니다.");
  expect(savedGroup().textContent).not.toContain("계속 허용한 명령이 없습니다");
  saved = none;
  await act(async () => useAppStore.setState({ providers: [provider] }));
  expect(reads(savedPath)).toBe(2);
  expect(savedGroup().textContent).toContain("계속 허용한 명령이 없습니다. 승인 카드에서 ‘계속 허용’을 고르면 여기에 나옵니다.");
  // Beside what the others keep, it stands below the list.
  saved = { ...answers, unread: [provider.id] };
  await act(async () => useAppStore.setState({ providers: [off] }));
  expect(savedRows()).toHaveLength(4);
  expect(savedGroup().textContent).toContain("Local에 저장된 것은 읽지 못했습니다.");
});

it("tells a list that could not be read from an empty one, and asks again on request", async () => {
  let failed = true;
  response = ({ url }) => (url === path ? list : url !== savedPath ? {} : failed ? new Response("", { status: 503 }) : answers);
  await show();
  expect(savedGroup().querySelector("[role=alert]")?.textContent).toContain("저장된 ‘계속 허용’을 읽지 못했습니다.");
  failed = false;
  await click(button("다시 시도", savedGroup()));
  expect(savedRows()).toHaveLength(4);
});

it("shows apart what ez-code took away by itself", async () => {
  saved = { ...none, removed: [{ id: "r", provider: provider.id, project: "p", action: "external_directory", resource: "/work/*", opens: ["문서 포털"], workspace: "w", found: day, removed: Date.now() - 3 * 60_000 }] };
  await show();
  const removed = get("[data-boundary=saved-removed]");
  expect(removed.textContent).toContain("ez-code가 지운 ‘계속 허용’/work/*폴더 · Local에 저장됨 · 묻지 않고 여는 다른 프로젝트: ‘문서 포털’3분 전");
  expect(removed.querySelector("button")).toBeNull();
});

it("has no such list where no Provider keeps one that can be read", async () => {
  useAppStore.setState({ providers: [{ ...provider, protocol: "codex-app-server" }] });
  await show();
  expect(document.querySelector("[data-boundary=saved]")).toBeNull();
  expect(reads(savedPath)).toBe(0);
});

// How the folders of a request are told.
const checks = () => document.querySelector("[data-boundary=checks]");

it("distinguishes a disabled hook from a fallback and a workspace awaiting its first turn", async () => {
  const external: Provider = { ...provider, id: "operator", name: "External", pluginPolicy: "disabled" };
  const applied: Provider = { ...provider, capabilities: { ...provider.capabilities, projectScope: "applied" } };
  useAppStore.setState({ providers: [external, applied] });
  list = { ...nothing, checks: [
    { provider: provider.id, active: 1, basic: 0, pending: 1, locations: {} },
    { provider: external.id, active: 0, basic: 2, pending: 0, locations: {} },
    { provider: "removed", active: 4, basic: 0, pending: 0, locations: {} },
  ] };
  await show();
  expect(checks()!.textContent).toContain("Local정밀 검사 1곳 · 첫 실행 때 확인 1곳");
  expect(checks()!.textContent).toContain("External기본 검사 2곳");
  expect(checks()!.textContent).not.toContain("4곳");
  expect(checks()!.textContent).toContain("프로젝트 경계 검사만 켜기");
  act(() => useAppStore.setState({ providers: [{ ...external, boundaryPlugin: true }, applied] }));
  expect(checks()!.textContent).toContain("명령에 적힌 글자로만");
  expect(checks()!.textContent).not.toContain("프로젝트 경계 검사만 켜기");
});

it("names the folders only where they differ or one is not told of", async () => {
  useAppStore.setState({ providers: [{ ...provider, capabilities: { ...provider.capabilities, projectScope: "applied" } }] });
  list = { ...nothing, checks: [{ provider: provider.id, active: 1, basic: 0, pending: 0, locations: { w: "active" } }] };
  await show();
  expect(checks()!.textContent).toContain("정밀 검사 1곳");
  expect(checks()!.textContent).not.toContain("/fixture");
  const second = { id: "old", host: "h", directory: "/old" };
  await act(async () => useAppStore.setState({ projects: [{ ...project, workspaces: [...project.workspaces, second] }] }));
  await show();
  expect(checks()!.textContent).toContain("정밀 검사/fixture");
  expect(checks()!.textContent).toContain("상태 확인 필요/old");
});

it("says what of the rules does not hold at a running Provider, and nothing about the others", async () => {
  const scoped = (id: string, name: string, projectScope: "applied" | "open" | "unverified", over: Partial<Provider> = {}, reason = ""): Provider =>
    ({ ...provider, id, name, ...over, capabilities: { ...provider.capabilities, verifiedDistribution: true, projectScope, reasons: { projectScope: reason } } });
  list = nothing;
  useAppStore.setState({ providers: [
    scoped("one", "관리형", "applied"),
    scoped("two", "외부", "open", {}, "저장된 ‘계속 허용’이 다른 프로젝트의 경로를 열어 두었습니다."),
    scoped("off", "정지", "unverified", { lifecycle: "stopped" }),
  ] });
  await show();
  expect(checks()!.textContent).toBe("다른 프로젝트인지 알아내는 방법외부프로젝트 경계 규칙 저장된 허용으로 열림 · 저장된 ‘계속 허용’이 다른 프로젝트의 경로를 열어 두었습니다.");
  const external = scoped("ext", "사내", "unverified", {}, "비고정 배포 파일입니다.");
  external.capabilities = { ...external.capabilities, verifiedDistribution: false };
  act(() => useAppStore.setState({ providers: [external] }));
  expect(checks()!.textContent).toContain("배포 파일 자동 검증 대상 외 · 비고정 배포 파일입니다.");
  act(() => useAppStore.setState({ providers: [scoped("one", "관리형", "applied")] }));
  expect(checks()).toBeNull();
});
