// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, key, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import { PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS } from "../../lib/project-trust";
import type { ProjectPart } from "../../lib/settings-parts";
import type { Project } from "../../lib/types";
import type { ProjectRemoval } from "../../lib/wire.gen";
import { useAppStore } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ProjectSettings } from "./ProjectSettings";

const another = { ...project, id: "q", name: "도구", workspaces: [{ id: "q1", directory: "/q", host: "h" }] };
const nextProvider = { ...provider, id: "other", name: "Other", models: ["other/model"], agents: ["plan"] };
const own: Project = {
  ...project, defaultProvider: provider.id, defaultAgent: "build", defaultModel: "mock/one",
  workspaces: [...project.workspaces, { id: "branch", host: "h", directory: "/branch", branch: "review" }],
};
let answer: (req: Call) => unknown;
const { render, button, click, get, writes, calls } = componentFixture((call) => {
  if (call.method === "GET") {
    if (call.url.endsWith("/commands")) return { version: "v1", commands: [] };
    if (call.url.endsWith("/access")) return { access: [], unknown: 0, earlier: { sessions: [], projects: [] }, checks: [] };
    if (call.url.endsWith("/saved-answers")) return { saved: [], removed: [], unread: [] };
  }
  return answer(call);
});

beforeEach(() => {
  answer = () => ({});
  useAppStore.setState({ providers: [provider, nextProvider], features: [PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS, "github-hosts-v1", "budget-v1"], projects: [own, another] });
  useUI.getState().openSession(session.key);
});
afterEach(() => editorBuffers.retain(["outside-fixture"]));

const at = (part: ProjectPart, id = project.id) => useUI.getState().openProjectSettings(id, part);
const open = (part: ProjectPart) => { at(part); return render(<ProjectSettings />); };
const text = () => document.body.textContent;
const said = () => useToasts.getState().items.at(-1);
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]");
/** What the label with this text is for. */
const field = <T extends HTMLElement = HTMLSelectElement>(label: string) => {
  const found = Array.from(document.querySelectorAll("label")).find((l) => l.textContent === label);
  expect(found, label).toBeTruthy();
  return document.getElementById(found!.htmlFor) as T;
};
const name = () => field<HTMLInputElement>("이름");
const leave = (el: HTMLElement) => act(async () => { el.focus(); el.blur(); });
async function choose(label: string, value: string) {
  const select = field(label);
  await act(async () => { select.value = value; select.dispatchEvent(new Event("change", { bubbles: true })); });
}
const shown = (select: HTMLSelectElement) => select.selectedOptions[0]!.textContent;
/** What another window or the Daemon made of the Project. */
const told = (change: Partial<Project>) => act(async () =>
  useAppStore.setState((s) => ({ projects: s.projects.map((p) => (p.id === project.id ? { ...p, ...change } : p)) })));
const status = () => get("p[role=status]").textContent;

it("keeps each setting as soon as it is chosen, and a name when its field is left", async () => {
  await open("basic");
  await click("즐겨찾기");
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: "/api/projects/p", body: { favorite: true, expected: { favorite: false } } });
  expect(status()).toBe("저장했습니다.");
  await input(name(), " 테스트 ");
  expect(writes()).toHaveLength(1);
  expect(status()).toBe("");
  await leave(name());
  expect(writes()[1]!.body).toEqual({ name: "테스트", expected: { name: "팀 노트" } });
  await input(name(), "또");
  await key(name(), "Enter");
  expect(writes()[2]!.body).toEqual({ name: "또", expected: { name: "테스트" } });
  // Leaving the field afterwards has nothing more to keep.
  await leave(name());
  expect(writes()).toHaveLength(3);
});

it("never keeps the previous provider's unavailable model or mode", async () => {
  await open("basic");
  await choose("Provider", nextProvider.id);
  expect(writes()[0]!.body).toMatchObject({ defaultProvider: "other", defaultModel: "", defaultAgent: "" });
  expect(shown(field("모델"))).toBe("지정 안 함");
  await choose("모델", "other/model");
  expect(writes()[1]!.body).toEqual({ defaultModel: "other/model", expected: { defaultProvider: "other", defaultModel: "" } });
});

