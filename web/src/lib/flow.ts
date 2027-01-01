// The way of a change from a Workspace to the default branch: the commands the
// user registered (preparation and checks), what has changed, the pull request
// and the Worktrees. Only the calls and the types are here; what is live is in
// store/flow.ts.
import { api } from "./api";
import { pullTarget } from "./github-host";
import type {
  CheckFailure,
  CommandOutput,
  CommandRun,
  FlowChanges,
  ProjectCommand,
  ProjectCommands,
  ProjectWorktree,
  PullCheck,
  PullDraft,
  PullMerge,
  PullUpdate,
  WorkspaceFlow,
} from "./wire.gen";

export type {
  BaseChange,
  CheckFailure,
  CommandOutput,
  CommandRun,
  FlowChanges,
  FlowCheck,
  FlowNumbers,
  FlowRetry,
  ProjectCommand,
  ProjectCommands,
  ProjectWorktree,
  PullCheck,
  PullDraft,
  PullMerge,
  PullRepository,
  PullRequest,
  PullUpdate,
  PullView,
  WorkspaceFlow,
} from "./wire.gen";

/** The code of a refused save: the commands were changed elsewhere since. */
export const COMMANDS_CHANGED = "commands-changed";
/** The code of a refused prompt: the Worktree is not prepared. */
export const WORKSPACE_PREPARING = "workspace-preparing";

const id = encodeURIComponent;
const inWorkspace = (workspace: string, rest: string) => `/api/workspaces/${id(workspace)}/${rest}`;
const ofProject = (project: string, rest: string) => `/api/projects/${id(project)}/${rest}`;

// ---- commands ----

export const fetchCommands = (project: string, signal?: AbortSignal) => api<ProjectCommands>(ofProject(project, "commands"), { signal });

/** `version` is that of the list the change was made from; a new command has the ID "". */
export const saveCommands = (project: string, version: string, commands: ProjectCommand[]) =>
  api<ProjectCommands>(ofProject(project, "commands"), { method: "PUT", body: { version, commands } });

/** Runs a check; the run that is waiting or running already is the answer to a second click. */
export const runCheck = (workspace: string, command: string) => api<CommandRun>(inWorkspace(workspace, `commands/${id(command)}/run`), { method: "POST", body: {} });

/** The last runs of a Workspace, the latest first. */
export const fetchRuns = (workspace: string, signal?: AbortSignal) => api<CommandRun[]>(inWorkspace(workspace, "runs"), { signal });

/** Prepares a Worktree once more, or lets its sessions begin without that. */
export const prepareWorkspace = (workspace: string, action: "again" | "skip") =>
  api<CommandRun>(inWorkspace(workspace, "prepare"), { method: "POST", body: { action } });

export const fetchOutput = (run: string, signal?: AbortSignal) => api<CommandOutput>(`/api/command-runs/${id(run)}`, { signal });
export const stopRun = (run: string) => api(`/api/command-runs/${id(run)}/stop`, { method: "POST", body: {} });

/** A run that has not ended. */
export const isActive = (run: CommandRun) => run.state === "waiting" || run.state === "running";

/** A run that says the work is not good. One that could not be started says nothing about it. */
export const isFailure = (run: CommandRun) => run.state === "timeout" || (run.state === "failed" && Boolean(run.exit));

/** A prompt about a check that failed, with the end of its output set apart as outside text. */
export const fetchRunFailure = (run: string, signal?: AbortSignal) => api<CheckFailure>(`/api/command-runs/${id(run)}/failure`, { signal });

// ---- what has changed ----

export const fetchFlow = (workspace: string, signal?: AbortSignal) => api<WorkspaceFlow>(inWorkspace(workspace, "flow"), { signal });

/** The files that differ from a commit (WorkspaceFlow.base), committed or not. */
export const fetchChanges = (workspace: string, base: string, signal?: AbortSignal) =>
  api<FlowChanges>(inWorkspace(workspace, `changes?base=${id(base)}`), { signal });

// ---- pull requests ----

export const fetchPulls = (signal?: AbortSignal) => api<PullUpdate[]>("/api/pulls", { signal });

/** What GitHub says of the Workspace's branch. Without `fresh` an answer of the last half minute will do. */
export const fetchPull = (workspace: string, fresh = false, signal?: AbortSignal, repository?: string) => {
  const target = pullTarget(repository);
  const refresh = fresh ? (target ? "&fresh=1" : "?fresh=1") : "";
  return api<PullUpdate>(inWorkspace(workspace, `pull${target}${refresh}`), { signal });
};

/** Commits (when `commit` has a message), pushes, and makes the pull request; an open one of the branch is the answer instead of a second. */
export const createPull = (workspace: string, draft: PullDraft, repository?: string) => api<PullUpdate>(inWorkspace(workspace, "pull" + pullTarget(repository)), { method: "POST", body: draft });
export const readyPull = (workspace: string, number: number, repository?: string) => api<PullUpdate>(inWorkspace(workspace, "pull/ready" + pullTarget(repository)), { method: "POST", body: { number } });
export const mergePull = (workspace: string, merge: PullMerge, repository?: string) => api<PullUpdate>(inWorkspace(workspace, "pull/merge" + pullTarget(repository)), { method: "POST", body: merge });

/** The same about one of GitHub's checks, with the end of its log. */
export const fetchFailure = (workspace: string, number: number, check: PullCheck, signal?: AbortSignal, repository?: string) =>
  api<CheckFailure>(
    inWorkspace(workspace, `pull/failure?${new URLSearchParams({ ...(repository && { repository }), number: String(number), ...(check.job ? { job: String(check.job) } : { name: check.name, workflow: check.workflow ?? "" }) })}`),
    { signal },
  );

// ---- Worktrees ----

/** Those ez-code made for a Project, the latest first, with those that were put away. */
export const fetchWorktrees = (project: string, signal?: AbortSignal) => api<ProjectWorktree[]>(ofProject(project, "worktrees"), { signal });

const managed = (tree: Pick<ProjectWorktree, "source" | "id">, rest: string) => inWorkspace(tree.source, `managed-worktrees/${id(tree.id)}/${rest}`);

export interface WorktreeReview {
  /** Names what was looked at for the step that follows. */
  revision: string;
  patch: string;
  applicable: boolean;
  reason?: string;
  /** An earlier cleanup stopped after it had moved the folder: only the registration is left, and nothing to look at. */
  moved?: boolean;
}

export const reviewWorktree = (tree: Pick<ProjectWorktree, "source" | "id">, signal?: AbortSignal) => api<WorktreeReview>(managed(tree, "review"), { signal });

/** Puts a Worktree away: its folder moves out of the list of Workspaces, nothing in it is lost. The answer says where it is now. */
export const reclaimWorktree = (tree: Pick<ProjectWorktree, "source" | "id">, revision: string) =>
  api<Pick<ProjectWorktree, "directory">>(managed(tree, "reclaim"), { method: "POST", body: { revision } });
