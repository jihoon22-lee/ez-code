// @vitest-environment happy-dom
import { act } from "react";
import { afterEach, beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending, project, provider, session, type Call } from "../../../tests/component-fixture";
import { PROJECT_TRUST_FEATURE } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { useToasts } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ProjectSettingsModal } from "./ProjectSettingsModal";

const another = { ...project, id: "q", name: "도구", workspaces: [{ id: "q1", directory: "/q", host: "h" }] };
const nextProvider = { ...provider, id: "other", name: "Other", models: ["other/model"], agents: ["plan"] };
let answer: (req: Call) => unknown;
const { render, button, click, get, writes, calls } = componentFixture(c => c.url.endsWith("/commands") ? { commands: [] } : answer(c));

beforeEach(() => {
  answer = () => ({});
  useAppStore.setState({
    providers: [provider, nextProvider], features: [PROJECT_TRUST_FEATURE],
    projects: [{ ...project, defaultProvider: provider.id, defaultAgent: "build", defaultModel: "mock/one",
      workspaces: [...project.workspaces, { id: "branch", host: "h", directory: "/branch", branch: "review" }] }, another],
  });
  useUI.getState().openSession(session.key);
  useUI.setState({ projectSettingsId: project.id });
});
afterEach(() => editorBuffers.retain(["outside-fixture"]));
const open = () => render(<ProjectSettingsModal />);
async function choose(i: number, value: string) {
  const select = document.querySelectorAll<HTMLSelectElement>("form select")[i];
  await act(async () => { select.value = value; select.dispatchEvent(new Event("change", { bubbles: true })); });
}
const confirmation = () => Array.from(document.querySelectorAll('[role="dialog"]')).at(-1)!;

it("never saves the previous provider's unavailable model or mode", async () => {
  await open();
  await input(get<HTMLInputElement>("form input"), " 테스트 ");
  await click("즐겨찾기");
  await choose(0, nextProvider.id);
  await click("설정 저장");
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: "/api/projects/p", body: {
    name: "테스트", favorite: true, defaultProvider: "other", defaultModel: "", defaultAgent: "",
  } });
  expect(useUI.getState().projectSettingsId).toBeNull();
});

it("persists the reported model and mode and keeps a rejected change editable", async () => {
  answer = () => new Response("요청 확인", { status: 409 });
  await open();
  await choose(1, "mock/two");
  await choose(2, "plan");
  await click("설정 저장");
  expect(writes()[0].body).toEqual({ defaultModel: "mock/two", defaultAgent: "plan",
    expected: { defaultProvider: provider.id, defaultModel: "mock/one", defaultAgent: "build" } });
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "저장 실패", detail: "요청 확인" });
  expect(button("설정 저장").disabled).toBe(false);
  expect(useUI.getState().projectSettingsId).toBe(project.id);
  await click("Worktree 목록");
  expect(useUI.getState().flowDialog).toMatchObject({ kind: "worktrees", project: project.id });
});

it("leaves a new project open when the previous save finishes", async () => {
  const old = pending<unknown>();
  answer = () => old.promise;
  await open();
  await click("즐겨찾기");
  await click("설정 저장");
  act(() => useUI.setState({ projectSettingsId: another.id }));
  await act(async () => { old.resolve({}); });
  expect(useUI.getState().projectSettingsId).toBe(another.id);
  expect(get<HTMLInputElement>("form input").value).toBe(another.name);
});

it("closes a pending removal confirmation when selecting a different project", async () => {
  await open();
  await click("등록 해제");
  expect(confirmation().textContent).toContain("프로젝트 등록 해제");
  act(() => useUI.setState({ projectSettingsId: another.id }));
  expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(1);
  expect(writes()).toHaveLength(0);
});

it("preserves a dirty buffer on a blocked detach and lists it in the unregister confirmation", async () => {
  editorBuffers.select("w", "changed.ts");
  editorBuffers.loaded("w", { path: "changed.ts", content: "old", size: 3 });
  editorBuffers.edit("w", "changed.ts", "new");
  answer = () => new Response("작업 중", { status: 409 });
  await open();
  await click("경로 연결 해제");
  expect(confirmation().textContent).toContain("changed.ts");
  expect(writes()).toHaveLength(0);
  await click(button("연결 해제", confirmation()));
  expect(writes()[0]).toMatchObject({ url: "/api/projects/p/workspaces/w", method: "DELETE" });
  expect(editorBuffers.get("w")?.buffer).toBe("new");
  await click("등록 해제");
  expect(confirmation().textContent).toContain("changed.ts");
  await click(button("등록 해제", confirmation()));
  expect(writes()[1]).toMatchObject({ url: "/api/projects/p", method: "DELETE" });
  expect(useUI.getState()).toMatchObject({ mainView: "session", projectSettingsId: project.id });
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "등록 해제 차단됨", detail: "작업 중" });
});