it("leaves a rejected change as it was chosen, says why, and keeps it with the next", async () => {
  answer = () => new Response("요청 확인", { status: 409 });
  await open("basic");
  await choose("모델", "mock/two");
  expect(writes()[0]!.body).toEqual({ defaultModel: "mock/two", expected: { defaultProvider: provider.id, defaultModel: "mock/one" } });
  expect(get("[role=alert]").textContent).toContain("저장하지 못했습니다. 요청 확인");
  expect(field("모델").value).toBe("mock/two");
  // It stands on the screen already.
  expect(useToasts.getState().items).toEqual([]);
  answer = () => ({});
  await choose("모드", "plan");
  expect(writes()[1]!.body).toEqual({ defaultModel: "mock/two", defaultAgent: "plan",
    expected: { defaultProvider: provider.id, defaultModel: "mock/one", defaultAgent: "build" } });
  expect(document.querySelector("[role=alert]")).toBeNull();
});

it("names a default that cannot be offered now instead of showing that none is set", async () => {
  const off = { ...provider, lifecycle: "stopped", models: [], agents: [], health: { process: false, api: false, stream: false } } as typeof provider;
  useAppStore.setState({ providers: [off, nextProvider] });
  await open("basic");
  expect(shown(field("Provider"))).toBe("Local (실행 중이 아님)");
  expect([shown(field("모델")), shown(field("모드"))]).toEqual(["mock/one", "build"]);
  act(() => useAppStore.setState({ providers: [{ ...provider, models: ["mock/two"], agents: [] }, nextProvider] }));
  expect([shown(field("모델")), shown(field("모드"))]).toEqual(["mock/one (지금 목록에 없음)", "build (지금 목록에 없음)"]);
  act(() => useAppStore.setState({ providers: [nextProvider] }));
  expect(shown(field("Provider"))).toBe("fixture (등록 해제됨)");
  expect(writes()).toEqual([]);
});

it("leads to the budget of the Project", async () => {
  await open("basic");
  await click(Array.from(document.querySelectorAll("button")).find((b) => b.textContent?.startsWith("이 프로젝트의 예산"))!);
  expect(useUI.getState()).toMatchObject({ mainView: "usage", usageOf: { projects: ["p"], budget: true } });
});

it("shows another Project by itself although the save of the previous one is still on its way", async () => {
  const old = pending<unknown>();
  answer = () => old.promise;
  await open("basic");
  await click("즐겨찾기");
  expect(status()).toBe("저장하는 중…");
  await act(async () => at("basic", another.id));
  expect(name().value).toBe(another.name);
  expect(status()).toBe("");
  await act(async () => { old.resolve({}); });
  expect(status()).toBe("");
  expect(get("h1").textContent).toBe(another.name);
});

it("tells by a toast what could not be kept once its part is left", async () => {
  await open("basic");
  await input(name(), "바꾼 이름");
  answer = () => new Response("이름이 너무 깁니다.", { status: 400 });
  await act(async () => at("paths"));
  expect(writes()[0]!.body).toMatchObject({ name: "바꾼 이름" });
  expect(said()).toMatchObject({ kind: "error", title: "‘팀 노트’의 설정을 저장하지 못했습니다", detail: "이름이 너무 깁니다." });
  // What was typed is still there, with the reason.
  await act(async () => at("basic"));
  expect(name().value).toBe("바꾼 이름");
  expect(get("[role=alert]").textContent).toContain("이름이 너무 깁니다.");
});

it("says that a Project is not registered any more, and leads out", async () => {
  await open("paths");
  await act(async () => useAppStore.setState({ projects: [another] }));
  expect(text()).toContain("등록된 프로젝트가 아닙니다");
  await click("전체 프로젝트");
  expect(useUI.getState().mainView).toBe("overview");
});

// The same settings in two windows.
it("tracks renamed projects and only submits the current browser's favorite edit", async () => {
  await open("basic");
  await told({ name: "First browser" });
  expect(name().value).toBe("First browser");
  expect(get("h1").textContent).toBe("First browser");
  await click("즐겨찾기");
  expect(writes()[0]!.body).toEqual({ favorite: true, expected: { favorite: false } });
});

