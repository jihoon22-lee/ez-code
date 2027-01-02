// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending, project, provider, type Call } from "../../../tests/component-fixture";
import { PROJECT_TRUST_FEATURE, REGISTRATION_TRUST } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { AddProjectModal } from "./AddProjectModal";

const second = { ...provider, id: "other", name: "Other" };
const first = { title: "기록 A", native: "old", directory: "/a", available: true };
const next = { title: "기록 B", native: "updated", directory: "/b", available: true };
const wide = () => new Response("범위를 확인해 주세요", { status: 409, headers: { "Ez-Error": "project-path-wide" } });
let reply: (request: Call) => unknown;
const { get, render, click, calls, writes } = componentFixture(c => reply(c));
const asked = () => get('[data-project-trust="asked"]').textContent!;
/** The two buttons that register: first the one without the trust. */
const answers = () => Array.from(get('[role="group"][aria-label*="신뢰하나요"]').querySelectorAll("button"));
const said = () => answers().map((b) => b.textContent);
const open = () => answers().map((b) => !b.disabled);
const choices = () => Array.from(document.querySelectorAll<HTMLInputElement>("input[type=checkbox]"));

beforeEach(() => {
  reply = () => project;
  useAppStore.setState({ providers: [provider, second], features: [PROJECT_TRUST_FEATURE, REGISTRATION_TRUST] });
  useUI.setState({ addProjectOpen: true });
});

