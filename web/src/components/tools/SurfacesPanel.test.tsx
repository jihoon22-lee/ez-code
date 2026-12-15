// Static render of the tools tab's Surface panel (the web suite has no DOM):
// the panels are read over a stubbed fetch first, as the hook would.
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

// A static render reads a zustand store's initial state; read the current one instead.
vi.mock("../../store/app-store", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../store/app-store")>();
  type State = ReturnType<typeof actual.useAppStore.getState>;
  const useAppStore = Object.assign(<T,>(selector: (s: State) => T) => selector(actual.useAppStore.getState()), actual.useAppStore);
  return { ...actual, useAppStore };
});

import { SCOPED_SURFACES_FEATURE } from "../../lib/scoped-surfaces";
import { panel } from "../../lib/scoped-surfaces-fixture";
import { useAppStore } from "../../store/app-store";
import { panelQueryKey, projectPanels } from "../../store/scoped-surfaces";
import { SurfacesPanel, writerLabel } from "./SurfacesPanel";

const listed = [
  panel({ id: "p-release", scope: "project", workspace: undefined, slot: "release", revision: 3, title: "v1.2 release" }),
  panel({ id: "w-checks", slot: "checks", revision: 2, actions: [{ id: "rerun", label: "Re-run checks" }] }),
  panel({ id: "w-gone", slot: "orphan", sessionGone: true, sessionTitle: undefined, actions: [{ id: "go", label: "Deploy" }] }),
  panel({
    id: "w-ask",
    slot: "ask",
    kind: "form",
    state: "pending",
    version: "v-ask",
    title: "Approve",
    actions: [],
    document: { kind: "form", title: "Approve", fallback: "Reply in text.", fields: [{ id: "choice", label: "Your choice" }] },
  }),
  panel({ id: "other-workspace", slot: "elsewhere", workspace: "w2" }),
];

async function read(project: string, workspace: string) {
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ surfaces: listed }), { status: 200, headers: { "content-type": "application/json" } }));
  await projectPanels.reload(panelQueryKey(project, workspace, true));
}

let initial: ReturnType<typeof useAppStore.getState>;
beforeEach(() => {
  initial = useAppStore.getState();
});
afterEach(() => {
  useAppStore.setState(initial, true);
  vi.unstubAllGlobals();
});

describe("the Surface panel", () => {
  it("says the Daemon has none without the feature token", () => {
    useAppStore.setState({ features: [] });
    const html = renderToStaticMarkup(<SurfacesPanel projectId="p1" workspaceId="w1" workspaceName="main" />);
    expect(html).toContain("지원하지 않습니다");
    expect(html).not.toContain("data-surfaces-panel");
  });

  it("shows the Project's panels, then the Workspace's, each with its slot, revision and writer", async () => {
    useAppStore.setState({ features: [SCOPED_SURFACES_FEATURE] });
    await read("p1", "w1");
    const html = renderToStaticMarkup(<SurfacesPanel projectId="p1" workspaceId="w1" workspaceName="main" />);
    const slots = [...html.matchAll(/data-surface-slot="([^"]+)"/g)].map((m) => m[1]);
    expect(slots).toEqual(["release", "checks", "orphan", "ask"]);
    expect(html).toContain("작업 경로 · main");
    expect(html).toContain('data-surface-revision="3"');
    expect(html).toContain("Release work");
    // A button names the session its prompt goes to; a gone writer's is disabled.
    expect(html).toMatch(/data-surface-action="rerun"[^>]*>.*Re-run checks.*→ Release work/s);
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*data-surface-action="go"|<button[^>]*data-surface-action="go"[^>]*disabled=""/);
    expect(html).toContain('data-surface-writer="gone"');
    expect(writerLabel({ sessionGone: true })).toBe("세션 없음");
    // A waiting form is answerable in the panel.
    expect(html).toContain("Your choice");
    expect(html).toContain("보내기");
    expect(html).toContain('data-answer-route="panel"');
    expect(html).toContain('aria-label="ask 화면 지우기"');
  });
});