it("keeps the draft during a live conflict and saves only after the user saw the new value", async () => {
  await open("basic");
  await input(name(), "Mine");
  await told({ name: "Theirs" });
  expect(name().value).toBe("Mine");
  const question = get("[role=alert]");
  expect(question.textContent).toContain("같은 설정이 다른 창에서 바뀌었습니다.이름현재 저장값 · Theirs내 수정값 · Mine");
  await leave(name());
  expect(writes()).toHaveLength(0);
  await click("내 수정값으로 계속");
  expect(writes()[0]!.body).toEqual({ name: "Mine", expected: { name: "Theirs" } });
  expect(document.querySelector("[role=alert]")).toBeNull();
});

it("also handles a conflict before a live event and drops only the rejected fields", async () => {
  await open("basic");
  answer = () => Response.json({ message: "변경됨", project: { ...own, name: "Server" } }, { status: 409 });
  await input(name(), "Mine");
  await click("즐겨찾기");
  expect(name().value).toBe("Mine");
  answer = () => ({});
  await click("저장된 값 사용");
  expect(name().value).toBe("Server");
  expect(writes().at(-1)!.body).toEqual({ favorite: true, expected: { favorite: false } });
});

it("never moves a model selection to another provider without review", async () => {
  await open("basic");
  answer = () => new Response("", { status: 503 });
  await choose("모델", "mock/two");
  await told({ defaultProvider: "other", defaultModel: "other/model", defaultAgent: "plan" });
  expect(get("[role=alert]").textContent).toContain("모델과 모드도 선택한 Provider를 따릅니다.");
  const before = writes().length;
  await click("저장된 값 사용");
  expect(field("Provider").value).toBe("other");
  expect(field("모델").value).toBe("other/model");
  expect(writes()).toHaveLength(before);
});

it("accepts another browser choosing an identical name", async () => {
  await open("basic");
  await input(name(), "Same");
  await told({ name: "Same" });
  expect(document.querySelector("[role=alert]")).toBeNull();
  await leave(name());
  expect(writes()[0]!.body).toEqual({ name: "Same", expected: { name: "Same" } });
});

// The folders.
const removal = (over: Partial<ProjectRemoval> = {}): ProjectRemoval => ({ blocks: [], clears: [], grants: 0, ...over });
const terminal = { id: "terminal:1", kind: "terminal", title: "/fixture" } as const;
/** What the Daemon finds about taking a folder out, and what it answers when that is asked for. */
const removes = (look: unknown, end: () => unknown = () => new Response(null, { status: 204 })) => {
  answer = ({ method }) => (method === "POST" ? end() : look);
};
const takesOut = () => click("main · fixture 연결 해제");

it("takes a folder out without a question where nothing is in the way or would be lost", async () => {
  const look = pending<unknown>();
  removes(look.promise);
  await open("paths");
  await takesOut();
  expect(button("main · fixture 연결 해제").textContent).toBe("확인하는 중…");
  expect(button("review · branch 연결 해제").disabled).toBe(true);
  expect(calls.at(-1)!.url).toBe("/api/projects/p/removal?workspace=w");
  await act(async () => look.resolve(removal()));
  expect(writes()).toHaveLength(1);
  expect(writes()[0]).toMatchObject({ url: "/api/projects/p/removal", method: "POST", body: { workspace: "w", clear: [] } });
  expect(said()).toMatchObject({ title: "작업 경로의 연결을 해제했습니다" });
  expect(useUI.getState()).toMatchObject({ mainView: "project", flowDialog: null });
  expect(button("main · fixture 연결 해제").textContent).toBe("연결 해제");
});

it("asks about everything else with what was found, and about what nobody could look at", async () => {
  const asks = (look?: ProjectRemoval) => {
    expect(useUI.getState().flowDialog).toEqual({ kind: "removal", project: "p", workspace: "w", look });
    useUI.getState().setFlowDialog(null);
  };
  await open("paths");
  for (const look of [removal({ grants: 1 }), removal({ clears: [terminal] }), removal({ blocks: [{ kind: "session", title: "일정", reason: "실행 중" }] })]) {
    removes(look);
    await takesOut();
    asks(look);
  }
  removes(new Response("서버 오류", { status: 500 }));
  await takesOut();
  asks();
  editorBuffers.select("w", "changed.ts");
  editorBuffers.loaded("w", { path: "changed.ts", content: "old", size: 3 });
  editorBuffers.edit("w", "changed.ts", "new");
  removes(removal());
  await takesOut();
  asks(removal());
  expect(writes()).toHaveLength(0);
});

