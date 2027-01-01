// How far the work in a Workspace is, live: the flow (branch, changes, checks)
// and the pull request of its branch. The Daemon says what changed; what several
// parts of the screen show is read once.
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { create } from "zustand";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { fetchCommands, fetchFlow, fetchPull, fetchPulls, type ProjectCommands, type PullRepository, type PullRequest, type PullUpdate, type PullView, type WorkspaceFlow } from "../lib/flow";
import { streamBus, useAppStore } from "./app-store";

export const workspaceFlow = createKeyedQuery<WorkspaceFlow>(fetchFlow);
export const projectCommands = createKeyedQuery<ProjectCommands>(fetchCommands);

streamBus.onWorkspaceChanged((event) => workspaceFlow.invalidate(event.workspace));
streamBus.onCommandRun((run) => workspaceFlow.invalidate(run.workspace));
streamBus.onFlow((workspace) => workspaceFlow.invalidate(workspace));
streamBus.onCommands((project) => {
  projectCommands.invalidate(project);
  for (const ws of useAppStore.getState().projects.find((p) => p.id === project)?.workspaces ?? []) workspaceFlow.invalidate(ws.id);
});
streamBus.onResync(() => {
  workspaceFlow.invalidateAll();
  projectCommands.invalidateAll();
});

/** An empty ID reads nothing. */
export function useWorkspaceFlow(workspace: string): QueryState<WorkspaceFlow> {
  const subscribe = useCallback((listener: () => void) => workspaceFlow.subscribe(workspace, listener), [workspace]);
  return useSyncExternalStore(subscribe, () => workspaceFlow.get(workspace));
}

export function useProjectCommands(project: string): QueryState<ProjectCommands> {
  const subscribe = useCallback((listener: () => void) => projectCommands.subscribe(project, listener), [project]);
  return useSyncExternalStore(subscribe, () => projectCommands.get(project));
}

interface PullsState {
  repositories: Readonly<Record<string, PullRepository>>;
  /** By pullKey. */
  pulls: Readonly<Record<string, PullView>>;
}

export const usePullsStore = create<PullsState>(() => ({ repositories: {}, pulls: {} }));

const pullKey = (repository: string, branch: string) => `${repository}\n${branch}`;

/** What GitHub was found to say, by an answer or by an event. An older reading never replaces a newer one. */
export function pullsArrived(update: PullUpdate) {
  usePullsStore.setState((s) => {
    const pulls = { ...s.pulls };
    for (const view of update.pulls) {
      const key = pullKey(view.repository, view.branch);
      if ((pulls[key]?.read ?? 0) <= view.read) pulls[key] = view;
    }
    return { pulls, repositories: { ...s.repositories, [update.repository.name]: update.repository } };
  });
}

let asked = false;
async function readPulls() {
  try {
    for (const update of await fetchPulls()) pullsArrived(update);
  } catch {
    asked = false; // the next one that looks asks again
  }
}

streamBus.onGitHubHosts((removed) => {
  workspaceFlow.invalidateAll();
  if (!removed) return;
  const prefix = removed + "/";
  usePullsStore.setState((s) => ({
    repositories: Object.fromEntries(Object.entries(s.repositories).filter(([key]) => !key.startsWith(prefix))),
    pulls: Object.fromEntries(Object.entries(s.pulls).filter(([key]) => !key.startsWith(prefix))),
  }));
});
streamBus.onPulls(pullsArrived);
streamBus.onResync(() => asked && void readPulls());

/** The pull request of the branch a flow is on, as last read. */
export function usePull(flow: Pick<WorkspaceFlow, "repository" | "branch"> | undefined): { repository?: PullRepository; view?: PullView } {
  const { repository = "", branch = "" } = flow ?? {};
  useEffect(() => {
    if (asked) return;
    asked = true;
    void readPulls();
  }, []);
  return {
    repository: usePullsStore((s) => s.repositories[repository]),
    view: usePullsStore((s) => (branch ? s.pulls[pullKey(repository, branch)] : undefined)),
  };
}

/** The open pull request of that branch, as last read. */
export function openPull(flow: Pick<WorkspaceFlow, "repository" | "branch"> | undefined): PullRequest | undefined {
  const pull = flow?.branch ? usePullsStore.getState().pulls[pullKey(flow.repository ?? "", flow.branch)]?.pull : undefined;
  return pull?.state === "open" ? pull : undefined;
}

/** Asks GitHub about the branch of a Workspace; the answer arrives in the store. Throws what the Daemon refused. */
export async function askPull(workspace: string, fresh = false, repository?: string) {
  pullsArrived(await fetchPull(workspace, fresh, undefined, repository));
}
