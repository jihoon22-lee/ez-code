// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, project, provider } from "../../../tests/component-fixture";
import { blockingTrust, PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { ProjectTrustNotice } from "../ProjectTrust";
import { OnboardingWizard } from "./OnboardingWizard";

const features = [PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS];
const { render, get, click, writes } = componentFixture(({ url, body }) => {
  if (url === "/api/onboarding/detect") return { suggestedProject: { directory: "/work/notes", name: "팀 노트" }, detectedCLIs: [] };
  if (body.directory === "/work" && !body.confirmWide) {
    return new Response("상위 폴더입니다", { status: 409, headers: { "Ez-Error": "project-path-wide" } });
  }
  return project;
});
beforeEach(() => useAppStore.setState({ features, bootstrap: vi.fn(async () => {}) }));
const show = async () => {
  await render(<OnboardingWizard open onOpenChange={vi.fn()} />);
  await click("2. 프로젝트 등록");
};

it("registers the wizard's suggested directory without automatic trust", async () => {
  await show();
  expect(get<HTMLInputElement>('[data-project-trust="answer"]').checked).toBe(false);
  await click("프로젝트 등록");
  expect(writes().map((c) => c.body)).toEqual([{ directory: "/work/notes", trust: false }]);
});

it("discards the trust choice with the previous path and confirms wide paths separately", async () => {
  await show();
  const box = get<HTMLInputElement>('[data-project-trust="answer"]');
  await click(box);
  expect(box.checked).toBe(true);
  await input(get<HTMLInputElement>("#onboarding-project-dir"), "/work");
  expect(box.checked).toBe(false);
  await click("프로젝트 등록");
  expect(document.body.textContent).toContain("상위 폴더입니다");
  await click(box);
  await click("그대로 등록");
  expect(writes().map((c) => c.body)).toEqual([{ directory: "/work", trust: false }, { directory: "/work", trust: true, confirmWide: true }]);
});

it("asks about the nearest unresolved parent where it is missed, and takes the answer there", async () => {
  const at = (id: string, directory: string, trusted = false) => ({ ...project, id, directory, name: id, configTrusted: trusted,
    workspaces: [{ ...project.workspaces[0], directory }] });
  const child = at("app", "/work/team/app", true);
  const parent = at("team", "/work/team");
  const root = at("work", "/work");
  const sibling = at("other", "/work/te");
  const all = [root, child, sibling, parent];
  const held = blockingTrust(features, all, child, "w", provider);
  expect(held?.project.id).toBe("team");
  await render(<ProjectTrustNotice {...held!} />);
  expect(document.body.textContent).toContain(provider.name);
  expect(document.body.textContent).toContain("/work/team");
  expect(get("[data-project-trust=parent]").textContent).toContain("상위 프로젝트 ‘team’의 설정 신뢰가 필요합니다");
  expect(writes()).toHaveLength(0);
  await click(get("button[data-project-trust=accept]"));
  expect(writes()).toMatchObject([{ method: "PATCH", url: "/api/projects/team", body: { configTrusted: true } }]);
  parent.configTrusted = true;
  expect(blockingTrust(features, all, child, "w", provider)?.project).toBe(root);
  expect(blockingTrust(features, all, child, "w", { ...provider, enableProjectConfig: false })).toBeUndefined();
  expect(blockingTrust(features, [parent, child, sibling], child, "w", provider)).toBeUndefined();
  const claude = { ...provider, protocol: "claude-code" };
  expect(blockingTrust(features, all, { ...child, configTrustClaude: true }, "w", claude)?.question).toBe("claude");
});
