// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project, type Call } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { connections } from "../../store/github-hosts";
import { useUI } from "../../store/ui-store";
import { GitHubPanel } from "./GitHubPanel";

const host = "code.example";
const repository = host + "/a/b";
const issue = { number: 31, title: "두 번째 페이지의 이슈", state: "open", url: "https://" + repository + "/issues/31", author: "author" };
const pull = { ...issue, number: 7, title: "변경", url: "https://" + repository + "/pull/7" };
let registered = true;
let answer: (req: Call) => unknown;
const { render, calls, click, get, writes } = componentFixture((call) => {
  if (call.url.endsWith("/connection")) return { repository, host, registered, login: false };
  if (call.url === "/api/github/hosts") {
    if (call.method === "POST") {
      registered = true;
      return { host };
    }
    return { hosts: ["github.com", host] };
  }
  if (call.url.endsWith("/pulls") && !call.body.number) return { items: [pull] };
  return answer(call);
});

const text = () => document.body.textContent ?? "";

beforeEach(() => {
  answer = () => ({ items: [] });
  registered = true;
  useAppStore.setState({ features: ["github-hosts-v1"], projects: [{ ...project, githubLogin: true }] });
});

it("never copies a github.com login to an Enterprise origin and does not query it until registered", async () => {
  registered = false;
  await render(<GitHubPanel workspaceId="not-yet" projectId="p" />);
  expect(writes()).toHaveLength(0);
  await click("GitHub 서버 등록");
  await act(async () => connections.reload("not-yet"));
  expect(writes()[0]).toMatchObject({ url: "/api/github/hosts", body: { host } });
  expect(writes().at(-1)?.body).toMatchObject({ repository, useGitHubLogin: false });
  expect(get<HTMLInputElement>("input[type=checkbox]").checked).toBe(false);
  await click(get("input[type=checkbox]"));
  expect(writes().at(-1)?.body).toMatchObject({ repository, useGitHubLogin: true });
});

it("finds an issue after a PR-only page and keeps the domain in task links", async () => {
  useAppStore.setState({ projects: [{ ...project, githubLogin: true, githubLoginHost: host }] });
  answer = ({ body }) => body.number
    ? { item: { ...issue, body: "내용", moreComments: true } }
    : body.page === 1 ? { items: [], nextPage: 2 } : { items: [issue] };
  await render(<GitHubPanel workspaceId="pages" projectId="p" mobile />);
  await click("이슈");
  await vi.waitFor(() => expect(text()).toContain(issue.title));
  expect(calls.filter((c) => c.url.endsWith("/issues")).map((c) => c.body.page)).toEqual([1, 2]);
  expect(writes().every((r) => r.body.useGitHubLogin === true && r.body.repository === repository)).toBe(true);
  expect(text()).not.toContain("열린 이슈가 없습니다");
  await click(get("span.truncate").closest("button")!);
  expect(text()).toContain("처음 20개");
  await click("작업으로 만들기");
  expect(useUI.getState().workDialog).toMatchObject({ draft: { links: [{ kind: "issue", target: repository + "#31" }] } });
});

it("bounds automatic reads, keeps the list on an error, and deduplicates when retrying", async () => {
  let failed = false;
  answer = ({ body }) => {
    if (Number(body.page) < 3) return { items: [], nextPage: Number(body.page) + 1 };
    if (body.page === 3) return { items: [issue], nextPage: 4 };
    if (!failed) {
      failed = true;
      return new Response("목록 읽기 실패", { status: 502 });
    }
    return { items: [issue, { ...issue, number: 42, title: "마지막 항목" }] };
  };
  await render(<GitHubPanel workspaceId="retry" projectId="p" />);
  await click("이슈");
  expect(text()).toContain("여기까지는 PR만");
  expect(text()).not.toContain("이슈가 없습니다");
  await click("더 보기");
  await click("더 보기");
  expect(text()).toContain(issue.title);
  await click("다시 시도");
  expect(text()).toContain("마지막 항목");
  expect(text().split(issue.title)).toHaveLength(2);
  expect(calls.filter((c) => c.url.endsWith("/issues")).map((c) => c.body.page)).toEqual([1, 2, 3, 4, 4]);
});

it("binds PR detail and checkout to the listing even if the same number exists elsewhere", async () => {
  answer = ({ url }) => url.endsWith("/checkout") ? { branch: "feature" } : { item: { ...pull, commentsUnavailable: true, checksUnavailable: true } };
  await render(<GitHubPanel workspaceId="pull" projectId="p" />);
  await click(get("span.truncate").closest("button")!);
  expect(text()).toContain("CI 검사를 읽지 못했습니다");
  expect(text()).toContain("코멘트를 읽지 못했습니다");
  await click("체크아웃");
  expect(writes().slice(-2).map((c) => c.body)).toMatchObject([{ number: 7, repository }, { number: 7, repository }]);
});
