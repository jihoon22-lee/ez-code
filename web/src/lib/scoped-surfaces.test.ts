import { describe, expect, it } from "vitest";
import {
  chipsByMessage,
  hasScopedSurfaces,
  panelEntry,
  projectSurfacesPath,
  SCOPED_SURFACES_FEATURE,
  splitPanels,
  statusView,
  surfaceAnswerPath,
  surfaceRemovePath,
  type StatusSurface,
} from "./scoped-surfaces";
import { buildSurfaceActionBody } from "./contracts";
import { panel } from "./scoped-surfaces-fixture";
import { formDraftKey } from "./surface-form";
import type { GeneratedSurfaceEntry } from "./types";

describe("scoped surfaces", () => {
  it("are asked of a Daemon that announces them only", () => {
    expect(hasScopedSurfaces([SCOPED_SURFACES_FEATURE])).toBe(true);
    expect(hasScopedSurfaces(["generated-surfaces", "surface-panels"])).toBe(false);
  });

  it("answer a form through the panel's route in the tools tab and the session's in the timeline", () => {
    const entry = { id: "surface/1", session: "oc~ses a" };
    expect(surfaceAnswerPath(entry, "panel")).toBe("/api/surfaces/surface%2F1/answer");
    expect(surfaceAnswerPath(entry, "session")).toBe("/api/sessions/oc~ses%20a/surfaces/surface%2F1/answer");
  });

  it("name the Project, the Workspace and the version in their routes", () => {
    expect(projectSurfacesPath("p 1")).toBe("/api/projects/p%201/surfaces");
    expect(projectSurfacesPath("p1", "w/1")).toBe("/api/projects/p1/surfaces?workspace=w%2F1");
    expect(surfaceRemovePath("surface-1", "v+2")).toBe("/api/surfaces/surface-1?version=v%2B2");
    expect(buildSurfaceActionBody("rerun", "v2", "0".repeat(32))).toEqual({ action: "rerun", version: "v2", request: "0".repeat(32) });
  });

  it("draw a waiting form with the writer's draft and answerable version, a settled one without", () => {
    const pending = panel({ kind: "form", state: "pending", version: "v9", actions: [] });
    const entry = panelEntry(pending);
    expect(entry).toMatchObject({ id: "surface-1", session: "oc~ses_a", state: "pending", version: "v9", scope: "workspace", slot: "checks" });
    // The writer's timeline lists the same form with the same session and version: one draft.
    const timeline: GeneratedSurfaceEntry = { ...entry, scope: "workspace", slot: "checks" };
    expect(formDraftKey(entry)).toBe(formDraftKey(timeline));
    expect(panelEntry(panel({ state: "retired" })).version).toBeUndefined();
  });

  it("split the Project's panels from the Workspace's", () => {
    const list = [panel({ id: "a", scope: "project", workspace: undefined }), panel({ id: "b" }), panel({ id: "c", workspace: "w2" })];
    const { project, workspace } = splitPanels(list, "w1");
    expect(project.map((p) => p.id)).toEqual(["a"]);
    expect(workspace.map((p) => p.id)).toEqual(["b"]);
  });

  it("put a chip on the message that wrote the revision shown, not on a form the timeline draws whole", () => {
    const list = [
      panel({ id: "a", message: "msg_1" }),
      panel({ id: "b", message: "msg_1", scope: "project" }),
      panel({ id: "c", message: "msg_2", session: "oc~ses_other" }),
      panel({ id: "d", message: "msg_3", kind: "form", state: "pending" }),
      panel({ id: "e", message: "msg_4", kind: "form", state: "retired" }),
    ];
    const timeline = [{ id: "d", state: "pending" as const }, { id: "e", state: "retired" as const }];
    const chips = chipsByMessage(list, "oc~ses_a", timeline);
    expect([...chips.keys()]).toEqual(["msg_1", "msg_4"]);
    expect(chips.get("msg_1")!.map((p) => p.id)).toEqual(["a", "b"]);
  });

  it("read the status surface as counts and rows that open their session", () => {
    const status: StatusSurface = {
      document: {
        kind: "panel",
        title: "전체 상태",
        fallback: "…",
        blocks: [
          { kind: "metric", label: "권한 요청", text: "2" },
          { kind: "metric", label: "질문", text: "1" },
          { kind: "metric", label: "입력 대기", text: "1" },
          { kind: "metric", label: "요청 확인 중", text: "0" },
          { kind: "status", label: "Release", text: "app · 권한 2" },
          { kind: "text", label: "그 밖의 세션 3개", text: "응답 필요 목록에서 모두 볼 수 있습니다." },
        ],
      },
      targets: { block_4: "oc~ses_a" },
      revision: 7,
      projects: { p1: { surfaces: 2, pending: 1 } },
    };
    const view = statusView(status);
    expect(view.counts.map((c) => `${c.label}=${c.text}`)).toEqual(["권한 요청=2", "질문=1", "입력 대기=1", "요청 확인 중=0"]);
    expect(view.rows.map((r) => [r.block.label, r.session])).toEqual([
      ["Release", "oc~ses_a"],
      ["그 밖의 세션 3개", undefined],
    ]);
  });
});
