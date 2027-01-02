// What the Daemon says of the Git hooks in Workspace "w" of the component
// fixture (internal/ade/hook_runs.go).
import type { GitHooks, HookRun, HookRunAnswer } from "../src/lib/wire.gen";

export const hooksOf = (over: Partial<GitHooks> = {}): GitHooks => ({ enabled: false, commit: [], push: [], ...over });
export const hookRunOf = (state: HookRun["state"], over: Partial<HookRun> = {}): HookRun => ({ id: "h1", kind: "commit", step: "commit", state, started: 1_000_000, output: "", ...over });

/** The answer to the request that began a run, as the Daemon keeps it. */
export const kept = (status: number, body: object, code?: string): Pick<HookRunAnswer, "answer"> => ({
  answer: { status, headers: { "Content-Type": "application/json", ...(code && { "Ez-Error": code }) }, body: JSON.stringify(body) },
});
