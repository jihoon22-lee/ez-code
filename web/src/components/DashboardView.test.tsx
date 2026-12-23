// @vitest-environment happy-dom
import { act } from "react";
import { expect, it, vi } from "vitest";
import { componentFixture, pending, project, session } from "../../tests/component-fixture";
import { SCOPED_SURFACES_FEATURE, STATUS_SURFACE_PATH, type StatusSurface } from "../lib/scoped-surfaces";
import { useAppStore } from "../store/app-store";
import { statusSurface } from "../store/scoped-surfaces";
import { useUI } from "../store/ui-store";
import * as menus from "../ui/action-menu";
import { DashboardView } from "./DashboardView";

const first = pending<StatusSurface>();
let next: Promise<StatusSurface> | StatusSurface = first.promise;
const { calls, render, get, click } = componentFixture(({ url }) => {
  if (url === STATUS_SURFACE_PATH) return next;
});

it("shares one status read across project badges without rendering the session menus again", async () => {
  const menu = vi.spyOn(menus, "ActionMenu");
  const openToolFor = vi.fn();
  const openSession = vi.fn();
  useUI.setState({ mainView: "overview", openToolFor, openSession });
  useAppStore.setState({
    features: [SCOPED_SURFACES_FEATURE],
    projects: [project, { ...project, id: "q", name: "참고", workspaces: [{ id: "z", host: "h", directory: "/notes", primary: true }] }],
  });
  await render(<DashboardView />);
  const reads = () => calls.filter((c) => c.url === STATUS_SURFACE_PATH);
  expect(reads()).toHaveLength(1);
  expect(menu).toHaveBeenCalled();
  menu.mockClear();
  const data: StatusSurface = {
    revision: 1,
    projects: { p: { surfaces: 2, pending: 1 }, q: { surfaces: 5, pending: 0 } },
    targets: { block_0: session.key },
    document: { kind: "panel", title: "전체 상태", fallback: "…", blocks: [{ kind: "status", label: "검토", text: "권한 1" }] },
  };
  await act(async () => first.resolve(data));
  expect(get("[data-project-forms]").dataset.projectForms).toBe("1");
  expect(document.querySelectorAll("[data-project-surfaces]")).toHaveLength(2);
  await click(get('[data-project-surfaces="5"]'));
  expect(openToolFor).toHaveBeenCalledWith("q", "z", "surfaces");
  await click(get("[data-status-row]"));
  expect(openSession).toHaveBeenCalledWith(session.key);
  next = { ...data, revision: 2, projects: { p: { surfaces: 3, pending: 0 } } };
  await act(async () => statusSurface.reload("status"));
  expect(reads()).toHaveLength(2);
  expect(document.querySelector("[data-project-forms]")).toBeNull();
  expect(get("[data-project-surfaces]").dataset.projectSurfaces).toBe("3");
  expect(document.querySelectorAll("[data-project-surfaces]")).toHaveLength(1);
  expect(menu).not.toHaveBeenCalled();
});
