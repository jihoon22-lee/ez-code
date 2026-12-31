// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, pending, project } from "../../../tests/component-fixture";
import type { ProjectWork, TaskRow } from "../../lib/work";
import { useAppStore } from "../../store/app-store";
import { useBriefWork, useListedTasks, useListedNotes, useWork, useWorkStore } from "../../store/work";
import { SidebarViews } from "../SidebarHead";
import { OverviewTasks } from "./OverviewTasks";

const tasks: TaskRow[] = Array.from({ length: 6 }, (_, i) => ({
  id: "t" + i, title: "확인 " + i, number: i + 1, status: "review", author: "user", priority: 0,
  revision: 1, created: 1, updated: 1, links: i === 0 ? [{ kind: "session", role: "assigned", target: "seen" }] : [],
}));
const compact: ProjectWork = { project: project.id, tasks, omittedReview: 9, notes: [], closed: 0 };
const duplicate: ProjectWork = { ...compact, project: "q" };
const answer = pending<{ projects: ProjectWork[] }>();
const { render, calls, get } = componentFixture(({ url }) => {
  if (url.includes("overview=")) return answer.promise;
  if (url === "/api/work") {
    const shared = { ...compact, omittedReview: 0, tasks: [tasks[0]], notes: [{ id: "n", title: "공유" }] };
    return { projects: [shared, { ...shared, project: "q" }] };
  }
});
const reads = () => calls.filter(({ url }) => url.startsWith("/api/work"));

function Full() {
  const loaded = useWork((s) => s.loaded);
  const count = useWork((s) => s.tasks.length);
  const rows = useListedTasks("q");
  const notes = useListedNotes("q");
  return <div data-list>{loaded ? [count, rows[0]?.project, notes[0]?.project].join("/") : "loading"}</div>;
}
function Brief({ day }: { day: string }) {
  const count = useBriefWork(day, (s) => s.tasks.length);
  return <div data-brief>{count}</div>;
}

it("shares a brief read between the sidebar and overview and promotes it only when a tool opens", async () => {
  useAppStore.setState({ authState: "authenticated", projects: [project, { ...project, id: "q" }] });
  await render(<><SidebarViews touch={false} /><OverviewTasks told={new Set(["seen"])} /></>);
  expect(reads()).toHaveLength(1);
  expect(reads()[0].url).toMatch(/^\/api\/work\?overview=\d{4}-\d{2}-\d{2}$/);
  await act(async () => answer.resolve({ projects: [compact, duplicate] }));
  expect(useWorkStore.getState().loaded).toBe(false);
  expect(useWorkStore.getState().tasks).toHaveLength(6);
  expect(document.querySelectorAll("[data-task-row]")).toHaveLength(5);
  expect(document.querySelector('[data-task-row="t0"]')).toBeNull();
  expect(document.body.textContent).toContain("9개 더 보기");
  expect(document.body.textContent).toContain("15");
  await render(<Full />);
  expect(reads().map((c) => c.url).at(-1)).toBe("/api/work");
  // The combined view de-duplicates the two registrations. A project
  // filter must still find the rows and act on the requested project.
  expect(get("[data-list]").textContent).toBe("1/q/q");
  await render(<Brief day="2026-12-25" />);
  expect(reads()).toHaveLength(2);
});
