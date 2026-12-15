// A panel as GET /api/projects/{id}/surfaces lists it, for the tests.
import type { ScopedSurface } from "./scoped-surfaces";

export function panel(patch: Partial<ScopedSurface> = {}): ScopedSurface {
  return {
    id: "surface-1",
    scope: "workspace",
    slot: "checks",
    project: "p1",
    workspace: "w1",
    session: "oc~ses_a",
    sessionTitle: "Release work",
    message: "msg_1",
    call: "call_1",
    kind: "panel",
    title: "Checks",
    fallback: "Two checks.",
    state: "ready",
    revision: 2,
    version: "v2",
    created: 1,
    updated: 2,
    document: { kind: "panel", title: "Checks", fallback: "Two checks.", blocks: [{ kind: "text", label: "Build", text: "green" }] },
    actions: [{ id: "rerun", label: "Re-run checks" }],
    ...patch,
  };
}
