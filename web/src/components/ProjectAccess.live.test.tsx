// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, provider, session, type Call } from "../../tests/component-fixture";
import { PROJECT_SCOPE_FEATURE } from "../lib/project-boundary";
import type { ProjectAccess } from "../lib/types";
import { connectEventStream, disconnectEventStream, useAppStore } from "../store/app-store";
import { useToasts } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ProjectBoundarySection } from "./ProjectBoundary";

const path = "/api/projects/p/access";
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
let list: ProjectAccess;
let response: (r: Call) => unknown;
const { get, button, click, render, writes, calls } = componentFixture((r) => response(r));
beforeEach(() => {
  list = structuredClone(all);
  response = ({ url }) => (url === path ? list : {});
  useAppStore.setState({ features: [PROJECT_SCOPE_FEATURE] });
});
const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-access]"));
const show = () => render(<ProjectBoundarySection project={project} />);

it("lists what was allowed, what for and since when, and the earlier grants with their own scope", async () => {
  await show();
  const [docs, auth, unknown, library, once] = rows().map((r) => r.textContent!);
  expect(docs).toContain("문서 포털파일 읽기·쓰기, 명령, 내용 첨부");
  expect(docs).toContain("2026년 12월 28일");
  expect(auth).toContain("사내 인증내용 보내기에만");
  expect(unknown).toContain("경로를 알 수 없는 명령변수나 계산된 경로가 들어 있어");
  expect(library).toContain("공통 라이브러리Local · 파일 읽기·쓰기/work/library");
  expect(once).toContain(`문서 포털${session.title} 세션에만/work/docs/*`);
  expect(rows()).toHaveLength(5);
  expect(get("[data-project-access]").textContent).toContain("이전 버전에서 허용한 범위");
});

it.each([
  [0, `${path}/use/docs`], [1, `${path}/send/a%2Fb`], [2, `${path}/unknown/-`],
  [3, "/api/projects/p/boundary/grants/old%2F1"], [4, `/api/sessions/${encodeURIComponent(session.key)}/boundary/grants/g1`],
])("takes back entry %i where it was given", async (at, url) => {
  await show();
  await click(rows()[at]!.querySelector("button")!);
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ method: "DELETE", url });
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "success", title: "허락을 취소했습니다. 다음부터 다시 묻습니다." });
  // Read again at once: the event can be late.
  expect(calls.filter((c) => c.url === path)).toHaveLength(2);
});

it("tells the buttons apart for a screen reader, and takes one at a time", async () => {
  const deletion = pending<Response>();
  response = ({ method, url }) => (method === "DELETE" ? deletion.promise : url === path ? list : {});
  await show();
  await click("사내 인증 허락 취소");
  expect(button("경로를 알 수 없는 명령 허락 취소").disabled).toBe(true);
  await act(async () => { deletion.resolve(new Response("이미 취소되었거나 없는 허락입니다.", { status: 404 })); });
  expect(button("경로를 알 수 없는 명령 허락 취소").disabled).toBe(false);
  expect(useToasts.getState().items.at(-1)).toMatchObject({ kind: "error", title: "허락을 취소하지 못했습니다", detail: "이미 취소되었거나 없는 허락입니다." });
  expect(rows()).toHaveLength(5);
});

it("says so when nothing is allowed yet, and tells that from a list it could not read", async () => {
  let failed = true;
  response = ({ url }) => (url !== path ? {} : failed ? new Response("조회 실패", { status: 503 }) : nothing);
  await show();
  const section = get("[data-project-access]");
  expect(section.querySelector("[role=alert]")?.textContent).toContain("허락 목록을 불러오지 못했습니다.");
  expect(section.textContent).not.toContain("허락한 프로젝트가 없습니다");
  failed = false;
  await click("다시 시도");
  expect(section.querySelector("[role=alert]")).toBeNull();
  expect(section.textContent).toContain("허락한 프로젝트가 없습니다. 에이전트가 다른 프로젝트를 쓰려고 하면 그때 묻습니다.");
});

it("comes into view with the focus when a card leads here, and only then", async () => {
  const scrolled = vi.spyOn(HTMLElement.prototype, "scrollIntoView").mockImplementation(() => {});
  useUI.getState().setProjectSettingsId(project.id);
  await show();
  expect(scrolled).not.toHaveBeenCalled();
  await act(async () => useUI.getState().setProjectSettingsId(project.id, "access"));
  expect(scrolled).toHaveBeenCalledOnce();
  // With the switch above the list, which is about the same questions.
  const section = get("[data-boundary=settings]");
  expect(document.activeElement).toBe(section);
  expect(section.querySelector("[role=switch]")).toBeTruthy();
  // A later reading of the list does not take the focus again.
  button("사내 인증 허락 취소").focus();
  await click("사내 인증 허락 취소");
  expect(scrolled).toHaveBeenCalledOnce();
});

it("follows what another device allows or takes back", async () => {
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
      const before = calls.length;
      await act(async () => { stream.dispatchEvent(new MessageEvent("boundary", { data: JSON.stringify(info) })); });
      return calls.slice(before).filter((c) => c.url === path).length;
    };
    list = { ...nothing, access: all.access.slice(0, 1) };
    expect(await publish({ project: "docs" })).toBe(0);
    expect(rows()).toHaveLength(5);
    expect(await publish({ project: project.id })).toBe(1);
    expect(rows()).toHaveLength(1);
    expect(await publish({ session: session.key })).toBe(1);
    expect(await publish({ session: "elsewhere~ses" })).toBe(0);
  } finally {
    disconnectEventStream();
  }
});