it("returns to the overview only after the server confirms removal", async () => {
  await open();
  await click("등록 해제");
  expect(writes()).toHaveLength(0);
  await click(button("등록 해제", confirmation()));
  expect(writes().map(c => c.url)).toEqual(["/api/projects/p"]);
  expect(useUI.getState()).toMatchObject({ mainView: "overview", projectSettingsId: null });
});

it("binds a wide-folder confirmation to the submitted worktree path", async () => {
  const wait = pending<unknown>();
  answer = () => wait.promise;
  await open();
  const field = get<HTMLInputElement>('input[placeholder*="Worktree"]');
  await input(field, "/work");
  await click("추가");
  expect(button("추가").disabled).toBe(true);
  await act(async () => { wait.resolve(new Response("확인 필요", { status: 409, headers: { "Ez-Error": "project-path-wide" } })); });
  expect(get('[data-project-wide="confirm"]')).toBeTruthy();
  await input(field, "/work/topic");
  answer = () => ({});
  await click("추가");
  expect(writes().map(c => c.body)).toEqual([{ directory: "/work" }, { directory: "/work/topic" }]);
  expect(field.value).toBe("");
});

it("turns automatic PR and CI reads on only for the origin's host and allows turning them off", async () => {
  const host = "code.example";
  useAppStore.setState({ features: ["github-hosts-v1"] });
  answer = ({ url, body }) => {
    if (url.endsWith("/github/connection")) return { host, repository: host + "/team/app", registered: true, login: false };
    if (url === "/api/projects/p") {
      const saved = { ...project, githubLogin: body.githubLogin === true, githubLoginHost: body.githubLogin ? host : undefined };
      useAppStore.setState({ projects: [saved] });
      return saved;
    }
    return {};
  };
  await open();
  expect(document.body.textContent).toContain(host + "/team/app");
  await click("자동 조회 켜기");
  expect(writes()[0].body).toEqual({ githubLogin: true, githubHost: host });
  await click("자동 조회 끄기");
  expect(writes()[1].body).toEqual({ githubLogin: false });
});

it("attaches a real Worktree to the selected project only and asks before registering a clone", async () => {
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE, "registration-controls-v1"] });
  answer = ({ url, body }) => {
    if (url === "/api/projects/p/workspaces") return body.directory === "/clone"
      ? new Response("별도 저장소", { status: 400, headers: { "Ez-Error": "workspace-separate-project" } })
      : { ...project, workspaces: [...project.workspaces, { id: "t", directory: "/topic" }] };
    return { ...another, workspaces: [{ id: "q1", directory: "/clone" }] };
  };
  await open();
  const field = get<HTMLInputElement>('input[placeholder*="Worktree"]');
  await input(field, "/topic");
  await click("추가");
  expect(writes()[0]).toMatchObject({ url: "/api/projects/p/workspaces", body: { directory: "/topic" } });
  expect(useToasts.getState().items.at(-1)?.detail).toContain("/topic");
  await input(field, "/clone");
  await click("추가");
  expect(writes()).toHaveLength(2);
  expect(field.value).toBe("/clone");
  expect(document.body.textContent).toContain("별도 프로젝트로 등록");
  await click("취소");
  expect(writes()).toHaveLength(2);
  await click("추가");
  await click("별도 프로젝트로 등록");
  expect(writes().at(-1)).toMatchObject({ url: "/api/projects", body: { directory: "/clone", trust: false } });
  expect(useToasts.getState().items.at(-1)).toMatchObject({ title: "‘도구’에 별도 등록했습니다", detail: "/clone" });
});

