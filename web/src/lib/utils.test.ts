import { expect, it } from "vitest";
import type { Project, Provider } from "./types";
import { primaryWorkspace, sessionFacts, sessionWhere } from "./utils";

const at = (directory: string, branch?: string) => ({ id: directory, host: "h", directory, branch });
const project = (...workspaces: ReturnType<typeof at>[]) =>
  [{ id: "p", name: "결제 서비스", directory: "/work/pay", workspaces }] as unknown as Project[];
const session = (workspace: string, model?: string) => ({ project: "p", workspace, provider: "oc", model });

it("takes the folder of the Project itself for its main one, or else the first", () => {
  const [own, tree] = [at("/work/pay"), at("/trees/retry")];
  expect(primaryWorkspace(project(tree, own)[0])).toBe(own);
  expect(primaryWorkspace(project(tree)[0])).toBe(tree);
  expect(primaryWorkspace(project()[0])).toBeUndefined();
});

it.each([
  ["a branch", at("/work/pay", "main"), "결제 서비스 / main"],
  ["the branch of a Worktree", at("/work/pay-next", "feat/retry"), "결제 서비스 / feat/retry"],
  ["the Project's own folder without one", at("/work/pay"), "결제 서비스"],
  ["another folder without one", at("/work/pay-next"), "결제 서비스 / pay-next"],
  ["a Worktree ez-code made", at("/data/managed-worktrees/665820d8665820d8665820d8665820d8"), "결제 서비스 / Worktree 665820d8"],
])("names where a session works by %s", (_, workspace, name) => {
  expect(sessionWhere(session(workspace.id), project(workspace))).toBe(name);
});

it("adds the Provider and the model, and leaves out what is not known", () => {
  const projects = project(at("/work/pay", "main"));
  const providers = [{ id: "oc", name: "OpenCode" }] as Provider[];
  expect(sessionFacts(session("/work/pay", "anthropic/claude-sonnet-4-5"), projects, providers)).toBe("결제 서비스 / main · OpenCode · claude-sonnet-4-5");
  expect(sessionFacts(session("gone"), projects, providers)).toBe("결제 서비스 · OpenCode");
  expect(sessionFacts(session("/work/pay"), [], [])).toBe("oc");
  expect(sessionFacts(undefined, projects, providers)).toBe("");
});
