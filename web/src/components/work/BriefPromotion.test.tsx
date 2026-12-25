// @vitest-environment happy-dom
import { act } from "react";
import { expect, it } from "vitest";
import { componentFixture, pending } from "../../../tests/component-fixture";
import { useAppStore } from "../../store/app-store";
import { useBriefWork, useWork, useWorkStore } from "../../store/work";

const first = pending<unknown>();
const { render, calls } = componentFixture(({ url }) => {
  if (url.includes("overview=2026-12-24")) return first.promise;
  if (url.startsWith("/api/work")) return { projects: [{ project: "p", tasks: [], notes: [], closed: 3 }] };
});

function Brief({ day }: { day: string }) {
  const work = useBriefWork(day, (s) => s.projects.p);
  return <div>{work?.closed}</div>;
}
function Full() {
  return <div>{String(useWork((s) => s.loaded))}</div>;
}

it("ignores the previous day when the full list supersedes an in-flight overview", async () => {
  useAppStore.setState({ authState: "authenticated" });
  await render(<Brief day="2026-12-24" />);
  await render(<Brief day="2026-12-25" />);
  await render(<Full />);
  expect(useWorkStore.getState().loaded).toBe(false);
  expect(calls).toHaveLength(1);
  await act(async () => first.resolve({ projects: [{ project: "p", tasks: [], notes: [], closed: 99 }] }));
  expect(calls.map((c) => c.url)).toEqual(["/api/work?overview=2026-12-24", "/api/work"]);
  expect(useWorkStore.getState().projects.p.closed).toBe(3);
  expect(document.body.textContent).toBe("true");
});