async function select(id: string) {
  const field = get<HTMLSelectElement>("select");
  await act(async () => {
    field.value = id;
    field.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

it("registers with the answer that was pressed, says in both that a wide path is taken as it is, and opens the registered draft", async () => {
  let attempts = 0;
  reply = () => ++attempts <= 2 ? wide() : project;
  await render(<AddProjectModal />);
  const directory = get<HTMLInputElement>('input[placeholder^="/home"]');
  for (const named of [".opencode", ".claude", ".mcp.json", "Hook", "MCP 서버", "이 계정 권한", "승인 요청 없이"]) expect(asked()).toContain(named);
  expect(asked()).toContain("신뢰하지 않아도 등록됩니다");
  expect(open()).toEqual([false, false]);
  await input(directory, "/work");
  await click("신뢰하고 등록");
  expect(writes()[0].body).toEqual({ directory: "/work", trust: true, trustClaude: true });
  expect(document.body.textContent).toContain("범위를 확인해 주세요");
  expect(said()).toEqual(["신뢰하지 않고 그대로 등록", "신뢰하고 그대로 등록"]);
  // Another path is not the one that was called wide.
  await input(directory, "/fixture");
  expect(document.querySelector("[data-project-wide]")).toBeNull();
  expect(said()).toEqual(["신뢰하지 않고 등록", "신뢰하고 등록"]);
  await click("신뢰하지 않고 등록");
  expect(writes()[1].body).toEqual({ directory: "/fixture", trust: false, trustClaude: false });
  await click("신뢰하고 그대로 등록");
  expect(writes()[2].body).toEqual({ directory: "/fixture", trust: true, trustClaude: true, confirmWide: true });
  expect(useUI.getState()).toMatchObject({ addProjectOpen: false, mainView: "draft" });
});

it("asks the same on every tab, gives no trust with Enter and keeps a failed registration editable", async () => {
  let wait = pending<unknown>();
  reply = () => wait.promise;
  await render(<AddProjectModal />);
  // Enter in a field presses the first submit button of its form.
  const byEnter = () => get("form").querySelector('[type="submit"]')!.textContent;
  expect(byEnter()).toBe("신뢰하지 않고 등록");
  await click("새 폴더");
  await input(get<HTMLInputElement>('input[placeholder^="/home"]'), "/fixture/new");
  await click("신뢰하고 등록");
  // Only the one that was pressed says that it works.
  expect(said()).toEqual(["신뢰하지 않고 등록", "처리 중…"]);
  expect(open()).toEqual([false, false]);
  await act(async () => { wait.resolve(new Response("등록을 확인하세요", { status: 400 })); });
  expect(writes()[0]).toMatchObject({ url: "/api/projects/new", body: { directory: "/fixture/new", trust: true, trustClaude: true } });
  expect(document.body.textContent).toContain("등록을 확인하세요");
  await click("GitHub 복제");
  expect(byEnter()).toBe("신뢰하지 않고 등록");
  expect(open()).toEqual([false, false]);
  await input(get<HTMLInputElement>('input[placeholder*="owner"]'), "team/notes");
  wait = pending();
  await click("신뢰하지 않고 등록");
  expect(said()).toEqual(["처리 중…", "신뢰하고 등록"]);
  await act(async () => { wait.resolve(new Response("복제하지 못했습니다", { status: 400 })); });
  expect(writes()[1]).toMatchObject({ url: "/api/projects", body: { repository: "team/notes", useGitHubLogin: false, trust: false, trustClaude: false } });
  expect(open()).toEqual([true, true]);
  await click("취소");
  expect(useUI.getState().addProjectOpen).toBe(false);
});

it("does not replace another provider's list or epoch with a late response", async () => {
  const delayed = pending<unknown>();
  reply = ({ url }) => url.endsWith("provider=fixture") ? delayed.promise : { epoch: "second", items: [next] };
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  await select(provider.id);
  await select(second.id);
  await click(choices()[0]);
  await act(async () => { delayed.resolve({ epoch: "first", items: [first] }); });
  expect(document.body.textContent).not.toContain(first.title);
  expect(document.body.textContent).toContain(next.title);
  await click("신뢰하고 가져오기");
  expect(writes()[0].body).toEqual({ provider: second.id, epoch: "second", items: [{ directory: "/b", native: "updated" }], trust: true, trustClaude: true });
});

it("clears the previous selection even if the new provider does not answer", async () => {
  reply = ({ url }) => url.endsWith("provider=fixture")
    ? { epoch: "first", items: [first] } : new Response("조회 실패", { status: 502 });
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  await select(provider.id);
  await click(choices()[0]);
  expect(document.body.textContent).toContain("1개 선택");
  await select(second.id);
  expect(document.body.textContent).toContain("0개 선택");
  expect(open()).toEqual([false, false]);
  expect(document.body.textContent).not.toContain(first.title);
  expect(document.body.textContent).toContain("조회 실패");
  await select("");
  expect(document.body.textContent).not.toContain("조회 실패");
  expect(writes()).toEqual([]);
});

it("paginates the submitted search, ignores disabled candidates and confirms the selected project and sessions", async () => {
  let submitted = 0;
  reply = ({ url, method }) => {
    if (method === "POST") return ++submitted === 1 ? wide() : {};
    if (url.includes("cursor=")) return { epoch: "one", items: [next] };
    return { epoch: "one", items: [first, { ...next, native: "known", registered: true }],
      projects: [{ directory: "/tools", available: true }], nextCursor: "more" };
  };
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  await select(provider.id);
  const query = get<HTMLInputElement>('input[placeholder*="세션 제목"]');
  await input(query, "log");
  await click("조회");
  expect(choices()[1].disabled).toBe(true);
  await click(choices()[0]);
  await input(query, "draft");
  await click("더 불러오기");
  expect(calls.at(-1)?.url).toContain("q=log&cursor=more");
  await click(choices()[2]);
  await click(choices()[3]);
  expect(document.body.textContent).toContain("3개 선택");
  await click("신뢰하고 가져오기");
  expect(said()).toEqual(["신뢰하지 않고 그대로 가져오기", "신뢰하고 그대로 가져오기"]);
  await click(choices()[2]);
  expect(document.querySelector("[data-project-wide]")).toBeNull();
  await click("신뢰하고 가져오기");
  expect(writes()[1].body).toEqual({ provider: provider.id, epoch: "one", trust: true, trustClaude: true,
    items: [{ directory: "/a", native: "old" }, { directory: "/tools" }] });
  expect(useUI.getState().addProjectOpen).toBe(false);
});

it("takes folders without the trust, and sessions only where the Provider may read them", async () => {
  const here = { title: "기록 C", native: "ours", directory: "/fixture", available: true };
  const unasked = { title: "기록 D", native: "theirs", directory: "/unasked", available: true };
  reply = ({ method }) => method === "POST" ? {} : { epoch: "one", items: [first, here, unasked], projects: [{ directory: "/tools", available: true }] };
  useAppStore.setState({
    providers: [provider, { ...second, enableProjectConfig: false }],
    projects: [project, { ...project, id: "q", configTrusted: false, workspaces: [{ id: "q1", host: "h", directory: "/unasked" }] }],
  });
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  await select(provider.id);
  expect(asked()).toContain("기존 세션은 그 폴더의 설정을 신뢰해야 가져올 수 있습니다");
  const only = async (at: number) => {
    await click(choices()[at]);
    const held = open();
    await click(choices()[at]);
    return held;
  };
  expect(await only(0)).toEqual([false, true]); // a folder that is no Project yet
  expect(await only(1)).toEqual([true, true]); // of a Project that is trusted
  expect(await only(2)).toEqual([false, true]); // of one that is not
  expect(await only(3)).toEqual([true, true]); // a folder alone
  await click(choices()[3]);
  await click("신뢰하지 않고 가져오기");
  expect(writes()[0].body).toMatchObject({ items: [{ directory: "/tools" }], trust: false, trustClaude: false });
  // A Provider that leaves the settings of a repository alone needs no trust to read a session.
  await act(async () => useUI.setState({ addProjectOpen: true }));
  await select(second.id);
  expect(asked()).toContain("신뢰하지 않아도 등록됩니다");
  expect(await only(0)).toEqual([true, true]);
});

it("offers only the Providers that tell of their conversations across folders, and says where the others' are", async () => {
  const claude = { ...provider, id: "claude", name: "Claude Code", protocol: "claude-code" };
  useAppStore.setState({ providers: [claude, { ...provider, lifecycle: "stopped" }, second] });
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  const offered = () => Array.from(get<HTMLSelectElement>("select").options).map((o) => o.textContent);
  expect(offered()).toEqual(["Provider 선택…", "Other (2.6.3)"]);
  expect(document.body.textContent).toContain("다른 에이전트의 대화는 폴더를 등록하면");
  await act(async () => useAppStore.setState({ providers: [claude] }));
  expect(offered()).toEqual(["실행 중인 OpenCode가 없습니다"]);
  expect(get<HTMLSelectElement>("select").disabled).toBe(true);
  expect(calls).toEqual([]);
});

it("registers an Enterprise host from the clone tab and scopes search, login and clone to the selected server", async () => {
  const host = "git.corp.example";
  const hosts = ["github.com"];
  reply = ({ method, url }) => {
    if (url === "/api/github/hosts") {
      if (method === "POST") {
        hosts.push(host);
        return { host };
      }
      return { hosts };
    }
    if (url === "/api/github/repositories") return { repositories: [{ name: "team/notes", private: true }] };
    return new Response("복제 시험", { status: 400 });
  };
  useAppStore.setState({ features: [PROJECT_TRUST_FEATURE, "github-hosts-v1"] });
  await render(<AddProjectModal />);
  await click("GitHub 복제");
  await click(choices()[0]);
  await click("서버 등록");
  await input(get<HTMLInputElement>('[aria-label="GitHub 서버 도메인"]'), "https://Git.corp.example/");
  await click("서버 추가");
  expect(get<HTMLSelectElement>("#clone-host").value).toBe(host);
  expect(choices()[0].checked).toBe(false);
  expect(writes()).toHaveLength(1);
  await click(choices()[0]);
  await input(get<HTMLInputElement>('[aria-label="저장소 검색어"]'), "notes");
  await click("검색");
  expect(writes()[1]).toMatchObject({ url: "/api/github/repositories", body: { githubHost: host, useGitHubLogin: true, query: "notes" } });
  await click("team/notes");
  await click("신뢰하지 않고 등록");
  // A Daemon without the second answer is sent the first one alone.
  expect(writes()[2]).toMatchObject({ url: "/api/projects" });
  expect(writes()[2].body).toEqual({ githubHost: host, repository: "team/notes", useGitHubLogin: true, trust: false });
  await input(get<HTMLInputElement>("#clone-repository"), "https://github.com/team/notes");
  expect(get<HTMLSelectElement>("#clone-host").value).toBe("github.com");
  expect(choices()[0].checked).toBe(false);
});
