// A commit or a push that runs the Git hooks of its repository
// (internal/ade/hook_runs.go). It goes on in the Daemon whatever becomes of the
// page, which asks until there is an answer and shows meanwhile what is printed.
import { useCallback, useEffect, useSyncExternalStore } from "react";
import { create } from "zustand";
import { answerOf, api, ApiError } from "../lib/api";
import { daemonNow } from "../lib/daemon-clock";
import { createKeyedQuery, type QueryState } from "../lib/keyed-query";
import { transient } from "../lib/retrying-read";
import type { CheckFailure, GitHooks, HookRun, HookRunAnswer } from "../lib/wire.gen";
import { streamBus } from "./app-store";

export type { GitHooks, HookRun } from "../lib/wire.gen";

/** Beyond the moment the Daemon itself waits for the end. */
const AGAIN_MS = 500;
/** After no answer. The run does not mind. */
const AFTER_TROUBLE_MS = 3000;
/** Between the clock of the Daemon and what the page takes it for. */
const CLOCK_GAP_MS = 2000;

const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
const inWorkspace = (workspace: string, path: string) => `/api/workspaces/${encodeURIComponent(workspace)}/${path}`;
const ofRun = (workspace: string, run: Pick<HookRun, "id">, rest = "") => inWorkspace(workspace, `git/hook-runs/${encodeURIComponent(run.id)}${rest}`);

interface Runs {
  /** By Workspace: the run this page follows, or the last one it followed. */
  runs: Readonly<Record<string, HookRun>>;
  /** Those of which there is nothing more to see. */
  closed: readonly string[];
}

const useRuns = create<Runs>(() => ({ runs: {}, closed: [] }));

const show = (workspace: string, run: HookRun) => useRuns.setState(({ runs }) => ({ runs: { ...runs, [workspace]: run } }));

/** Puts away what is left to see of a run. */
export const closeHookRun = (run: Pick<HookRun, "id">) => useRuns.setState(({ closed }) => ({ closed: [...closed, run.id] }));

/** Why it failed stays to be seen, and what was printed. */
const over = (workspace: string, run: HookRun) => (run.state === "failed" || (run.state === "done" && run.output.trim()) ? show(workspace, run) : closeHookRun(run));

/** The hooks of a Workspace's repository, and the run that goes on there or failed last. */
export const gitHooks = createKeyedQuery<GitHooks>(async (workspace, signal) => {
  const known = useRuns.getState().runs[workspace];
  const found = await api<GitHooks>(inWorkspace(workspace, "git/hooks"), { signal });
  // A later one went through, maybe on another device.
  if (known?.state === "failed" && found.run?.id !== known.id) closeHookRun(known);
  return found;
});

streamBus.onWorkspaceChanged((event) => event.kinds.includes("git") && gitHooks.invalidate(event.workspace));
streamBus.onResync(() => gitHooks.invalidateAll());

const followed = new Map<string, Promise<unknown>>();

/** The answer to the request that began a run. Whoever asks for it, the Daemon is asked once. */
function follow(workspace: string, run: HookRun): Promise<unknown> {
  let answer = followed.get(run.id);
  if (!answer) {
    answer = ask(workspace, run).finally(() => followed.delete(run.id));
    followed.set(run.id, answer);
  }
  return answer;
}

async function ask(workspace: string, run: HookRun): Promise<unknown> {
  for (let now: HookRunAnswer = { hookRun: run }; ; ) {
    if (now.answer) {
      over(workspace, now.hookRun);
      const { status, headers, body } = now.answer;
      return answerOf(new Response(body, { status, headers }));
    }
    show(workspace, now.hookRun);
    await pause(AGAIN_MS);
    try {
      now = await api<HookRunAnswer>(ofRun(workspace, run));
    } catch (err) {
      if (!transient(err)) {
        closeHookRun(run);
        throw err;
      }
      await pause(AFTER_TROUBLE_MS);
    }
  }
}

const runIn = (answer: unknown): HookRun | undefined => (typeof answer === "object" && answer !== null ? (answer as Partial<HookRunAnswer>).hookRun : undefined);

/**
 * Sends a request that may run hooks, and returns the answer once there is one,
 * however long they take (HookRunBox shows them). A refusal by a hook is thrown
 * as any other.
 */
export async function overHooks<T>(workspace: string, path: string, body: object): Promise<T> {
  const began = daemonNow();
  try {
    const answer = await api<T>(inWorkspace(workspace, path), { method: "POST", body: { ...body, follow: true } });
    const run = runIn(answer);
    if (run?.state === "running") return (await follow(workspace, run)) as T;
    if (run) over(workspace, run);
    return answer;
  } catch (err) {
    const run = err instanceof ApiError ? runIn(err.payload) : undefined;
    if (run) over(workspace, run);
    const lost = err instanceof ApiError && err.status === 0 ? await begun(workspace, began) : undefined;
    if (!lost) throw err;
    return (await follow(workspace, lost)) as T;
  }
}

/** The run that a request began whose answer was lost. */
async function begun(workspace: string, since: number): Promise<HookRun | undefined> {
  await gitHooks.reload(workspace);
  const { data, error } = gitHooks.get(workspace);
  return !error && data?.run?.state === "running" && data.run.started > since - CLOCK_GAP_MS ? data.run : undefined;
}

export const stopHookRun = (workspace: string, run: Pick<HookRun, "id">) => api(ofRun(workspace, run, "/stop"), { method: "POST", body: {} });

/** A prompt about one that failed, with the end of its output set apart as outside text. */
export const fetchHookFailure = (workspace: string, run: Pick<HookRun, "id">, signal?: AbortSignal) => api<CheckFailure>(ofRun(workspace, run, "/failure"), { signal });

/** An empty ID reads nothing. */
export function useGitHooks(workspace: string): QueryState<GitHooks> {
  const subscribe = useCallback((listener: () => void) => gitHooks.subscribe(workspace, listener), [workspace]);
  return useSyncExternalStore(subscribe, () => gitHooks.get(workspace));
}

/** The run in a Workspace that is to be seen: one that goes on, whoever began it, or one that is over and was not put away. */
export function useHookRun(workspace: string): HookRun | undefined {
  const own = useRuns((s) => s.runs[workspace]);
  const closed = useRuns((s) => s.closed);
  const named = useGitHooks(workspace).data?.run;
  // Begun on another device, or before this page was loaded.
  const going = named?.state === "running" ? named : undefined;
  useEffect(() => {
    // What came of it is shown, and nobody here waits for more.
    if (going) void follow(workspace, going).catch(() => {});
    // Its output changes with each reading, and it is the same run.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workspace, going?.id]);
  const run = named && (!own || named.started > own.started) ? named : own;
  return run && !closed.includes(run.id) ? run : undefined;
}

const shown = new Map<string, number>();

/** For what shows the run of a Workspace, so that nothing else says the same. */
export function useShowsHookRun(workspace: string) {
  useEffect(() => {
    shown.set(workspace, (shown.get(workspace) ?? 0) + 1);
    return () => void shown.set(workspace, (shown.get(workspace) ?? 1) - 1);
  }, [workspace]);
}

export const hookRunShown = (workspace: string) => (shown.get(workspace) ?? 0) > 0;
