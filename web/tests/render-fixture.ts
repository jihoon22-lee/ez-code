// The read-only replies shared by the browser benchmarks. Keep the task and
// command schemas in the type check even though Playwright only transpiles specs.
import type { GitHooks, ProjectCommands, ProjectWork, TaskRow, WorkspaceFlow } from "../src/lib/wire.gen";

export function workFixture(projects: readonly { id: string }[], count = 0): ProjectWork[] {
  if (!Number.isInteger(count) || count < 0 || count > 2000 * projects.length) throw Error("Invalid benchmark task count");
  const work = projects.map(({ id }): ProjectWork => ({ project: id, closed: 0, tasks: [], notes: [] }));
  const statuses: TaskRow["status"][] = ["review", "doing", "todo", "held"];
  for (let i = 0; i < count; i++) {
    const { tasks } = work[i % work.length];
    tasks.push({
      id: "tsk_" + String(i).padStart(16, "0"), number: tasks.length + 1, title: "작업 " + (i + 1),
      status: statuses[tasks.length % statuses.length], priority: 0, author: "user", links: [],
      revision: 1, created: 1, updated: 1,
    });
  }
  return work;
}

export function fixtureRead(url: URL, work: ProjectWork[]) {
  const path = url.pathname;
  if (path === "/api/work") {
    const project = url.searchParams.get("project");
    return { projects: project ? work.filter((p) => p.project === project) : work };
  }
  if (/^\/api\/projects\/[^/]+\/commands$/.test(path)) return { version: "1", commands: [] } satisfies ProjectCommands;
  if (path.endsWith("/native-choices")) return { command: [], skill: [], agent: [] };
  if (path.endsWith("/git")) return { available: true, branch: "main", changes: [] };
  if (path.endsWith("/git/hooks")) return { enabled: false, commit: [], push: [] } satisfies GitHooks;
  if (path.endsWith("/flow")) return { git: true, branch: "main", changed: {}, open: {}, checks: [] } satisfies WorkspaceFlow;
  if (path === "/api/pulls") return [];
  if (path === "/api/schedules") return { schedules: [] };
  if (path === "/api/shared") return { stores: {}, drafts: [], pins: [] };
  if (path === "/api/system/updates/state") return { mode: "open" };
  if (path === "/api/ui-guide") return { enabled: true, sessions: {} };
  return undefined;
}