it("asks too when something came in between, and says a refusal", async () => {
  removes(removal(), () => Response.json({ message: "달라짐", removal: removal({ clears: [terminal] }) }, { status: 409, headers: { "Ez-Error": "removal-changed" } }));
  await open("paths");
  await takesOut();
  expect(useUI.getState().flowDialog).toMatchObject({ kind: "removal", workspace: "w", look: { clears: [terminal] } });
  useUI.getState().setFlowDialog(null);
  removes(removal(), () => new Response("작업 중", { status: 409 }));
  await takesOut();
  expect(useUI.getState().flowDialog).toBeNull();
  expect(said()).toMatchObject({ kind: "error", title: "연결을 해제하지 못했습니다", detail: "작업 중" });
});

it("leaves a folder where it is when the settings are left before it was looked at", async () => {
  const look = pending<unknown>();
  removes(look.promise);
  await open("paths");
  await takesOut();
  await act(async () => at("paths", another.id));
  await act(async () => look.resolve(removal({ clears: [terminal] })));
  expect(useUI.getState().flowDialog).toBeNull();
  expect(writes()).toHaveLength(0);
});

it("offers the last folder no way out, and each one its menu", async () => {
  await open("paths");
  expect(button("review · branch 연결 해제")).toBeTruthy();
  await click("Worktree 목록");
  expect(useUI.getState().flowDialog).toMatchObject({ kind: "worktrees", project: "p" });
  await told({ workspaces: project.workspaces });
  expect(text()).not.toContain("연결 해제");
  expect(button("main · fixture 메뉴")).toBeTruthy();
});

const folder = () => get<HTMLInputElement>('input[aria-label="추가할 작업 경로"]');

it("binds a wide-folder confirmation to the submitted path", async () => {
  const wait = pending<unknown>();
  answer = () => wait.promise;
  await open("paths");
  await input(folder(), "/work");
  await click("추가");
  expect(button("추가").disabled).toBe(true);
  expect(folder().readOnly).toBe(true);
  await act(async () => { wait.resolve(new Response("확인 필요", { status: 409, headers: { "Ez-Error": "project-path-wide" } })); });
  expect(get("[data-project-wide]").textContent).toContain("확인 필요");
  expect(button("그대로 추가")).toBeTruthy();
  await input(folder(), "/work/topic");
  answer = () => ({ ...own, workspaces: [...own.workspaces, { id: "t", host: "h", directory: "/work/topic" }] });
  await click("추가");
  expect(writes().map((c) => c.body)).toEqual([{ directory: "/work" }, { directory: "/work/topic" }]);
  expect(folder().value).toBe("");
});

it("attaches a real Worktree to this project only and asks before registering a clone", async () => {
  answer = ({ url, body }) => {
    if (url === "/api/projects/p/workspaces") return body.directory === "/clone"
      ? new Response("별도 저장소", { status: 400, headers: { "Ez-Error": "workspace-separate-project" } })
      : { ...own, workspaces: [...own.workspaces, { id: "t", host: "h", directory: "/topic" }] };
    return { ...another, workspaces: [{ id: "q1", host: "h", directory: "/clone" }] };
  };
  await open("paths");
  await input(folder(), "/topic");
  await click("추가");
  expect(writes()[0]).toMatchObject({ url: "/api/projects/p/workspaces", body: { directory: "/topic" } });
  expect(said()).toMatchObject({ title: "작업 경로를 추가했습니다", detail: "/topic" });
  await input(folder(), "/clone");
  await click("추가");
  expect(writes()).toHaveLength(2);
  expect(folder().value).toBe("/clone");
  expect(text()).toContain("별도 프로젝트로 등록할 수 있습니다");
  expect(text()).toContain("이 저장소의 에이전트 설정을 신뢰하나요?");
  await click("취소");
  expect(writes()).toHaveLength(2);
  await click("추가");
  await click("신뢰하고 등록");
  expect(writes().at(-1)).toMatchObject({ url: "/api/projects", body: { directory: "/clone", trust: true } });
  expect(said()).toMatchObject({ title: "‘도구’에 별도 등록했습니다", detail: "/clone" });
});

