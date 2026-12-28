// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, project } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { SettingsModal } from "../modals/SettingsModal";
import { GitHubServers } from "./GitHubServers";

const host = "code.example";
let hosts: string[];
let signedIn: boolean;
const { render, click, calls, writes } = componentFixture(({ url, method }) => {
  if (url === "/auth/browsers") return { browsers: [] };
  if (url === "/api/github/hosts") return { hosts };
  if (url.endsWith("/check")) return signedIn ? { ok: true, host } : new Response("gh 로그인 확인 필요", { status: 502 });
  if (method === "DELETE") {
    hosts = ["github.com"];
    return { ok: true };
  }
  return new Response("not in fixture", { status: 404 });
});
const text = () => document.body.textContent ?? "";

beforeEach(() => {
  hosts = ["github.com", host];
  signedIn = false;
  useAppStore.setState({ features: ["github-hosts-v1"], projects: [{ ...project, githubLogin: true, githubLoginHost: host }] });
});

it("checks gh only when asked and explains the effect of removing a server", async () => {
  await render(<GitHubServers />);
  await click(document.querySelector<HTMLButtonElement>("button[aria-expanded=false]")!);
  expect(text()).toContain(host);
  expect(writes()).toHaveLength(0);
  expect(document.querySelector('[aria-label="github.com 등록 해제"]')).toBeNull();
  await click(host + " 연결 확인");
  expect(text()).toContain("gh 로그인 확인 필요");
  signedIn = true;
  await click(host + " 연결 확인");
  expect(text()).toContain("gh 로그인 확인 완료");
  await click(host + " 등록 해제");
  expect(text()).toContain("프로젝트 1개의 PR·CI 자동 조회도 꺼집니다");
  await click("취소");
  expect(writes()).toHaveLength(2);
  await click(host + " 등록 해제");
  await click("등록 해제");
  await vi.waitFor(() => expect(text()).not.toContain(host));
  expect(writes().at(-1)).toMatchObject({ method: "DELETE", url: "/api/github/hosts/" + host });
});

it("keeps the old settings page with a Daemon that has no host registry", async () => {
  useAppStore.setState({ features: [] });
  useUI.setState({ settingsOpen: true });
  await render(<SettingsModal />);
  expect(text()).not.toContain("GitHub 서버");
  expect(calls.some((c) => c.url.includes("/github/"))).toBe(false);
});
