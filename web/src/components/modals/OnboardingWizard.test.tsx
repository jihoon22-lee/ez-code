// @vitest-environment happy-dom
import { beforeEach, expect, it, vi } from "vitest";
import { componentFixture, input, project, provider } from "../../../tests/component-fixture";
import { blockingTrust, PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS, REGISTRATION_TRUST } from "../../lib/project-trust";
import { useAppStore } from "../../store/app-store";
import { ProjectTrustNotice } from "../ProjectTrust";
import { OnboardingWizard } from "./OnboardingWizard";

const features = [PROJECT_TRUST_FEATURE, REGISTRATION_CONTROLS, REGISTRATION_TRUST];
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

it("registers the wizard's suggested directory with the answer that is pressed, and Enter gives no trust", async () => {
  await show();
  expect(get('[data-project-trust="asked"]').textContent).toContain("이 저장소의 에이전트 설정을 신뢰하나요?");
  expect(get("form").querySelector('[type="submit"]')!.textContent).toBe("신뢰하지 않고 등록");
  await click("신뢰하고 등록");
  expect(writes().map((c) => c.body)).toEqual([{ directory: "/work/notes", trust: true, trustClaude: true }]);
  expect(document.body.textContent).toContain("준비되었습니다");
});

it("says in both answers that a wide path is taken as it is, until another one is written", async () => {
  await show();
  const field = get<HTMLInputElement>("#onboarding-project-dir");
  await input(field, "/work");
  await click("신뢰하지 않고 등록");
  expect(document.body.textContent).toContain("상위 폴더입니다");
  await input(field, "/work/app");
  expect(document.querySelector("[data-project-wide]")).toBeNull();
  await input(field, "/work");
  await click("신뢰하지 않고 등록");
  await click("신뢰하고 그대로 등록");
  expect(writes().map((c) => c.body)).toEqual([
    { directory: "/work", trust: false, trustClaude: false },
    { directory: "/work", trust: false, trustClaude: false },
    { directory: "/work", trust: true, trustClaude: true, confirmWide: true },
  ]);
});

it("asks about the nearest unresolved parent where it is missed, and takes the answer there", async () => {
  const at = (id: string, directory: string, trusted = false) => ({ ...project, id, directory, name: id, configTrusted: trusted,
    workspaces: [{ ...project.workspaces[0], directory }] });
  const child = at("app", "/work/team/app", true);
  const parent = at("team", "/work/team");
  const root = at("work", "/work");
  const sibling = at("other", "/work/te");
  const all = [root, child, sibling, parent];
  const held = blockingTrust(features, all, child, "w", provider, [provider]);
  expect(held?.project.id).toBe("team");
  await render(<ProjectTrustNotice {...held!} />);
  expect(document.body.textContent).toContain(provider.name);
  expect(document.body.textContent).toContain("/work/team");
  expect(get("[data-project-trust=parent]").textContent).toContain("상위 프로젝트 ‘team’의 설정 신뢰가 필요합니다");
  expect(writes()).toHaveLength(0);
  await click(get("button[data-project-trust=accept]"));
  expect(writes()).toMatchObject([{ method: "PATCH", url: "/api/projects/team", body: { configTrusted: true } }]);
  parent.configTrusted = true;
  expect(blockingTrust(features, all, child, "w", provider, [provider])?.project).toBe(root);
  expect(blockingTrust(features, all, child, "w", { ...provider, enableProjectConfig: false }, [])).toBeUndefined();
  expect(blockingTrust(features, [parent, child, sibling], child, "w", provider, [provider])).toBeUndefined();
  const claude = { ...provider, protocol: "claude-code" };
  expect(blockingTrust(features, all, { ...child, configTrustClaude: true }, "w", claude, [claude])?.question).toBe("claude");
});
