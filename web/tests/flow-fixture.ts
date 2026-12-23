// What the Daemon says of the work in Workspace "w" of the component fixture.
import type { CommandRun, FlowCheck, PullCheck, PullRepository, PullRequest, PullUpdate, WorkspaceFlow } from "../src/lib/flow";
import { usePullsStore, workspaceFlow } from "../src/store/flow";

export const pullOf = (over: Partial<PullRequest> = {}): PullRequest => ({
  repository: "o/r", number: 12, title: "만료 처리", url: "https://github.com/o/r/pull/12", state: "open", branch: "task/x", base: "main", head: "a1", created: 1, updated: 1, merge: "ready", runs: [], ...over,
});
export const flowOf = (over: Partial<WorkspaceFlow> = {}): WorkspaceFlow => ({
  git: true, repository: "o/r", login: true, branch: "task/x", default: "main", baseBranch: "main", head: "a1", changed: {}, open: {}, checks: [], ...over,
});
export const repositoryOf = (over: Partial<PullRepository> = {}): PullRepository => ({ name: "o/r", default: "main", writes: true, methods: ["squash", "merge", "rebase"], deletes: false, read: 1, ...over });
export const runOf = (state: CommandRun["state"], over: Partial<CommandRun> = {}): CommandRun => ({ id: "r", project: "p", workspace: "w", command: "c", kind: "check", name: "시험", state, created: 1, ...over });
export const checkOf = (name: string, over: Partial<FlowCheck> = {}): FlowCheck => ({ id: name, name, ...over });
export const ciOf = (state: PullCheck["state"], name: string = state): PullCheck => ({ name, state });

let read = 0;
/** An answer about the branch; each is newer than the one before. */
export const answer = (pull?: PullRequest, repository = repositoryOf()): PullUpdate => {
  read += 1;
  return { repository: { ...repository, read }, pulls: [{ repository: "o/r", branch: "task/x", pull, read }] };
};

/** What one test has read is not there for the next one. */
export function forgetFlows() {
  usePullsStore.setState({ repositories: {}, pulls: {} });
  workspaceFlow.invalidateAll();
}
