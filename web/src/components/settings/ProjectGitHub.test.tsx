// @vitest-environment happy-dom
import { act } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, pending, project, type Call } from "../../../tests/component-fixture";
import type { Project } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { connections } from "../../store/github-hosts";
import { ProjectGitHub } from "./ProjectGitHub";

const host = "code.example";
const path = "/api/projects/p";
let connection: () => unknown;
let patch: (call: Call) => unknown;
/** The Daemon saves the answer and tells of the Project. */
const stored = ({ body }: Call) => {
  const saved: Project = { ...project, githubLogin: body.githubLogin === true, githubLoginHost: body.githubLogin ? String(body.githubHost) : undefined };
  useAppStore.setState({ projects: [saved] });
  return saved;
};
const { render, get, button, click, calls, writes } = componentFixture((call) => {
  if (call.url.endsWith("/github/connection")) return connection();
  if (call.url === path) return patch(call);
  return {};
});
function Part() {
  return <ProjectGitHub project={useAppStore((s) => s.projects[0]!)} />;
}
const label = "PR과 CI 상태를 자동으로 확인";
const text = () => document.body.textContent;
const on = () => button(label).getAttribute("aria-checked");
const asked = () => calls.filter((c) => c.url.endsWith("/github/connection")).length;

beforeEach(async () => {
  connection = () => ({ host, repository: `${host}/team/app`, registered: true, login: false });
  patch = stored;
  useAppStore.setState({ features: ["github-hosts-v1"] });
  // The answers are kept for the page, and the test before had its own.
  await connections.reload("w");
  calls.length = 0;
});

it("reads PRs and CI by itself only once the user turns it on, at the server of origin", async () => {
  await render(<Part />);
  expect(text()).toContain(`저장소${host}/team/app`);
  expect(on()).toBe("false");
  expect(writes()).toEqual([]);
  await click(label);
  expect(writes()[0]).toMatchObject({ method: "PATCH", url: path, body: { githubLogin: true, githubHost: host } });
  expect(on()).toBe("true");
  await click(label);
  expect(writes()[1]!.body).toEqual({ githubLogin: false });
  expect(on()).toBe("false");
});

it("says when it is connected to another server than that of origin, and can change over", async () => {
  useAppStore.setState({ projects: [{ ...project, githubLogin: true }] });
  await render(<Part />);
  expect(text()).toContain("지금은 github.com에 연결되어 있어, origin이 있는 code.example의 상태를 확인하지 않습니다.");
  await click("code.example로 바꾸기");
  expect(writes()[0]!.body).toEqual({ githubLogin: true, githubHost: host });
  expect(text()).not.toContain("지금은 github.com에");
});

it("can still be turned off where origin is gone, but not on", async () => {
  connection = () => ({ error: "origin이 GitHub 저장소가 아닙니다." });
  await connections.reload("w");
  useAppStore.setState({ projects: [{ ...project, githubLogin: true, githubLoginHost: host }] });
  await render(<Part />);
  expect(text()).toContain("연결할 저장소가 없습니다origin이 GitHub 저장소가 아닙니다.");
  await click(label);
  expect(writes()[0]!.body).toEqual({ githubLogin: false });
  expect(document.querySelector("[role=switch]")).toBeNull();
  const before = asked();
  await click("다시 확인");
  expect(asked()).toBe(before + 1);
});

it("offers to register the server of origin first", async () => {
  connection = () => ({ host, repository: `${host}/team/app`, registered: false });
  await connections.reload("w");
  await render(<Part />);
  expect(get("strong").textContent).toBe(host);
  expect(document.querySelector("[role=switch]")).toBeNull();
  await click("GitHub 서버 등록");
  expect(writes()[0]).toMatchObject({ method: "POST", url: "/api/github/hosts", body: { host } });
});

it("keeps the switch as it is when the Daemon refuses, with the reason", async () => {
  const slow = pending<unknown>();
  patch = () => slow.promise;
  await render(<Part />);
  await click(label);
  expect(button(label).disabled).toBe(true);
  await act(async () => { slow.resolve(new Response("gh에 로그인하지 않았습니다.", { status: 409 })); });
  expect(on()).toBe("false");
  expect(get("[role=alert]").textContent).toBe("gh에 로그인하지 않았습니다.");
});

it("tells an origin that could not be read from one that is not there", async () => {
  connection = () => new Response("", { status: 503 });
  // A folder that was never asked about: the page keeps the last answer about the other.
  useAppStore.setState({ projects: [{ ...project, workspaces: [{ id: "new", host: "h", directory: "/fixture" }] }] });
  await render(<Part />);
  expect(get("[role=alert]").textContent).toContain("origin을 확인하지 못했습니다.");
  expect(document.querySelector("[role=switch]")).toBeNull();
  connection = () => ({ host: "github.com", repository: "team/app", registered: true });
  await click("다시 시도");
  await vi.waitFor(() => expect(text()).toContain("github.com/team/app"));
});