it("says in both answers that a wide folder is registered as it is", async () => {
  answer = ({ url, body }) => {
    if (url === "/api/projects/p/workspaces") return new Response("별도 저장소", { status: 400, headers: { "Ez-Error": "workspace-separate-project" } });
    return body.confirmWide ? { ...another, workspaces: [{ id: "q1", host: "h", directory: "/home/dev" }] }
      : new Response("홈 폴더 전체입니다", { status: 409, headers: { "Ez-Error": "project-path-wide" } });
  };
  await open("paths");
  await input(folder(), "/home/dev");
  await click("추가");
  await click("신뢰하지 않고 등록");
  expect(get("[data-project-wide]").textContent).toContain("홈 폴더 전체입니다");
  await click("신뢰하지 않고 그대로 등록");
  expect(writes().slice(1).map((c) => c.body)).toEqual([{ directory: "/home/dev", trust: false }, { directory: "/home/dev", trust: false, confirmWide: true }]);
  expect(said()).toMatchObject({ title: "‘도구’에 별도 등록했습니다" });
});

// Taking the Project off the list.
it("leads to the one dialog about the end of a registration", async () => {
  await open("remove");
  await click("등록 해제");
  expect(useUI.getState().flowDialog).toEqual({ kind: "removal", project: "p" });
  expect(writes()).toHaveLength(0);
});

// What the repository brings along.
it("does not claim trust withdrawal before Native release is confirmed", async () => {
  let allowed = false;
  answer = () => (allowed ? { ...own, configTrusted: false } : new Response("작업 종료 후 다시 시도하세요", { status: 409 }));
  await open("access");
  expect(get("[data-project-trust=trusted]").textContent).toContain("저장소에 든 것에이전트 설정플러그인, MCP 서버, 권한 규칙을 신뢰합니다.");
  await click("에이전트 설정 신뢰 철회");
  await click(button("신뢰 철회", dialog()!));
  expect(dialog()!.textContent).toContain("작업 종료 후 다시 시도하세요");
  expect(useAppStore.getState().projects[0]?.configTrusted).toBe(true);
  allowed = true;
  await click(button("신뢰 철회", dialog()!));
  expect(writes().every((c) => c.method === "DELETE" && c.url === "/api/projects/p/config-trust/repository")).toBe(true);
  expect(writes()).toHaveLength(2);
  expect(useAppStore.getState().projects[0]?.configTrusted).toBe(false);
  expect(dialog()).toBeNull();
  expect(useUI.getState()).toMatchObject({ mainView: "project", projectShown: { id: "p", part: "access" } });
  // The question is back, on the part and at its name.
  expect(get("[data-project-trust=notice]")).toBeTruthy();
  expect(get("[data-part=access]").textContent).toContain("저장소 설정을 신뢰할지 답해야 합니다");
  await vi.waitFor(() => expect(document.activeElement).toBe(get("h1")));
});

it("does not take an answer without the change for a withdrawal, and names the Providers somebody else runs", async () => {
  useAppStore.setState({ providers: [{ ...provider, management: "external", name: "사내 OpenCode" }] });
  answer = () => own;
  await open("access");
  await click("에이전트 설정 신뢰 철회");
  expect(dialog()!.textContent).toContain("외부에서 관리하는 사내 OpenCode의 설정 사용이 끝났는지");
  await click(button("신뢰 철회", dialog()!));
  expect(dialog()!.textContent).toContain("신뢰가 철회됐는지 확인하지 못했습니다.");
});

// Names of the parts.
it("leaves GitHub out with a Daemon without a registry of servers", async () => {
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE] });
  await open("basic");
  expect(document.querySelector("[data-part=github]")).toBeNull();
  expect(get("nav").textContent?.trim()).toBe("돌아가기기본작업 경로승인과 접근준비 명령과 검사등록 해제");
  expect(text()).not.toContain("예산");
});
