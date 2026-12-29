// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it } from "vitest";
import { componentFixture, input, pending, project, provider, type Call } from "../../../tests/component-fixture";
import { PROJECT_TRUST_FEATURE } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { AddProjectModal } from "./AddProjectModal";

const second = { ...provider, id: "other", name: "Other" };
const first = { title: "기록 A", native: "old", directory: "/a", available: true };
const next = { title: "기록 B", native: "updated", directory: "/b", available: true };
const wide = () => new Response("범위를 확인해 주세요", { status: 409, headers: { "Ez-Error": "project-path-wide" } });
let reply: (request: Call) => unknown;
const { button, get, render, click, calls, writes } = componentFixture(c => reply(c));
const trust = () => get<HTMLInputElement>('[data-project-trust="answer"]');
const choices = () => Array.from(document.querySelectorAll<HTMLInputElement>('input[type=checkbox]:not([data-project-trust])'));

beforeEach(() => {
  reply = () => project;
  useAppStore.setState({ providers: [provider, second], features: [PROJECT_TRUST_FEATURE] });
  useUI.setState({ addProjectOpen: true });
});

async function select(id: string) {
  const field = get<HTMLSelectElement>("select");
  await act(async () => {
    field.value = id;
    field.dispatchEvent(new Event("change", { bubbles: true }));
  });
}

it("submits explicit trust, requires another answer after editing the path and opens the registered draft", async () => {
  let attempts = 0;
  reply = () => ++attempts <= 2 ? wide() : project;
  await render(<AddProjectModal />);
  const directory = get<HTMLInputElement>('input[placeholder^="/home"]');
  expect(trust().checked).toBe(false);
  await input(directory, "/work");
  await click(trust());
  await click("등록하기");
  expect(writes()[0].body).toEqual({ directory: "/work", trust: true });
  expect(document.body.textContent).toContain("범위를 확인해 주세요");
  await input(directory, "/fixture");
  expect(document.querySelector('[data-project-wide="confirm"]')).toBeNull();
  await click("등록하기");
  expect(writes()[1].body).toEqual({ directory: "/fixture", trust: false });
  await click(trust());
  await click(get('[data-project-wide="confirm"]'));
  expect(writes()[2].body).toEqual({ directory: "/fixture", trust: true, confirmWide: true });
  expect(useUI.getState()).toMatchObject({ addProjectOpen: false, mainView: "draft" });
});

it("starts each registration tab unchecked and keeps a failed submission editable", async () => {
  reply = () => new Response("등록을 확인하세요", { status: 400 });
  await render(<AddProjectModal />);
  await click(trust());
  await click("새 폴더");
  expect(trust().checked).toBe(false);
  await input(get<HTMLInputElement>('input[placeholder^="/home"]'), "/fixture/new");
  await click("폴더 생성 및 등록");
  expect(writes()[0]).toMatchObject({ url: "/api/projects/new", body: { directory: "/fixture/new", trust: false } });
  expect(document.body.textContent).toContain("등록을 확인하세요");
  await click("GitHub 복제");
  await input(get<HTMLInputElement>('input[placeholder*="owner"]'), "team/notes");
  await click("복제 및 등록");
  expect(writes()[1]).toMatchObject({ url: "/api/projects", body: { repository: "team/notes", useGitHubLogin: false, trust: false } });
  expect(button("복제 및 등록").disabled).toBe(false);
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
  await click("선택 항목 가져오기 (1)");
  expect(writes()[0].body).toEqual({ provider: second.id, epoch: "second", items: [{ directory: "/b", native: "updated" }], trust: false });
});

it("clears the previous selection even if the new provider does not answer", async () => {
  reply = ({ url }) => url.endsWith("provider=fixture")
    ? { epoch: "first", items: [first] } : new Response("조회 실패", { status: 502 });
  await render(<AddProjectModal />);
  await click("기존 세션 가져오기");
  await select(provider.id);
  await click(choices()[0]);
  await select(second.id);
  expect(button("선택 항목 가져오기 (0)").disabled).toBe(true);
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
  await click("선택 항목 가져오기 (3)");
  await click(choices()[2]);
  expect(document.querySelector('[data-project-wide="confirm"]')).toBeNull();
  await click("선택 항목 가져오기 (2)");
  expect(writes()[1].body).toEqual({ provider: provider.id, epoch: "one", trust: false,
    items: [{ directory: "/a", native: "old" }, { directory: "/tools" }] });
  expect(useUI.getState().addProjectOpen).toBe(false);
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
  await click(trust());
  await click("서버 등록");
  await input(get<HTMLInputElement>('[aria-label="GitHub 서버 도메인"]'), "https://Git.corp.example/");
  await click("서버 추가");
  expect(get<HTMLSelectElement>("#clone-host").value).toBe(host);
  expect(choices()[0].checked).toBe(false);
  expect(trust().checked).toBe(false);
  expect(writes()).toHaveLength(1);
  await click(choices()[0]);
  await input(get<HTMLInputElement>('[aria-label="저장소 검색어"]'), "notes");
  await click("검색");
  expect(writes()[1]).toMatchObject({ url: "/api/github/repositories", body: { githubHost: host, useGitHubLogin: true, query: "notes" } });
  await click("team/notes");
  await click("복제 및 등록");
  expect(writes()[2]).toMatchObject({ url: "/api/projects", body: { githubHost: host, repository: "team/notes", useGitHubLogin: true, trust: false } });
  await input(get<HTMLInputElement>("#clone-repository"), "https://github.com/team/notes");
  expect(get<HTMLSelectElement>("#clone-host").value).toBe("github.com");
  expect(choices()[0].checked).toBe(false);
});