it("shows the number of consents lost before removal and uses the existing detach confirmation", async () => {
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE, "registration-controls-v1"] });
  answer = ({ url }) => ({ grants: url.endsWith("workspace=w") ? 1 : 3 });
  await open();
  await click("경로 연결 해제");
  expect(confirmation().textContent).toContain("접근 권한 1건");
  await click(button("취소", confirmation()));
  await click("등록 해제");
  expect(confirmation().textContent).toContain("접근 권한 3건");
  expect(confirmation().textContent).toContain("새로 허용");
  await click(button("취소", confirmation()));
  expect(writes()).toEqual([]);
  answer = () => ({ grants: 0 });
  await click("경로 연결 해제");
  expect(calls.map((call) => call.url)).toContain("/api/boundary/removal-impact?project=p&workspace=w");
  expect(writes()[0]?.url).toBe("/api/projects/p/workspaces/w");
});

it("does not claim trust withdrawal before Native release is confirmed", async () => {
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE, "registration-controls-v1"] });
  let allowed = false;
  answer = () => allowed ? { ...project, configTrusted: false } : new Response("작업 종료 후 다시 시도하세요", { status: 409 });
  await open();
  await click("에이전트 설정 신뢰 철회…");
  await click("신뢰 철회");
  expect(document.body.textContent).toContain("작업 종료 후 다시 시도하세요");
  expect(useAppStore.getState().projects[0]?.configTrusted).toBe(true);
  allowed = true;
  await click("신뢰 철회");
  expect(writes().every((c) => c.method === "DELETE" && c.url === "/api/projects/p/config-trust/repository")).toBe(true);
  expect(writes()).toHaveLength(2);
  expect(useAppStore.getState().projects[0]?.configTrusted).toBe(false);
  expect(useUI.getState().projectSettingsId).toBe("p");
  expect(get("[data-project-trust=notice]")).toBeTruthy();
});

it("tracks renamed projects and only submits the current browser's favorite edit", async () => {
  await open();
  expect(button("설정 저장").disabled).toBe(true);
  await click("즐겨찾기");
  const [first] = useAppStore.getState().projects;
  act(() => useAppStore.setState({ projects: [{ ...first, name: "First browser" }] }));
  expect(get<HTMLInputElement>("form input").value).toBe("First browser");
  await click("설정 저장");
  expect(writes()[0].body).toEqual({ favorite: true, expected: { favorite: false } });
});

it("keeps the draft during a live conflict and saves only after reviewing the new value", async () => {
  await open();
  const name = get<HTMLInputElement>("form input");
  await input(name, "Mine");
  const [first] = useAppStore.getState().projects;
  act(() => useAppStore.setState({ projects: [{ ...first, name: "Theirs" }] }));
  expect(name.value).toBe("Mine");
  expect(get("form [role=alert]").textContent).toContain("Theirs");
  expect(button("설정 저장").disabled).toBe(true);
  await click("내 수정값으로 계속");
  expect(writes()).toHaveLength(0);
  await click("설정 저장");
  expect(writes()[0].body).toEqual({ name: "Mine", expected: { name: "Theirs" } });
});

it("also handles a conflict before a live event and drops only the rejected fields", async () => {
  await open();
  const [original] = useAppStore.getState().projects;
  const name = get<HTMLInputElement>("form input");
  await input(name, "Mine");
  await click("즐겨찾기");
  answer = () => Response.json({ message: "변경됨", project: { ...original, name: "Server" } }, { status: 409 });
  await click("설정 저장");
  expect(name.value).toBe("Mine");
  await click("저장된 값 사용");
  expect(name.value).toBe("Server");
  answer = () => ({});
  await click("설정 저장");
  expect(writes()[1].body).toEqual({ favorite: true, expected: { favorite: false } });
});

it("never moves a model selection to another provider without review", async () => {
  await open();
  await choose(1, "mock/two");
  const [current] = useAppStore.getState().projects;
  act(() => useAppStore.setState({ projects: [{ ...current, defaultProvider: "other", defaultModel: "other/model", defaultAgent: "plan" }] }));
  expect(button("설정 저장").disabled).toBe(true);
  await click("저장된 값 사용");
  expect(get<HTMLSelectElement>("form select").value).toBe("other");
  expect(button("설정 저장").disabled).toBe(true);
  expect(writes()).toHaveLength(0);
});

it("accepts another browser choosing an identical name without looping on an old expectation", async () => {
  await open();
  const [project] = useAppStore.getState().projects;
  await input(get<HTMLInputElement>("form input"), "Same");
  act(() => useAppStore.setState({ projects: [{ ...project, name: "Same" }] }));
  expect(button("설정 저장").disabled).toBe(false);
  await click("설정 저장");
  expect(writes()[0].body).toEqual({ name: "Same", expected: { name: "Same" } });
});
